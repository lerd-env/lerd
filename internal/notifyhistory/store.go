// Package notifyhistory keeps the notification centre's list on disk, so what
// lerd raised while no dashboard was open is still in the bell when one opens.
package notifyhistory

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Limit is how many entries are kept; older ones fall off on insert. The bell
// caps at the same number, so kinds the user's prefs hide can leave it shorter.
const Limit = 200

// dedupeWindow collapses an immediate resend of the same kind and tag, matching
// the window the page applies to live events.
const dedupeWindow = 2 * time.Second

// Entry is one notification as the bell lists it. Notification is the payload
// verbatim, since the page localises it from its keys and params.
type Entry struct {
	ID           int64           `json:"id"`
	At           int64           `json:"at"`
	URL          string          `json:"url"`
	Read         bool            `json:"read"`
	Notification json.RawMessage `json:"notification"`
}

// Store is safe for concurrent use.
type Store struct {
	mu sync.Mutex
	db *sql.DB
}

// AUTOINCREMENT so an id is never reused after a clear: windows mark read and
// clear by "up to id", and a reused one would catch an entry they never saw.
const schema = `
CREATE TABLE IF NOT EXISTS notifications (
  id      INTEGER PRIMARY KEY AUTOINCREMENT,
  at      INTEGER NOT NULL,
  kind    TEXT    NOT NULL,
  tag     TEXT    NOT NULL,
  url     TEXT    NOT NULL,
  read    INTEGER NOT NULL DEFAULT 0,
  payload BLOB    NOT NULL
);`

// Open opens (creating if needed) the store at path; ":memory:" keeps it in
// memory, lost on restart.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		// Bodies can name sites and mail subjects, so owner-only.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		f.Close()
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("notification history schema: %w", err)
	}
	return &Store{db: db}, nil
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

// Add records a notification. ok is false when it repeats the same kind and
// non-empty tag inside the dedupe window, in which case nothing is stored.
func (s *Store) Add(kind, tag, url string, payload []byte, now time.Time) (e Entry, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := now.UnixMilli()
	if tag != "" {
		var n int
		err := s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE kind = ? AND tag = ? AND at > ?`,
			kind, tag, at-dedupeWindow.Milliseconds()).Scan(&n)
		if err != nil || n > 0 {
			return Entry{}, false, err
		}
	}
	res, err := s.db.Exec(`INSERT INTO notifications (at, kind, tag, url, payload) VALUES (?, ?, ?, ?, ?)`,
		at, kind, tag, url, payload)
	if err != nil {
		return Entry{}, false, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Entry{}, false, err
	}
	if _, err := s.db.Exec(`DELETE FROM notifications WHERE id <= ?`, id-Limit); err != nil {
		return Entry{}, false, err
	}
	return Entry{ID: id, At: at, URL: url, Notification: payload}, true, nil
}

// List returns the kept entries, newest first.
func (s *Store) List() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, at, url, read, payload FROM notifications ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		var payload []byte
		if err := rows.Scan(&e.ID, &e.At, &e.URL, &e.Read, &payload); err != nil {
			return nil, err
		}
		e.Notification = payload
		out = append(out, e)
	}
	return out, rows.Err()
}

// MarkRead marks read every entry up to and including id.
func (s *Store) MarkRead(id int64) error {
	return s.exec(`UPDATE notifications SET read = 1 WHERE id <= ?`, id)
}

// MarkReadURL marks read the entries about the route an OS popup's click
// opened. changed is false when none was unread, so callers can skip telling
// the other windows; every dashboard load sends its route here.
func (s *Store) MarkReadURL(url string) (changed bool, err error) {
	if url == "" {
		return false, errors.New("url is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE notifications SET read = 1 WHERE url = ? AND read = 0`, url)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Clear deletes every entry up to and including id.
func (s *Store) Clear(id int64) error {
	return s.exec(`DELETE FROM notifications WHERE id <= ?`, id)
}

func (s *Store) exec(q string, args ...any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(q, args...)
	return err
}

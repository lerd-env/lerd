// Package statshistory keeps a week of lerd's resource readings on disk, so what
// used memory and CPU earlier can be looked back on after the fact.
package statshistory

import (
	"database/sql"
	"fmt"
	"maps"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/stats"
	_ "modernc.org/sqlite"
)

const (
	// Interval is how often lerd-ui samples, and the finest step a range is served at.
	Interval = time.Minute
	// Retention is how far back history goes; older samples are pruned on write.
	Retention = 7 * 24 * time.Hour
	// MaxPoints caps how many buckets a range is averaged into, whatever its length.
	MaxPoints = 120

	pruneEvery = time.Hour
)

// Series is one row of the Resources card over time, tagged the way /api/stats
// tags it so the dashboard groups it with the same code.
type Series struct {
	Name     string `json:"name"`
	Kind     string `json:"kind,omitempty"`
	Site     string `json:"site,omitempty"`
	Worker   string `json:"worker,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Instance string `json:"instance,omitempty"`
	InVM     bool   `json:"in_vm,omitempty"`
}

// Row is a series' average over one bucket. Series indexes History.Series.
type Row struct {
	Series     int     `json:"s"`
	MemBytes   int64   `json:"mem_bytes"`
	CPUPercent float64 `json:"cpu_percent"`
}

// Point is one bucket, keyed by its start in unix milliseconds, with the host
// memory its rows are measured against.
type Point struct {
	At           int64 `json:"at"`
	HostMemBytes int64 `json:"host_mem_bytes"`
	Rows         []Row `json:"rows"`
}

// History is a range of buckets. A bucket nothing was sampled in is left out, so
// a gap longer than StepMillis between points is time lerd was not running.
type History struct {
	StepMillis int64    `json:"step_ms"`
	Series     []Series `json:"series"`
	Points     []Point  `json:"points"`
}

// Store is safe for concurrent use.
type Store struct {
	mu        sync.Mutex
	db        *sql.DB
	ids       map[Series]int64
	lastPrune time.Time
}

// A series is stored once and each sample refers to it by id, so a week of
// minutes does not repeat every row's names.
const schema = `
CREATE TABLE IF NOT EXISTS series (
  id       INTEGER PRIMARY KEY,
  name     TEXT    NOT NULL,
  kind     TEXT    NOT NULL,
  site     TEXT    NOT NULL,
  worker   TEXT    NOT NULL,
  worktree TEXT    NOT NULL,
  in_vm    INTEGER NOT NULL,
  instance TEXT    NOT NULL DEFAULT '',
  UNIQUE (name, kind, site, worker, worktree, in_vm)
);
CREATE TABLE IF NOT EXISTS samples (
  at       INTEGER PRIMARY KEY,
  host_mem INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS points (
  at     INTEGER NOT NULL,
  series INTEGER NOT NULL,
  mem    INTEGER NOT NULL,
  cpu    REAL    NOT NULL,
  PRIMARY KEY (at, series)
) WITHOUT ROWID;`

// Open opens (creating if needed) the store at path.
func Open(path string) (*Store, error) {
	// Rows are named after sites, so owner-only.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("stats history schema: %w", err)
	}
	if err := addInstanceColumn(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("stats history schema: %w", err)
	}
	return &Store{db: db, ids: map[Series]int64{}}, nil
}

// addInstanceColumn brings a database written before series carried their instance up to date.
func addInstanceColumn(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('series') WHERE name = 'instance'`).Scan(&n); err != nil || n > 0 {
		return err
	}
	_, err := db.Exec(`ALTER TABLE series ADD COLUMN instance TEXT NOT NULL DEFAULT ''`)
	return err
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

// Add records a snapshot at the time it was read. One at a time already recorded
// is ignored rather than doubling that minute.
func (s *Store) Add(snap stats.Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := snap.UpdatedAt
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A series first stored here is cached only once the transaction commits, or a
	// rollback would leave samples pointing at an id the table never kept.
	added := map[Series]int64{}
	res, err := tx.Exec(`INSERT OR IGNORE INTO samples (at, host_mem) VALUES (?, ?)`,
		at.UnixMilli(), snap.HostMemBytes)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	for _, c := range snap.Containers {
		id, err := s.seriesID(tx, seriesOf(c), added)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO points (at, series, mem, cpu) VALUES (?, ?, ?, ?)`,
			at.UnixMilli(), id, c.MemBytes, c.CPUPercent); err != nil {
			return err
		}
	}
	pruning := at.Sub(s.lastPrune) >= pruneEvery
	if pruning {
		if err := prune(tx, at.Add(-Retention)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if pruning {
		s.lastPrune = at
		clear(s.ids)
	}
	maps.Copy(s.ids, added)
	return nil
}

func seriesOf(c stats.ContainerStat) Series {
	return Series{Name: c.Name, Kind: c.Kind, Site: c.Site, Worker: c.Worker, Worktree: c.Worktree, Instance: c.Instance, InVM: c.InVM}
}

func (s *Store) seriesID(tx *sql.Tx, se Series, added map[Series]int64) (int64, error) {
	if id, ok := s.ids[se]; ok {
		return id, nil
	}
	if id, ok := added[se]; ok {
		return id, nil
	}
	// The name already keeps an instance's series apart, so a series stored before
	// instances were recorded takes its instance the next time it is seen.
	if _, err := tx.Exec(`INSERT INTO series (name, kind, site, worker, worktree, in_vm, instance) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (name, kind, site, worker, worktree, in_vm) DO UPDATE SET instance = excluded.instance`,
		se.Name, se.Kind, se.Site, se.Worker, se.Worktree, se.InVM, se.Instance); err != nil {
		return 0, err
	}
	var id int64
	if err := tx.QueryRow(`SELECT id FROM series WHERE name = ? AND kind = ? AND site = ? AND worker = ? AND worktree = ? AND in_vm = ?`,
		se.Name, se.Kind, se.Site, se.Worker, se.Worktree, se.InVM).Scan(&id); err != nil {
		return 0, err
	}
	added[se] = id
	return id, nil
}

func prune(tx *sql.Tx, before time.Time) error {
	for _, q := range []string{
		`DELETE FROM points WHERE at < ?`,
		`DELETE FROM samples WHERE at < ?`,
	} {
		if _, err := tx.Exec(q, before.UnixMilli()); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`DELETE FROM series WHERE id NOT IN (SELECT DISTINCT series FROM points)`)
	return err
}

// Step is the bucket width for a window: a whole number of Intervals, wide enough
// that the window fits in MaxPoints buckets once its start is aligned to a step.
func Step(window time.Duration) time.Duration {
	n := (window + Interval*(MaxPoints-1) - 1) / (Interval * (MaxPoints - 1))
	return max(n, 1) * Interval
}

// Range averages the samples in [from, to) into buckets, leaving out the rows of
// the sites in hidden. A row missing from some of a bucket's samples counts as
// zero for them, so one that ran half the bucket reads as half.
func (s *Store) Range(from, to time.Time, hidden map[string]bool) (History, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	step := Step(to.Sub(from)).Milliseconds()
	start := from.UnixMilli() / step * step
	h := History{StepMillis: step, Series: []Series{}, Points: []Point{}}

	type bucket struct {
		samples int
		hostMem int64
		mem     map[int64]int64
		cpu     map[int64]float64
	}
	buckets := map[int64]*bucket{}
	var order []int64
	rows, err := s.db.Query(`SELECT at, host_mem FROM samples WHERE at >= ? AND at < ? ORDER BY at`, start, to.UnixMilli())
	if err != nil {
		return h, err
	}
	for rows.Next() {
		var at, hostMem int64
		if err := rows.Scan(&at, &hostMem); err != nil {
			rows.Close()
			return h, err
		}
		k := start + (at-start)/step*step
		b := buckets[k]
		if b == nil {
			b = &bucket{mem: map[int64]int64{}, cpu: map[int64]float64{}}
			buckets[k] = b
			order = append(order, k)
		}
		b.samples++
		b.hostMem = max(b.hostMem, hostMem)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return h, err
	}

	rows, err = s.db.Query(`SELECT p.at, p.series, p.mem, p.cpu FROM points p WHERE p.at >= ? AND p.at < ?`, start, to.UnixMilli())
	if err != nil {
		return h, err
	}
	for rows.Next() {
		var at, id, mem int64
		var cpu float64
		if err := rows.Scan(&at, &id, &mem, &cpu); err != nil {
			rows.Close()
			return h, err
		}
		if b := buckets[start+(at-start)/step*step]; b != nil {
			b.mem[id] += mem
			b.cpu[id] += cpu
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return h, err
	}

	used := map[int64]bool{}
	for _, b := range buckets {
		for id := range b.mem {
			used[id] = true
		}
	}
	index, err := s.seriesIndex(&h, used, hidden)
	if err != nil {
		return h, err
	}
	for _, k := range order {
		b := buckets[k]
		p := Point{At: k, HostMemBytes: b.hostMem, Rows: []Row{}}
		n := float64(b.samples)
		for id, mem := range b.mem {
			i, ok := index[id]
			if !ok {
				continue
			}
			p.Rows = append(p.Rows, Row{Series: i, MemBytes: int64(float64(mem) / n), CPUPercent: b.cpu[id] / n})
		}
		slices.SortFunc(p.Rows, func(a, b Row) int { return a.Series - b.Series })
		h.Points = append(h.Points, p)
	}
	return h, nil
}

// seriesIndex loads the used series not hidden into h and maps each id to its index.
func (s *Store) seriesIndex(h *History, used map[int64]bool, hidden map[string]bool) (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT id, name, kind, site, worker, worktree, instance, in_vm FROM series ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	index := map[int64]int{}
	for rows.Next() {
		var id int64
		var se Series
		if err := rows.Scan(&id, &se.Name, &se.Kind, &se.Site, &se.Worker, &se.Worktree, &se.Instance, &se.InVM); err != nil {
			return nil, err
		}
		if !used[id] || stats.Hidden(stats.ContainerStat{Name: se.Name, Site: se.Site}, hidden) {
			continue
		}
		index[id] = len(h.Series)
		h.Series = append(h.Series, se)
	}
	return index, rows.Err()
}

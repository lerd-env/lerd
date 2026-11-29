package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/notifyhistory"
	"github.com/geodro/lerd/internal/push"
)

// notifyHistory is the bell's list. lerd-ui records into it as it dispatches,
// so a notification raised while no dashboard was open is waiting in the bell.
// Nil until openNotifyHistory runs, which leaves recording a no-op.
var notifyHistory *notifyhistory.Store

func openNotifyHistory() {
	s, err := openNotifyHistoryFile()
	if err != nil {
		// The bell still works for this run; only the restart loses it.
		fmt.Printf("[WARN] notification history: %v, keeping it in memory\n", err)
		if s, err = notifyhistory.Open(":memory:"); err != nil {
			fmt.Printf("[WARN] notification history: %v\n", err)
			return
		}
	}
	notifyHistory = s
}

func openNotifyHistoryFile() (*notifyhistory.Store, error) {
	if err := os.MkdirAll(config.DataDir(), 0o755); err != nil {
		return nil, err
	}
	return notifyhistory.Open(config.NotificationsDB())
}

// recordedPayload is the frame a page receives: the notification plus the
// history row it became, so a live event and a loaded list agree on its id.
type recordedPayload struct {
	push.Notification
	HistoryID int64 `json:"history_id,omitempty"`
	At        int64 `json:"at,omitempty"`
}

// recordNotification stores n and returns the payload to broadcast. The test
// notification proves the desktop path and never joins the bell.
func recordNotification(n push.Notification) ([]byte, error) {
	p := recordedPayload{Notification: n}
	if notifyHistory != nil && n.Kind != "test" {
		raw, err := n.Payload()
		if err != nil {
			return nil, err
		}
		e, ok, err := notifyHistory.Add(n.Kind, n.Tag, n.URL, raw, time.Now())
		if err != nil {
			fmt.Printf("[notifier] recording history: %v\n", err)
		}
		if ok {
			p.HistoryID, p.At = e.ID, e.At
		}
	}
	return json.Marshal(p)
}

// handleNotificationHistory lists the bell (GET) or records a failure the page
// itself detected (POST), which has no daemon event behind it.
func handleNotificationHistory(w http.ResponseWriter, r *http.Request) {
	if notifyHistory == nil {
		http.Error(w, "notification history unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		list, err := notifyHistory.List()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, list)
	case http.MethodPost:
		var n push.Notification
		if err := json.NewDecoder(r.Body).Decode(&n); err != nil || n.Kind == "" || n.Title == "" {
			http.Error(w, "kind and title are required", http.StatusBadRequest)
			return
		}
		raw, _ := n.Payload()
		e, _, err := notifyHistory.Add(n.Kind, "", n.URL, raw, time.Now())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		broker.broadcastNotificationHistory()
		writeJSON(w, e)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleNotificationRead marks read up to an id (the bell was opened) or the
// entries about one url (an OS popup's click opened that route).
func handleNotificationRead(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID  int64  `json:"id"`
		URL string `json:"url"`
	}
	if !decodeHistoryChange(w, r, &req) {
		return
	}
	var err error
	switch {
	case req.URL != "":
		var changed bool
		if changed, err = notifyHistory.MarkReadURL(req.URL); err == nil && !changed {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	case req.ID > 0:
		err = notifyHistory.MarkRead(req.ID)
	default:
		http.Error(w, "id or url is required", http.StatusBadRequest)
		return
	}
	finishHistoryChange(w, err)
}

// handleNotificationClear deletes up to the newest id the window had shown, so
// one that arrived meanwhile survives.
func handleNotificationClear(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int64 `json:"id"`
	}
	if !decodeHistoryChange(w, r, &req) {
		return
	}
	if req.ID <= 0 {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}
	finishHistoryChange(w, notifyHistory.Clear(req.ID))
}

func decodeHistoryChange(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	if notifyHistory == nil {
		http.Error(w, "notification history unavailable", http.StatusServiceUnavailable)
		return false
	}
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return false
	}
	return true
}

// finishHistoryChange tells every window to reload the list: the desktop app
// and the browser share no storage, so the server is the one place to hear it.
func finishHistoryChange(w http.ResponseWriter, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	broker.broadcastNotificationHistory()
	w.WriteHeader(http.StatusNoContent)
}

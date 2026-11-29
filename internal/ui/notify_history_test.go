package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/notifyhistory"
	"github.com/geodro/lerd/internal/push"
)

// withHistory points lerd-ui at a throwaway history and config, with the
// notification sink set as given ("" leaves the default browser sink).
func withHistory(t *testing.T, notifications string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if notifications != "" {
		if err := os.MkdirAll(config.ConfigDir(), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(config.ConfigDir(), "config.yaml"), []byte(notifications), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := notifyhistory.Open(filepath.Join(t.TempDir(), "notifications.db"))
	if err != nil {
		t.Fatal(err)
	}
	prev := notifyHistory
	notifyHistory = s
	t.Cleanup(func() {
		notifyHistory = prev
		s.Close()
	})
}

func historyList(t *testing.T) []notifyhistory.Entry {
	t.Helper()
	rec := httptest.NewRecorder()
	handleNotificationHistory(rec, httptest.NewRequest(http.MethodGet, "/api/notifications", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/notifications = %d: %s", rec.Code, rec.Body)
	}
	var got []notifyhistory.Entry
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func historyPost(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	switch path {
	case "/api/notifications":
		handleNotificationHistory(rec, req)
	case "/api/notifications/read":
		handleNotificationRead(rec, req)
	case "/api/notifications/clear":
		handleNotificationClear(rec, req)
	}
	return rec
}

// The bug this exists for: with no dashboard open nothing heard the event, so
// the bell opened empty.
func TestDispatchNotification_RecordsWhileNoDashboardIsOpen(t *testing.T) {
	withHistory(t, "")
	if broker.hasPeers() {
		t.Fatal("a websocket peer is connected; the test needs none")
	}

	dispatchNotification(push.Notification{Kind: "mail", Title: "New email", TitleKey: "notify_mail_title", URL: "#mail"})

	got := historyList(t)
	if len(got) != 1 || got[0].URL != "#mail" || got[0].Read {
		t.Fatalf("history = %+v, want one unread #mail entry", got)
	}
	var n push.Notification
	if err := json.Unmarshal(got[0].Notification, &n); err != nil || n.TitleKey != "notify_mail_title" {
		t.Errorf("payload lost its localisation key: %s", got[0].Notification)
	}
}

func TestDispatchNotification_SkipsTheTestAndAMutedSink(t *testing.T) {
	withHistory(t, "")
	dispatchNotification(push.Notification{Kind: "test", Title: "Test"})
	if got := historyList(t); len(got) != 0 {
		t.Fatalf("the test notification was recorded: %+v", got)
	}

	withHistory(t, "notifications:\n  disabled: true\n")
	dispatchNotification(push.Notification{Kind: "mail", Title: "New email"})
	if got := historyList(t); len(got) != 0 {
		t.Fatalf("recorded with notifications off: %+v", got)
	}
}

func TestNotificationHistory_ReadAndClear(t *testing.T) {
	withHistory(t, "")
	dispatchNotification(push.Notification{Kind: "mail", Title: "a", URL: "#mail"})
	dispatchNotification(push.Notification{Kind: "op_done", Title: "b", URL: "#services"})
	got := historyList(t)

	if rec := historyPost(t, "/api/notifications/read", `{"url":"#mail"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("read by url = %d: %s", rec.Code, rec.Body)
	}
	if l := historyList(t); l[0].Read || !l[1].Read {
		t.Fatalf("after read #mail: %+v", l)
	}
	if rec := historyPost(t, "/api/notifications/read", `{"id":`+strconv.FormatInt(got[0].ID, 10)+`}`); rec.Code != http.StatusNoContent {
		t.Fatalf("read up to id = %d", rec.Code)
	}
	if l := historyList(t); !l[0].Read {
		t.Fatalf("after read up to newest: %+v", l)
	}
	if rec := historyPost(t, "/api/notifications/clear", `{"id":`+strconv.FormatInt(got[0].ID, 10)+`}`); rec.Code != http.StatusNoContent {
		t.Fatalf("clear = %d", rec.Code)
	}
	if l := historyList(t); len(l) != 0 {
		t.Fatalf("after clear: %+v", l)
	}
}

func TestNotificationHistory_RejectsBadInput(t *testing.T) {
	withHistory(t, "")
	for _, c := range []struct{ path, body string }{
		{"/api/notifications/read", `{}`},
		{"/api/notifications/read", `not json`},
		{"/api/notifications/clear", `{}`},
		{"/api/notifications", `{"title":"no kind"}`},
		{"/api/notifications", `{"kind":"x"}`},
	} {
		if rec := historyPost(t, c.path, c.body); rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s %s = %d, want 400", c.path, c.body, rec.Code)
		}
	}
}

// A failure the page itself found has no event behind it, so the page posts it.
func TestNotificationHistory_RecordsAPageFailure(t *testing.T) {
	withHistory(t, "")
	rec := historyPost(t, "/api/notifications", `{"kind":"service_failed","title":"mysql did not come back","body":"exit 1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, rec.Body)
	}
	got := historyList(t)
	var n push.Notification
	if len(got) != 1 || json.Unmarshal(got[0].Notification, &n) != nil || n.Title != "mysql did not come back" || n.Body != "exit 1" {
		t.Fatalf("history = %+v", got)
	}
}

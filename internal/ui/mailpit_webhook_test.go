package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/plugins"
)

// broadcastCapture buffers wsMessages broadcast during a test. Reads and
// writes happen on different goroutines (the broker drains on its own),
// so all access is serialized via mu, without which go test -race trips
// on every assertion.
type broadcastCapture struct {
	mu   sync.Mutex
	msgs []wsMessage
}

func (b *broadcastCapture) append(m wsMessage) {
	b.mu.Lock()
	b.msgs = append(b.msgs, m)
	b.mu.Unlock()
}

func (b *broadcastCapture) len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.msgs)
}

func (b *broadcastCapture) snapshot() []wsMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]wsMessage, len(b.msgs))
	copy(out, b.msgs)
	return out
}

// captureBroadcast swaps the package-level broker for one whose peers we
// can drain. Returns a buffer that accumulates every wsMessage broadcast
// during the test and a cleanup func to restore the original broker.
func captureBroadcast(t *testing.T) (*broadcastCapture, func()) {
	t.Helper()
	prev := broker
	repl := &wsBroker{peers: make(map[chan wsMessage]struct{})}
	ch := repl.add()
	cap := &broadcastCapture{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for msg := range ch {
			cap.append(msg)
		}
	}()
	broker = repl
	return cap, func() {
		repl.remove(ch)
		<-done
		broker = prev
	}
}

func waitForBroadcast(cap *broadcastCapture) {
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && cap.len() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
}

// decodeMailNotification reads the generic push.Notification payload the
// mailpit webhook puts on the wire and extracts the mail-specific params
// (id, from, subject) that other tests assert on.
func decodeMailNotification(t *testing.T, raw []byte) (kind, titleKey, bodyKey, tag, urlPath string, params map[string]string, data map[string]string) {
	t.Helper()
	var n struct {
		Kind     string            `json:"kind"`
		Title    string            `json:"title"`
		TitleKey string            `json:"title_key"`
		Body     string            `json:"body"`
		BodyKey  string            `json:"body_key"`
		Tag      string            `json:"tag"`
		URL      string            `json:"url"`
		Params   map[string]string `json:"params"`
		Data     map[string]string `json:"data"`
	}
	if err := json.Unmarshal(raw, &n); err != nil {
		t.Fatalf("decode notification: %v; raw=%s", err, string(raw))
	}
	return n.Kind, n.TitleKey, n.BodyKey, n.Tag, n.URL, n.Params, n.Data
}

func TestMailpitWebhook_BroadcastsAsGenericNotification(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	got, cleanup := captureBroadcast(t)
	defer cleanup()

	payload := `{
		"ID": "abc123",
		"Subject": "Welcome!",
		"From": {"Name": "Alice", "Address": "alice@example.com"},
		"To": [{"Address": "user@starlane.test"}],
		"Created": "2026-05-15T10:00:00Z"
	}`
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/mailpit", strings.NewReader(payload))
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handleMailpitWebhook(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}

	waitForBroadcast(got)
	if got.len() != 1 {
		t.Fatalf("broadcasts = %d, want 1", got.len())
	}
	msg := got.snapshot()[0]
	if len(msg.Kinds) != 1 || msg.Kinds[0] != "notification" {
		t.Errorf("Kinds = %v, want [notification]", msg.Kinds)
	}
	if msg.Notification == nil {
		t.Fatalf("Notification payload is nil")
	}
	kind, titleKey, bodyKey, tag, url, params, data := decodeMailNotification(t, msg.Notification)
	if kind != "mail" {
		t.Errorf("kind = %q, want mail", kind)
	}
	if titleKey != "notify_mail_title" {
		t.Errorf("title_key = %q, want notify_mail_title", titleKey)
	}
	if bodyKey != "notify_mail_body" {
		t.Errorf("body_key = %q, want notify_mail_body", bodyKey)
	}
	if params["subject"] != "Welcome!" {
		t.Errorf("params.subject = %q", params["subject"])
	}
	if params["from"] != "Alice <alice@example.com>" {
		t.Errorf("params.from = %q", params["from"])
	}
	if tag != "lerd-mail-abc123" {
		t.Errorf("tag = %q", tag)
	}
	if url != "#service/mailpit/view/abc123" {
		t.Errorf("url = %q", url)
	}
	if data["id"] != "abc123" {
		t.Errorf("data.id = %q", data["id"])
	}
}

func TestMailpitWebhook_AddressOnlySender(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	got, cleanup := captureBroadcast(t)
	defer cleanup()

	payload := `{"ID":"x","Subject":"","From":{"Address":"bob@example.com"},"Created":""}`
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/mailpit", strings.NewReader(payload))
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handleMailpitWebhook(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d", rec.Code)
	}
	waitForBroadcast(got)
	if got.len() != 1 {
		t.Fatalf("broadcasts = %d, want 1", got.len())
	}
	_, _, _, _, _, params, _ := decodeMailNotification(t, got.snapshot()[0].Notification)
	if params["from"] != "bob@example.com" {
		t.Errorf("from = %q, want bob@example.com", params["from"])
	}
}

// writeMailPlugin installs a plugin in charge of mail notifications.
func writeMailPlugin(t *testing.T, script string) {
	t.Helper()
	bin := filepath.Join(plugins.Dir(), "rec", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "api_version: 1\nname: rec\nnotifications: true\nprovides:\n  mail_notification: bin/run\n"
	if err := os.WriteFile(filepath.Join(plugins.Dir(), "rec", "plugin.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "run"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func postMail(id string) {
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/mailpit", strings.NewReader(`{"ID":"`+id+`","Subject":"Hi","From":{"Address":"bob@example.com"}}`))
	handleMailpitWebhook(httptest.NewRecorder(), req)
}

// Each mail is announced once: by the plugin in charge while the user lets it
// notify, and by lerd before that, after that and once the plugin is gone.
func TestMailpitWebhook_OneOfLerdAndThePluginAnnounces(t *testing.T) {
	withHistory(t, "")
	writeMailPlugin(t, `echo "$1 $LERD_MAIL $(cat)" >> "$LERD_PLUGIN_DATA/runs"`)
	allow := func(on bool) {
		if err := plugins.SetNotifications("rec", on); err != nil {
			t.Fatal(err)
		}
	}

	postMail("unanswered")
	allow(true)
	postMail("allowed")
	allow(false)
	postMail("denied")
	runs, _ := os.ReadFile(filepath.Join(plugins.DataDirFor("rec"), "runs"))
	if err := os.RemoveAll(filepath.Join(plugins.Dir(), "rec")); err != nil {
		t.Fatal(err)
	}
	postMail("removed")

	// Only the id is handed over: the rest of a mail is whatever its sender wrote.
	if string(runs) != "send allowed {\"mail\":\"allowed\"}\n" {
		t.Errorf("plugin runs = %q, want only the mail that came while it was allowed", runs)
	}
	if got := announcedMails(t); strings.Join(got, " ") != "removed denied unanswered" {
		t.Errorf("lerd announced %v", got)
	}
}

// A plugin that fails is reported as failing, and lerd does not step in for it.
func TestMailpitWebhook_AFailingPluginIsReported(t *testing.T) {
	withHistory(t, "")
	writeMailPlugin(t, "echo 'no such mail' >&2; exit 1")
	if err := plugins.SetNotifications("rec", true); err != nil {
		t.Fatal(err)
	}
	postMail("abc123")
	if f, ok := plugins.LastFailure("rec"); !ok || !strings.Contains(f.Error, "no such mail") {
		t.Errorf("recorded %+v %v", f, ok)
	}
	if got := announcedMails(t); len(got) != 0 {
		t.Errorf("lerd announced %v", got)
	}
}

// Mailpit is answered at once, so nothing else holds back a run per mail while
// a plugin hangs.
func TestMailpitWebhook_ASlowPluginDoesNotPileUp(t *testing.T) {
	withHistory(t, "")
	prev := mailRunWait
	mailRunWait = 50 * time.Millisecond
	defer func() { mailRunWait = prev }()
	gate := filepath.Join(t.TempDir(), "go")
	writeMailPlugin(t, `echo "$LERD_MAIL" >> "$LERD_PLUGIN_DATA/runs"; i=0; while [ ! -e "`+gate+`" ] && [ $i -lt 500 ]; do i=$((i+1)); sleep 0.02; done`)
	if err := plugins.SetNotifications("rec", true); err != nil {
		t.Fatal(err)
	}
	runs := func() int {
		b, _ := os.ReadFile(filepath.Join(plugins.DataDirFor("rec"), "runs"))
		return strings.Count(string(b), "\n")
	}

	var wg sync.WaitGroup
	for range cap(mailRuns) {
		wg.Go(func() { postMail("slow") })
	}
	for deadline := time.Now().Add(5 * time.Second); runs() < cap(mailRuns) && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	postMail("late")
	if got := runs(); got != cap(mailRuns) {
		t.Errorf("%d runs at once, want %d", got, cap(mailRuns))
	}
	if f, ok := plugins.LastFailure("rec"); !ok || !strings.Contains(f.Error, "still running") {
		t.Errorf("recorded %+v %v, want the mail it missed explained", f, ok)
	}

	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	postMail("after")
	if got := runs(); got != cap(mailRuns)+1 {
		t.Errorf("%d runs once the slow ones ended, want %d", got, cap(mailRuns)+1)
	}
}

// announcedMails lists the mails lerd itself announced, newest first, from the
// history the bell reads.
func announcedMails(t *testing.T) []string {
	t.Helper()
	var ids []string
	for _, e := range historyList(t) {
		kind, _, _, _, url, _, _ := decodeMailNotification(t, e.Notification)
		if kind == "mail" {
			ids = append(ids, strings.TrimPrefix(url, "#service/mailpit/view/"))
		}
	}
	return ids
}

// Mailpit waits for its answer before it reports the next mail, so a slow
// plugin must not hold the answer back.
func TestMailpitWebhook_AnswersBeforeThePluginFinishes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	gate := filepath.Join(t.TempDir(), "go")
	writeMailPlugin(t, `while [ ! -e "`+gate+`" ]; do sleep 0.05; done`)
	if err := plugins.SetNotifications("rec", true); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(handleMailpitWebhook))
	defer srv.Close()
	// Runs before srv.Close, which waits for the handler and so for the plugin.
	defer func() { _ = os.WriteFile(gate, nil, 0o644) }()

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(srv.URL, "application/json", strings.NewReader(`{"ID":"abc123"}`))
	if err != nil {
		t.Fatalf("no answer while the plugin runs: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("status = %d, want 204", resp.StatusCode)
	}
}

func TestMailpitWebhook_RejectsGet(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/webhooks/mailpit", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handleMailpitWebhook(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rec.Code)
	}
}

func TestMailpitWebhook_RejectsBadJSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/mailpit", strings.NewReader("{not json"))
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handleMailpitWebhook(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestMailpitWebhook_RejectsMissingID(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/mailpit", strings.NewReader(`{"Subject":"x"}`))
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handleMailpitWebhook(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestAssembleSnapshot_IncludesNotificationField(t *testing.T) {
	n := []byte(`{"kind":"mail","title":"x"}`)
	frame := assembleSnapshot(nil, nil, nil, nil, nil, nil, nil, n, nil, []string{"notification"})
	var decoded struct {
		Type         string          `json:"type"`
		Notification json.RawMessage `json:"notification"`
	}
	if err := json.Unmarshal(frame, &decoded); err != nil {
		t.Fatalf("decode frame: %v; raw=%s", err, string(frame))
	}
	if decoded.Type != "notification" {
		t.Errorf("type = %q, want notification", decoded.Type)
	}
	if string(decoded.Notification) != string(n) {
		t.Errorf("notification payload = %s, want %s", string(decoded.Notification), string(n))
	}
}

package ui

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/desktopnotify"
	"github.com/geodro/lerd/internal/push"
)

// TestMain neutralises both notification sinks for the whole package so no test
// can fire one at the developer running the suite, even through the async
// goroutine in dispatchNotification that can outlive a single test. The browser
// half was already covered; the desktop half reached a real notification daemon,
// so a run of the site flows raised "Create finished" and "Link failed" popups
// naming the test's own temp directories.
func TestMain(m *testing.M) {
	push.HTTPClient = &http.Client{Transport: discardPushTransport{}}
	emitDesktopNotification = func(desktopnotify.Request) (uint32, error) { return 0, nil }
	// Nor may a proxied dashboard test ping the developer's own idle watcher.
	dashPing = func(string) {}
	serviceKeepAlivePing = func(string) {}
	wakeHoldPing = func(string) {}
	// Securing a site generates a CA when none is there, and on macOS the
	// default CAROOT ignores the XDG vars the tests redirect.
	caroot, err := os.MkdirTemp("", "lerd-test-caroot-*")
	if err != nil {
		panic(err)
	}
	os.Setenv("CAROOT", caroot)
	// A goroutine that outlives its test finds the variables that test set gone,
	// and would read or write the developer's own lerd: one replaced half of a
	// real VAPID key pair.
	home, err := os.MkdirTemp("", "lerd-test-home-*")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	code := m.Run()
	os.RemoveAll(home)
	os.RemoveAll(caroot)
	os.Exit(code)
}

type discardPushTransport struct{}

func (discardPushTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusCreated,
		Body:       io.NopCloser(strings.NewReader("")),
		Header:     make(http.Header),
	}, nil
}

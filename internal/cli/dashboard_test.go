package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/desktopnotify"
	"github.com/geodro/lerd/internal/feedback"
)

func TestRefuseOtherUserDashboard(t *testing.T) {
	cases := []struct {
		name, other string
		terminal    bool
		popups      int
	}{
		{"our own or no lerd opens", "", false, 0},
		{"in a terminal the error is enough", "alice", true, 0},
		{"from the launcher or tray a popup says it too", "alice", false, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer feedback.SetInteractive(c.terminal)()
			var sent []desktopnotify.Request
			// A missing notification daemon must not turn the refusal into an open.
			err := refuseOtherUserDashboard(c.other, func(r desktopnotify.Request) (uint32, error) {
				sent = append(sent, r)
				return 0, errors.New("no bus")
			})
			if len(sent) != c.popups {
				t.Fatalf("sent %d popups, want %d", len(sent), c.popups)
			}
			if c.other == "" {
				if err != nil {
					t.Fatalf("refused our own dashboard: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("another user's dashboard was not refused")
			}
			texts := []string{err.Error()}
			for _, r := range sent {
				texts = append(texts, r.Body)
			}
			for _, s := range texts {
				if !strings.Contains(s, c.other) || !strings.Contains(s, "lerd quit") {
					t.Errorf("%q does not name %s and lerd quit", s, c.other)
				}
			}
		})
	}
}

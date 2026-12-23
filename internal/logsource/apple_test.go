package logsource

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/podman"
)

// Apple's logs carry no timestamps, so a time window is refused rather than
// answered with the whole tail as if it were recent.
func TestReadPodmanRefusesATimeWindowOnApple(t *testing.T) {
	prev := podman.AppleUnitFn
	podman.AppleUnitFn = func(string) bool { return true }
	t.Cleanup(func() { podman.AppleUnitFn = prev })
	_, err := readPodman(Source{Locator: "lerd-mysql"}, Opts{Since: "15m"})
	if err == nil || !strings.Contains(err.Error(), "no timestamps") {
		t.Errorf("err = %v, want the time window refused", err)
	}
}

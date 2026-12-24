package cli

import (
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/store"
)

const defaultServicesMissing = "the default services, such as MySQL and Redis, are not available until lerd can fetch them from the service store; check your connection and run `lerd install`"

// defaultServicesWait bounds what a command waits for the store. The fetch ends
// with the command, so on a slower store the watcher or an install finishes it.
var defaultServicesWait = 5 * time.Second

var refreshDefaultPresetsFn = func() error { return store.NewServiceClient().RefreshDefaultPresets(false) }

// EnsureDefaultServices fetches the default service definitions when this
// machine has none, as after an upgrade that ran offline. Once they are cached
// it costs one stat.
func EnsureDefaultServices(cmd *cobra.Command) {
	name := topLevelCommand(cmd)
	if config.DefaultPresetsCached() || upgradeSkipCommands[name] || strings.HasPrefix(name, "__") || !isSetUp() {
		return
	}
	fetched := make(chan struct{})
	refresh := refreshDefaultPresetsFn
	go func() { _ = refresh(); close(fetched) }()
	select {
	case <-fetched:
	case <-time.After(defaultServicesWait):
	}
	if !config.DefaultPresetsCached() {
		// On stderr, so a command printing JSON stays readable.
		feedback.WarnOn(os.Stderr, defaultServicesMissing)
	}
}

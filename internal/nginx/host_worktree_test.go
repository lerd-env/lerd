package nginx

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A FrankenPHP site's worktrees run on the shared PHP-FPM, which a host nginx
// cannot reach, so a new one is refused while nginx runs there.
func TestRefuseWorktree(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	franken := config.Site{Name: "franken", Runtime: "frankenphp"}
	fpm := config.Site{Name: "fpm"}

	if err := RefuseWorktree(franken); err != nil {
		t.Errorf("in its container: RefuseWorktree(frankenphp) = %v, want nil", err)
	}
	if err := config.SetNginxOnHost(true); err != nil {
		t.Fatal(err)
	}
	if err := RefuseWorktree(franken); err == nil || !strings.Contains(err.Error(), "lerd php:runtime container") {
		t.Errorf("on the host: RefuseWorktree(frankenphp) = %v, want a refusal naming the way out", err)
	}
	if err := RefuseWorktree(fpm); err != nil {
		t.Errorf("on the host: RefuseWorktree(fpm) = %v, want nil", err)
	}
}

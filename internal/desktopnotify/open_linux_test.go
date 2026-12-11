//go:build linux

package desktopnotify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// lerd-ui starts before the desktop does and keeps that environment, in which
// xdg-open finds no display and opens nothing. A click has to borrow the
// session's, and on KDE the version too, or xdg-open calls a tool Plasma dropped.
func TestOpenRoute_OpensInTheDesktopSession(t *testing.T) {
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "opened")
	for name, script := range map[string]string{
		"systemctl":   `printf 'WAYLAND_DISPLAY=wayland-1\nDISPLAY=:0\nXDG_CURRENT_DESKTOP=KDE\nKDE_SESSION_VERSION=6\n'`,
		"systemd-run": `while [ "$1" != -- ]; do shift; done; shift; SCOPED=yes exec "$@"`,
		"xdg-mime":    `[ "$3" = x-scheme-handler/lerd ] && echo sh.lerd.Desktop.desktop`,
		"xdg-open":    `echo "$1 $WAYLAND_DISPLAY $DISPLAY $XDG_CURRENT_DESKTOP $KDE_SESSION_VERSION scoped=$SCOPED" > ` + out,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	for _, k := range []string{"WAYLAND_DISPLAY", "DISPLAY", "XDG_CURRENT_DESKTOP", "KDE_SESSION_VERSION"} {
		t.Setenv(k, "")
	}

	openRoute("#service/mailpit/view/abc")

	got, _ := os.ReadFile(out)
	if want := appSchemeURL("#service/mailpit/view/abc") + " wayland-1 :0 KDE 6 scoped=yes"; strings.TrimSpace(string(got)) != want {
		t.Errorf("opened %q, want %q", strings.TrimSpace(string(got)), want)
	}
}

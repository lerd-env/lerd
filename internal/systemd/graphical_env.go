package systemd

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// graphicalSessionKeys are what a GUI program needs to reach the user's desktop;
// without a display it exits silently. KDE_SESSION_VERSION is for xdg-open, which
// otherwise calls a tool Plasma no longer ships.
var graphicalSessionKeys = []string{
	"WAYLAND_DISPLAY",
	"DISPLAY",
	"XAUTHORITY",
	"XDG_SESSION_TYPE",
	"XDG_CURRENT_DESKTOP",
	"KDE_SESSION_VERSION",
	"XDG_RUNTIME_DIR",
	"XDG_DATA_DIRS",
	"DBUS_SESSION_BUS_ADDRESS",
}

// GraphicalEnv returns os.Environ() with the desktop session's variables filled
// in from the systemd user manager, or probed from $XDG_RUNTIME_DIR. lerd-ui
// starts before the desktop does, so its own environment has no display.
func GraphicalEnv() []string {
	env := os.Environ()
	have := map[string]string{}
	for _, kv := range env {
		if i := strings.IndexByte(kv, '='); i > 0 {
			have[kv[:i]] = kv[i+1:]
		}
	}

	merged := map[string]string{}
	for _, k := range graphicalSessionKeys {
		if v := have[k]; v != "" {
			merged[k] = v
		}
	}

	if out, err := exec.Command("systemctl", "--user", "show-environment").Output(); err == nil {
		sc := bufio.NewScanner(strings.NewReader(string(out)))
		for sc.Scan() {
			line := sc.Text()
			i := strings.IndexByte(line, '=')
			if i <= 0 {
				continue
			}
			k, v := line[:i], line[i+1:]
			for _, want := range graphicalSessionKeys {
				if k == want && merged[k] == "" && v != "" {
					merged[k] = v
				}
			}
		}
	}

	if merged["WAYLAND_DISPLAY"] == "" {
		runtimeDir := merged["XDG_RUNTIME_DIR"]
		if runtimeDir == "" {
			runtimeDir = have["XDG_RUNTIME_DIR"]
		}
		if runtimeDir == "" {
			runtimeDir = fmt.Sprintf("/run/user/%d", os.Getuid())
		}
		if entries, err := os.ReadDir(runtimeDir); err == nil {
			for _, e := range entries {
				name := e.Name()
				if strings.HasPrefix(name, "wayland-") && !strings.HasSuffix(name, ".lock") {
					merged["WAYLAND_DISPLAY"] = name
					if merged["XDG_RUNTIME_DIR"] == "" {
						merged["XDG_RUNTIME_DIR"] = runtimeDir
					}
					break
				}
			}
		}
	}

	out := make([]string, 0, len(env)+len(merged))
	for _, kv := range env {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			out = append(out, kv)
			continue
		}
		if _, overridden := merged[kv[:i]]; overridden {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range merged {
		out = append(out, k+"="+v)
	}
	return out
}

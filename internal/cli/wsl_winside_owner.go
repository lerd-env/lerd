package cli

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/winshim"
	"github.com/geodro/lerd/internal/wsl"
)

// windowsSideOwner names the other distro, or other user of this one, that the
// Windows side runs, or "" when it is ours to remove.
var windowsSideOwner = func() string {
	local, err := windowsEnvPath("LOCALAPPDATA")
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(local, "lerd", "bin", winshim.ConfigName))
	if err != nil {
		return ""
	}
	cfg, err := winshim.ParseConfig(string(b))
	if err != nil {
		return ""
	}
	me := ""
	if u, err := user.Current(); err == nil {
		me = u.Username
	}
	return otherWindowsSideOwner(cfg, wsl.Distro(), me, wslDistros, func(name string) bool {
		_, err := user.Lookup(name)
		return err == nil
	})
}

// otherWindowsSideOwner leaves a side whose distro cannot be looked up alone:
// removing a working one is worse than leaving a dead one.
func otherWindowsSideOwner(cfg winshim.Config, distro, me string, distros func() ([]string, error), userExists func(string) bool) string {
	if !strings.EqualFold(cfg.Distro, distro) {
		if names, err := distros(); err == nil && !containsFold(names, cfg.Distro) {
			return ""
		}
		return cfg.Distro
	}
	if cfg.User == "" || cfg.User == me || !userExists(cfg.User) {
		return ""
	}
	return cfg.Distro + " (user " + cfg.User + ")"
}

func containsFold(names []string, name string) bool {
	for _, n := range names {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

func wslDistros() ([]string, error) {
	out, err := exec.Command(wsl.WindowsTool("wsl.exe"), "--list", "--quiet").Output()
	if err != nil {
		return nil, err
	}
	return parseDistroList(out), nil
}

// parseDistroList reads wsl.exe's list, which is UTF-16 unless WSL_UTF8 is set.
func parseDistroList(b []byte) []string {
	s := string(b)
	if strings.ContainsRune(s, 0) {
		units := make([]uint16, len(b)/2)
		for i := range units {
			units[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		}
		s = string(utf16.Decode(units))
	}
	var names []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(strings.TrimPrefix(l, "\ufeff")); l != "" {
			names = append(names, l)
		}
	}
	return names
}

// takeBackWindowsSide removes the Windows side unless another distro runs on it.
func takeBackWindowsSide(owner string, remove func() error, note func(string)) error {
	if owner == "" {
		return remove()
	}
	note("lerd on Windows is kept, it belongs to the Lerd in " + owner)
	return nil
}

func removeOwnWindowsSide(owner string, keepData bool, note func(string)) error {
	return takeBackWindowsSide(owner, func() error {
		// Data kept for a reinstall keeps the Windows side's place too.
		if keepData && windowsSideConfigured() {
			if err := rememberWindowsSide(); err != nil {
				feedback.Warn("could not note the Windows side for a reinstall (%v), run lerd wsl:setup after it", err)
			}
		}
		return removeWindowsSide()
	}, note)
}

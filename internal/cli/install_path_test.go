package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestWriteLerdPathPerShell(t *testing.T) {
	for shell, want := range map[string]string{
		"/bin/zsh":      `export PATH="/home/x/.local/bin:$PATH"`,
		"/bin/bash":     `export PATH="/home/x/.local/bin:$PATH"`,
		"/usr/bin/fish": "fish_add_path --move /home/x/.local/bin",
	} {
		home := t.TempDir()
		for range 2 { // a second install adds nothing
			if err := writeLerdPath(home, "/home/x/.local/bin", shell); err != nil {
				t.Fatal(err)
			}
		}
		rc := map[string]string{"/bin/zsh": filepath.Join(home, ".zshrc"), "/bin/bash": bashRCPath(home), "/usr/bin/fish": fishPathFile(home)}[shell]
		data, _ := os.ReadFile(rc)
		if string(data) != "\n"+lerdPathMarker+"\n"+want+"\n" {
			t.Errorf("%s: %q", shell, data)
		}
	}
}

// Both lines live in the same fish file, and the later one used to replace it.
func TestFishKeepsLerdItselfOnPath(t *testing.T) {
	tmp := pathShimTestEnv(t)
	t.Setenv("SHELL", "/usr/bin/fish")
	if err := writeLerdPath(tmp, filepath.Join(tmp, ".local", "bin"), "/usr/bin/fish"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := writeShellPathEntry(tmp, config.BinDir()); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(fishPathFile(tmp))
	if !strings.Contains(string(data), "fish_add_path") || strings.Count(string(data), config.BinDir()) != 1 {
		t.Errorf("%s", data)
	}
}

func TestLerdOffPath(t *testing.T) {
	home, _ := os.UserHomeDir()
	t.Setenv("PATH", t.TempDir())
	if dir := lerdDirOffPath(home); dir != "" && !strings.HasPrefix(dir, home) {
		t.Errorf("%q", dir)
	}
	if lerdDirOffPath("/nowhere") != "" {
		t.Error("a lerd outside the home is a package manager's")
	}
}

// An older packaged lerd on PATH must not keep the one just installed in the
// home folder from being found first.
func TestLerdOffPathWhenAnotherOneAnswers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ours := filepath.Join(home, ".local", "bin", "lerd")
	other := filepath.Join(t.TempDir(), "lerd")
	build := filepath.Join(home, "src", "lerd", "build", "lerd")
	for _, f := range []string{ours, other, build} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "lerd")
	if err := os.Symlink(ours, link); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, bin, path, want string }{
		{"an older one first", ours, filepath.Dir(other) + ":" + filepath.Dir(ours), filepath.Dir(ours)},
		{"ours first", ours, filepath.Dir(ours) + ":" + filepath.Dir(other), ""},
		{"a link to ours", ours, filepath.Dir(link), ""},
		{"none", ours, t.TempDir(), filepath.Dir(ours)},
		{"a build run from its folder", build, filepath.Dir(ours), ""},
	} {
		t.Setenv("PATH", c.path)
		if got := binaryDirOffPath(c.bin, home); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

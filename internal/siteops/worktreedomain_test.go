package siteops

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// An instance that arrives by a pull takes the address of the worktree on the
// same name: the worktree moves with its nginx override and env URL, and moves
// back once the instance is gone. The other worktree is left alone.
func TestRealignWorktreeDomains_followsAnInstanceComingAndGoing(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir, root := t.TempDir(), t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
		{"worktree", "add", "-q", "-b", "test", filepath.Join(root, "app-test")},
		{"worktree", "add", "-q", "-b", "feat", filepath.Join(root, "app-feat")},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	testEnv, featEnv := filepath.Join(root, "app-test", ".env"), filepath.Join(root, "app-feat", ".env")
	write(filepath.Join(dir, ".env"), "APP_URL=http://app.test\n")
	write(testEnv, "APP_URL=http://test.app.test\n")
	write(featEnv, "APP_URL=http://custom.test\n")
	conf := func(d string) string { return filepath.Join(config.NginxConfD(), d+".conf") }
	write(conf("test.app.test"), "")
	write(conf("feat.app.test"), "")
	write(CustomNginxPath("test.app.test", NginxServerScope), "mine")
	site := config.Site{Name: "app", Domains: []string{"app.test"}, Path: dir, Framework: "laravel"}
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct{ yaml, now, before string }{
		{"framework: laravel\ninstances:\n  test: {}\n", "test-wt.app.test", "test.app.test"},
		{"framework: laravel\n", "test.app.test", "test-wt.app.test"},
	} {
		write(filepath.Join(dir, ".lerd.yaml"), step.yaml)
		warnings := RealignWorktreeDomains(&site)
		if len(warnings) != 1 || !strings.Contains(warnings[0], step.now) {
			t.Errorf("warnings = %v, want one naming %s", warnings, step.now)
		}
		if _, err := os.Stat(conf(step.before)); !os.IsNotExist(err) {
			t.Errorf("the vhost on %s survived", step.before)
		}
		if body, _ := os.ReadFile(CustomNginxPath(step.now, NginxServerScope)); string(body) != "mine" {
			t.Errorf("the override did not follow to %s", step.now)
		}
		if body, _ := os.ReadFile(testEnv); !strings.Contains(string(body), "APP_URL=http://"+step.now+"\n") {
			t.Errorf("env = %q, want it on %s", body, step.now)
		}
		if body, _ := os.ReadFile(featEnv); string(body) != "APP_URL=http://custom.test\n" {
			t.Errorf("a worktree that did not move had its env rewritten: %q", body)
		}
		write(conf(step.now), "")
	}
}

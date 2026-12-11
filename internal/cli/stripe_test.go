package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
	"github.com/spf13/cobra"
)

func findCmd(cmds []*cobra.Command, use string) *cobra.Command {
	for _, c := range cmds {
		if c.Use == use {
			return c
		}
	}
	return nil
}

func TestNewStripeCmds_ConfigCommandAndFlags(t *testing.T) {
	cmds := NewStripeCmds()

	cfg := findCmd(cmds, "stripe:config")
	if cfg == nil {
		t.Fatal("NewStripeCmds() must include a stripe:config command")
	}
	for _, f := range []string{"path", "secret-env-key", "project-name", "thin-events", "thin-path"} {
		if cfg.Flags().Lookup(f) == nil {
			t.Errorf("stripe:config missing --%s flag", f)
		}
	}

	// The listener command must also expose the persistence flags so the path
	// can be set inline when starting.
	listen := findCmd(cmds, "stripe:listen")
	if listen == nil {
		t.Fatal("NewStripeCmds() must include a stripe:listen command")
	}
	for _, f := range []string{"path", "secret-env-key", "api-key", "project-name", "thin-events", "thin-path"} {
		if listen.Flags().Lookup(f) == nil {
			t.Errorf("stripe:listen missing --%s flag", f)
		}
	}

	login := findCmd(cmds, "stripe:login")
	if login == nil || login.Flags().Lookup("project-name") == nil {
		t.Fatal("NewStripeCmds() must include stripe:login with --project-name")
	}
}

// The stop command used to be registered at the root under the name
// stripe:listen, which left two root commands sharing that name and made
// `lerd stripe:listen` resolve to whichever cobra walked into first.
func TestNewStripeCmds_ListenStopIsASubcommand(t *testing.T) {
	root := &cobra.Command{Use: "lerd"}
	for _, c := range NewStripeCmds() {
		root.AddCommand(c)
	}

	listen := 0
	for _, c := range root.Commands() {
		if c.Name() == "stripe:listen" {
			listen++
		}
	}
	if listen != 1 {
		t.Fatalf("root has %d commands named stripe:listen, want 1", listen)
	}

	start, _, err := root.Find([]string{"stripe:listen"})
	if err != nil {
		t.Fatalf("finding stripe:listen: %v", err)
	}
	if start.Flags().Lookup("api-key") == nil {
		t.Error("lerd stripe:listen must resolve to the starter, which carries --api-key")
	}

	stop, _, err := root.Find([]string{"stripe:listen", "stop"})
	if err != nil {
		t.Fatalf("finding stripe:listen stop: %v", err)
	}
	if stop.Name() != "stop" {
		t.Errorf("lerd stripe:listen stop resolved to %q, want the stop subcommand", stop.Name())
	}
}

func TestStripeLoginProject_PrefersSavedThenSiteName(t *testing.T) {
	if got := stripeLoginProject(nil); got != "default" {
		t.Errorf("outside a site = %q, want default", got)
	}
	dir := t.TempDir()
	site := &config.Site{Name: "shop", Path: dir}
	if got := stripeLoginProject(site); got != "shop" {
		t.Errorf("site without a project = %q, want shop", got)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.local.yaml"), []byte("stripe:\n  project_name: acme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := stripeLoginProject(site); got != "acme" {
		t.Errorf("site with a saved project = %q, want acme", got)
	}
}

// A login inside a git worktree belongs to the parent site, which runs the
// listener; outside any site there is no site to save it to.
func TestStripeLoginSite_ResolvesAWorktreeToItsParent(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	sitePath := filepath.Join(tmp, "shop")
	checkout := filepath.Join(tmp, "shop-feature")
	meta := filepath.Join(sitePath, ".git", "worktrees", "feature")
	for _, d := range []string{meta, checkout} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(meta, "gitdir"), []byte(filepath.Join(checkout, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "shop", Path: sitePath, Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	if got := stripeLoginSite(checkout); got == nil || got.Name != "shop" {
		t.Errorf("stripeLoginSite(worktree) = %v, want the shop site", got)
	}
	if got := stripeLoginSite(sitePath); got == nil || got.Name != "shop" {
		t.Errorf("stripeLoginSite(site) = %v, want the shop site", got)
	}
	if got := stripeLoginSite(t.TempDir()); got != nil {
		t.Errorf("stripeLoginSite(unrelated) = %v, want nil", got)
	}
}

// stripe:config saves thin events and their route, an unrelated change keeps
// them, and an empty --thin-events goes back to the normal listener.
func TestStripeConfigCmd_ThinEvents(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	if err := config.AddSite(config.Site{Name: "shop", Path: dir, Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) error {
		cmd := newStripeConfigCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(args)
		return cmd.Execute()
	}
	resolve := func() config.StripeForward {
		t.Helper()
		f, err := config.ResolveStripeForward(dir, "https://shop.test", "")
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	if err := run("--path", "/webhook", "--thin-events", "v2.core.account.updated,v2.core.account.created", "--thin-path", "/thin"); err != nil {
		t.Fatal(err)
	}
	if err := run("--path", "/hook"); err != nil {
		t.Fatal(err)
	}
	if f := resolve(); f.URL != "https://shop.test/hook" || f.ThinURL != "https://shop.test/thin" || len(f.ThinEvents) != 2 {
		t.Errorf("saved = %+v", f)
	}
	if err := run("--thin-path", "/hook", "--project-name", "acme"); err == nil {
		t.Error("accepted one route for both kinds of event")
	}
	if got := config.StripeProjectName(dir); got != "" {
		t.Errorf("a refused save still set the project to %q", got)
	}
	if err := run("--thin-events", ""); err != nil {
		t.Fatal(err)
	}
	if f := resolve(); f.ThinURL != "" || len(f.ThinEvents) != 0 {
		t.Errorf("after clearing = %+v", f)
	}
}

// Starting a unit that is already running does nothing, so listening again
// with new settings has to restart it.
func TestStripeStartExplicit_RestartsARunningListener(t *testing.T) {
	swapMgr(t, &fakeServiceMgr{})
	fake := &statefulLifecycle{active: map[string]bool{"lerd-stripe-shop": true}}
	podman.UnitLifecycle = fake
	t.Cleanup(func() { podman.UnitLifecycle = nil })

	forward := config.StripeForward{URL: "https://shop.test/webhook", ThinEvents: []string{"v2.core.account.updated"}}
	if err := stripeStartExplicit("shop", config.StripeAuth{APIKey: "sk_test_x"}, forward); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fake.calls, "restart lerd-stripe-shop") {
		t.Errorf("calls = %v, want a restart", fake.calls)
	}
}

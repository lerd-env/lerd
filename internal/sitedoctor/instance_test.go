package sitedoctor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A doctor run for an instance checks that instance, not the main: its command
// checks run as it, its env checks read its values, and it probes its domain.
func TestRunWith_instanceChecksTheInstance(t *testing.T) {
	site := registerSite(t, config.Site{Name: "acme", Domains: []string{"acme.test"}})
	yaml := "instances:\n  eu:\n    env_overrides:\n      MAIL_FROM: eu@acme.test\n"
	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	asked := stubProbe(t, 200, nil)
	fw := &config.Framework{Name: "app", Doctor: &config.FrameworkDoctor{Checks: []config.DoctorCheck{
		{Name: "as_eu", Type: "command", Command: `[ "$LERD_INSTANCE" = eu ]`},
		{Name: "mail_from", Type: "env_key_set", EnvKey: "MAIL_FROM"},
	}}}
	status := func(r Response) map[string]string {
		out := map[string]string{}
		for _, c := range r.Checks {
			out[c.Name] = c.Status
		}
		return out
	}

	main := status(RunWith(context.Background(), site.Path, fw, Options{}))
	if main["as_eu"] != StatusFail || main["mail_from"] != StatusWarn {
		t.Errorf("main: as_eu=%q mail_from=%q, want the main's own fail and warn", main["as_eu"], main["mail_from"])
	}
	if *asked != "http://acme.test" {
		t.Errorf("main probed %q, want http://acme.test", *asked)
	}

	eu := status(RunWith(context.Background(), site.Path, fw, Options{Instance: "eu"}))
	if eu["as_eu"] != StatusOK || eu["mail_from"] != StatusOK {
		t.Errorf("eu: as_eu=%q mail_from=%q, want both ok as eu", eu["as_eu"], eu["mail_from"])
	}
	if *asked != "http://eu.acme.test" {
		t.Errorf("eu probed %q, want http://eu.acme.test", *asked)
	}
}

// An instance the site does not declare is refused, never checked as the main.
func TestRunWith_refusesAnUndeclaredInstance(t *testing.T) {
	site := registerSite(t, config.Site{Name: "acme", Domains: []string{"acme.test"}})
	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte("instances:\n  eu:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := RunWith(context.Background(), site.Path, &config.Framework{Name: "app"}, Options{Instance: "zz"})
	if len(r.Checks) != 1 || r.Checks[0].Status != StatusFail {
		t.Errorf("checks = %+v, want one failing check naming the refusal", r.Checks)
	}
}

// In a worktree the checks read the values the instance runs with there, the
// worktree's address and branch among them.
func TestResolveInstance_readsTheWorktreesValues(t *testing.T) {
	site := registerSite(t, config.Site{Name: "acme", Domains: []string{"acme.test"}})
	yaml := "env_overrides:\n  WIDGET_HOST: \"{{branch}}-{{domain}}\"\ninstances:\n  eu: {}\n"
	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	checkout := seedWorktree(t, site.Path, "feat")
	if err := os.WriteFile(filepath.Join(checkout, ".git"), []byte("gitdir: "+filepath.Join(site.Path, ".git", "worktrees", "feat")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run, err := resolveInstance(checkout, "eu")
	if err != nil {
		t.Fatal(err)
	}
	if got := run.values["WIDGET_HOST"]; run.domain != "feat.eu.acme.test" || got != "feat-feat.eu.acme.test" {
		t.Errorf("domain %q, WIDGET_HOST %q; want the worktree's feat.eu.acme.test in both", run.domain, got)
	}
}

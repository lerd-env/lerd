package linker

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// fakePrompter answers every question the same way and records what it was asked.
type fakePrompter struct {
	answer bool
	asked  []string
}

func (f *fakePrompter) Confirm(question string, _ bool) bool {
	f.asked = append(f.asked, question)
	return f.answer
}

func (f *fakePrompter) Choose(title string, _ []string) (int, error) {
	f.asked = append(f.asked, title)
	return 0, nil
}

// recorder collects everything a link reported.
type recorder struct {
	lines []string
	warns []string
	steps []string
	fails []string
}

func (r *recorder) Step(label string) Step {
	r.steps = append(r.steps, label)
	return &recStep{r: r, label: label}
}
func (r *recorder) Line(msg string) { r.lines = append(r.lines, msg) }
func (r *recorder) Warn(format string, a ...any) {
	r.warns = append(r.warns, fmt.Sprintf(format, a...))
}
func (r *recorder) Val(s string) string { return s }

func (r *recorder) saw(haystack []string, needle string) bool {
	for _, s := range haystack {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

type recStep struct {
	r     *recorder
	label string
}

func (s *recStep) OK(string)      {}
func (s *recStep) Fail(err error) { s.r.fails = append(s.r.fails, s.label) }

func clampedPlan() *Plan {
	return &Plan{
		Mode:           ModeFPM,
		PHPMin:         "8.2",
		PHPMax:         "8.4",
		PHPSuggestion:  "8.4",
		FrameworkLabel: "Laravel 11",
		Site:           config.Site{Name: "myapp", PHPVersion: "8.2"},
	}
}

func TestOfferBetterPHP_adoptsTheVersionWhenTheOfferIsAccepted(t *testing.T) {
	plan := clampedPlan()
	prompt := &fakePrompter{answer: true}
	built := ""
	deps := Deps{EnsureFPMQuadlet: func(v string) error { built = v; return nil }}
	r := &recorder{}

	if err := offerBetterPHP(plan, Policy{Prompt: prompt, ImageBuild: true}, deps, r); err != nil {
		t.Fatal(err)
	}
	if built != "8.4" {
		t.Errorf("built %q, want 8.4", built)
	}
	if plan.Site.PHPVersion != "8.4" {
		t.Errorf("php = %q, want 8.4 after accepting the offer", plan.Site.PHPVersion)
	}
}

func TestOfferBetterPHP_keepsTheCurrentVersionWhenDeclined(t *testing.T) {
	plan := clampedPlan()
	deps := Deps{EnsureFPMQuadlet: func(string) error { t.Fatal("must not build after a decline"); return nil }}

	if err := offerBetterPHP(plan, Policy{Prompt: &fakePrompter{}, ImageBuild: true}, deps, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if plan.Site.PHPVersion != "8.2" {
		t.Errorf("php = %q, want the version it already had", plan.Site.PHPVersion)
	}
}

func TestOfferBetterPHP_keepsTheCurrentVersionWhenTheBuildFails(t *testing.T) {
	plan := clampedPlan()
	deps := Deps{EnsureFPMQuadlet: func(string) error { return errors.New("no network") }}
	r := &recorder{}

	if err := offerBetterPHP(plan, Policy{Prompt: &fakePrompter{answer: true}, ImageBuild: true}, deps, r); err != nil {
		t.Fatalf("a failed build must not fail the link: %v", err)
	}
	if plan.Site.PHPVersion != "8.2" {
		t.Errorf("php = %q, want the version it already had", plan.Site.PHPVersion)
	}
	if len(r.fails) == 0 {
		t.Error("the failed build was not reported")
	}
}

// Without a prompter there is nobody to ask, so the clamp is reported rather
// than a PHP image being built behind the user's back.
func TestOfferBetterPHP_withoutAPrompterReportsTheClampAndBuildsNothing(t *testing.T) {
	plan := clampedPlan()
	deps := Deps{EnsureFPMQuadlet: func(string) error { t.Fatal("must not build without consent"); return nil }}
	r := &recorder{}

	if err := offerBetterPHP(plan, Policy{ImageBuild: true}, deps, r); err != nil {
		t.Fatal(err)
	}
	if plan.Site.PHPVersion != "8.2" {
		t.Errorf("php = %q, want 8.2", plan.Site.PHPVersion)
	}
	if !r.saw(r.lines, "supports 8.2–8.4") {
		t.Errorf("clamp was not reported, lines = %v", r.lines)
	}
}

func TestOfferBetterPHP_saysNothingWhenTheVersionIsUnconstrained(t *testing.T) {
	plan := &Plan{Mode: ModeFPM, Site: config.Site{PHPVersion: "8.4"}}
	r := &recorder{}

	if err := offerBetterPHP(plan, Policy{}, Deps{}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.lines) != 0 {
		t.Errorf("lines = %v, want none", r.lines)
	}
}

// withFPMImageExists swaps the image-existence seam for one test.
func withFPMImageExists(t *testing.T, exists bool) {
	t.Helper()
	prev := fpmImageExists
	fpmImageExists = func(string) bool { return exists }
	t.Cleanup(func() { fpmImageExists = prev })
}

// withFPMRunning swaps the running seam for one test.
func withFPMRunning(t *testing.T, running bool) {
	t.Helper()
	prev := fpmRunning
	fpmRunning = func(string) bool { return running }
	t.Cleanup(func() { fpmRunning = prev })
}

// Removing a PHP version keeps its image, so a link onto it found the image,
// skipped it, and setup ran against a container that was not there.
func TestEnsureServableFPMImage_startsARemovedVersionWhoseImageIsLeft(t *testing.T) {
	withFPMImageExists(t, true)
	withFPMRunning(t, false)
	ensured := ""
	r := &recorder{}
	d := Deps{EnsureFPMQuadlet: func(v string) error { ensured = v; return nil }}

	if err := ensureServableFPMImage(&Plan{Mode: ModeFPM}, fpmSite(), Policy{ImageBuild: true}, d, r); err != nil {
		t.Fatal(err)
	}
	if ensured != "8.1" || !r.saw(r.steps, "starting PHP 8.1") {
		t.Errorf("ensured %q, steps = %v, want 8.1 started", ensured, r.steps)
	}

	d.EnsureFPMQuadlet = func(string) error { return errors.New("unit failed") }
	if err := ensureServableFPMImage(&Plan{Mode: ModeFPM}, fpmSite(), Policy{ImageBuild: true}, d, r); err == nil {
		t.Error("a PHP that does not start must stop the link")
	}
}

func fpmSite() config.Site {
	return config.Site{Name: "myapp", PHPVersion: "8.1"}
}

// Linking onto a version whose image was never built must build it, so the site
// serves instead of answering 502. This is the core of issue #1164.
func TestEnsureServableFPMImage_buildsAMissingVersion(t *testing.T) {
	withFPMImageExists(t, false)
	built := ""
	d := Deps{EnsureFPMQuadlet: func(v string) error { built = v; return nil }}
	r := &recorder{}

	ensureServableFPMImage(&Plan{Mode: ModeFPM}, fpmSite(), Policy{ImageBuild: true}, d, r)

	if built != "8.1" {
		t.Errorf("built %q, want the selected version 8.1", built)
	}
	if !r.saw(r.steps, "building PHP 8.1 image") {
		t.Errorf("the build was not reported as a step, steps = %v", r.steps)
	}
	if len(r.warns) != 0 {
		t.Errorf("a successful build must not warn, warns = %v", r.warns)
	}
}

// An already-built version is left alone: no build, no warning.
func TestEnsureServableFPMImage_skipsAnExistingImage(t *testing.T) {
	withFPMImageExists(t, true)
	withFPMRunning(t, true)
	d := Deps{EnsureFPMQuadlet: func(string) error { t.Fatal("must not build an image that exists"); return nil }}
	r := &recorder{}

	ensureServableFPMImage(&Plan{Mode: ModeFPM}, fpmSite(), Policy{ImageBuild: true}, d, r)

	if len(r.steps) != 0 || len(r.warns) != 0 {
		t.Errorf("an existing image needs no work, steps = %v warns = %v", r.steps, r.warns)
	}
}

// A failed build stops the link and says which version it could not install.
func TestEnsureServableFPMImage_stopsWhenTheBuildFails(t *testing.T) {
	withFPMImageExists(t, false)
	d := Deps{EnsureFPMQuadlet: func(string) error { return errors.New("no network") }}
	r := &recorder{}

	err := ensureServableFPMImage(&Plan{Mode: ModeFPM}, fpmSite(), Policy{ImageBuild: true}, d, r)

	if len(r.fails) == 0 {
		t.Error("the failed build was not reported")
	}
	if err == nil || !strings.Contains(err.Error(), "PHP 8.1") {
		t.Errorf("err = %v, want it to name PHP 8.1", err)
	}
}

// A parked project the watcher links onto a version with no image gets it built
// then, since install only builds for linked sites and nothing else would.
func TestEnsureServableFPMImage_watcherBuildsAMissingImage(t *testing.T) {
	withFPMImageExists(t, false)
	built := ""

	ensureServableFPMImage(&Plan{Mode: ModeFPM}, fpmSite(), WatcherPolicy(),
		Deps{EnsureFPMQuadlet: func(v string) error { built = v; return nil }}, &recorder{})

	if built != "8.1" {
		t.Errorf("built = %q, want the site's 8.1 image built on link", built)
	}
}

// A caller that cannot build (no builder wired, or builds withheld) warns plainly
// instead of registering a silent 502.
func TestEnsureServableFPMImage_warnsWhenBuildsAreWithheld(t *testing.T) {
	withFPMImageExists(t, false)
	r := &recorder{}

	ensureServableFPMImage(&Plan{Mode: ModeFPM}, fpmSite(), Policy{ImageBuild: false},
		Deps{EnsureFPMQuadlet: func(string) error { t.Fatal("must not build when withheld"); return nil }}, r)

	if !r.saw(r.warns, "lerd php:rebuild 8.1") {
		t.Errorf("the warning must name the rebuild command, warns = %v", r.warns)
	}
	if len(r.steps) != 0 {
		t.Errorf("nothing should be built, steps = %v", r.steps)
	}
}

// Per-site runtimes build their own image in their finisher, so this check only
// governs the shared FPM mode.
func TestEnsureServableFPMImage_ignoresNonFPMModes(t *testing.T) {
	withFPMImageExists(t, false)
	for _, mode := range []Mode{ModeFrankenPHP, ModeCustomFPM, ModeCustomContainer, ModeHostProxy} {
		r := &recorder{}
		ensureServableFPMImage(&Plan{Mode: mode}, fpmSite(), Policy{ImageBuild: true},
			Deps{EnsureFPMQuadlet: func(string) error { t.Fatalf("must not build for %s", mode); return nil }}, r)
		if len(r.steps) != 0 || len(r.warns) != 0 {
			t.Errorf("%s should be untouched, steps = %v warns = %v", mode, r.steps, r.warns)
		}
	}
}

func proxyPlan(command string) *Plan {
	return &Plan{
		Mode:         ModeHostProxy,
		ProxyCommand: command,
		Site:         config.Site{Name: "web", HostPort: 5173, HostCommand: command},
	}
}

// A caller that does not run repository commands still gets the proxy vhost,
// but the dev command is dropped rather than supervised.
func TestGateProxyCommand_dropsTheCommandWhenRepoCommandsAreWithheld(t *testing.T) {
	plan := proxyPlan("npm run dev")
	r := &recorder{}

	if err := gateProxyCommand(plan, WatcherPolicy(), r); err != nil {
		t.Fatalf("withholding the command must not fail the link: %v", err)
	}
	if plan.Site.HostCommand != "" {
		t.Errorf("host command = %q, want it cleared", plan.Site.HostCommand)
	}
	if !r.saw(r.warns, "does not run repository commands") {
		t.Errorf("the drop was not reported, warns = %v", r.warns)
	}
}

// An app relinked by a project change keeps the dev command it was already
// approved for, even with no terminal to ask again.
func TestGateProxyCommand_keepsACommandApprovedBeforeARelink(t *testing.T) {
	plan := proxyPlan("npm run dev")
	plan.Site.Path = "/srv/web"
	p := Policy{RepoCommands: true, ApprovedCommands: map[string]string{"/srv/web": "npm run dev"}}
	if err := gateProxyCommand(plan, p, &recorder{}); err != nil {
		t.Fatalf("an already approved command must pass: %v", err)
	}
	if plan.Site.HostCommand != "npm run dev" {
		t.Errorf("host command = %q, want it kept", plan.Site.HostCommand)
	}
}

// A changed command is a new command: the earlier approval does not cover it.
func TestGateProxyCommand_approvalDoesNotCoverAChangedCommand(t *testing.T) {
	plan := proxyPlan("npm run evil")
	plan.Site.Path = "/srv/web"
	p := Policy{RepoCommands: true, ApprovedCommands: map[string]string{"/srv/web": "npm run dev"}}
	if err := gateProxyCommand(plan, p, &recorder{}); err == nil {
		t.Fatal("a changed command must still need consent")
	}
}

func TestGateProxyCommand_proxyOnlyNeedsNoConsent(t *testing.T) {
	plan := proxyPlan("")
	if err := gateProxyCommand(plan, WatcherPolicy(), &recorder{}); err != nil {
		t.Fatalf("a proxy-only site supervises nothing: %v", err)
	}
	if plan.Site.HostCommand != "" {
		t.Errorf("host command = %q, want empty", plan.Site.HostCommand)
	}
}

func TestProvisionLabels(t *testing.T) {
	r := &recorder{}
	site := config.Site{PHPVersion: "8.4", NodeVersion: "22", ContainerPort: 3000}

	cases := map[Mode]string{
		ModeCustomContainer: "",
		ModeHostProxy:       "",
		ModeCustomFPM:       "building custom FPM image",
		ModeFrankenPHP:      "provisioning FrankenPHP runtime",
		ModeFPM:             "provisioning PHP-FPM runtime",
	}
	for mode, want := range cases {
		label, detail := provisionLabels(&Plan{Mode: mode}, site, r)
		if label != want {
			t.Errorf("%s label = %q, want %q", mode, label, want)
		}
		if want == "" && detail != "" {
			t.Errorf("%s detail = %q, want empty alongside an empty label", mode, detail)
		}
	}
}

func TestPolicies_capabilities(t *testing.T) {
	cli := CLIPolicy("", false, &fakePrompter{})
	if !cli.ProjectWrites || !cli.Services || !cli.Certs || !cli.RepoCommands || !cli.ImageBuild {
		t.Errorf("the CLI policy must grant everything: %+v", cli)
	}
	if cli.SkipRegistered {
		t.Error("a user-invoked link re-links an already registered path")
	}

	w := WatcherPolicy()
	if w.ProjectWrites || w.Services || w.Certs || w.RepoCommands || w.Prompt != nil {
		t.Errorf("the watcher policy must grant nothing beyond lerd's own image build: %+v", w)
	}
	if !w.ImageBuild {
		t.Error("the watcher must build the PHP image a linked site lands on")
	}
	if !w.SkipRegistered {
		t.Error("the watcher must skip an already registered path")
	}
}

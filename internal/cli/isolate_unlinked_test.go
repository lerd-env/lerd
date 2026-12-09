package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// isolate in a directory that is not linked yet wrote any version and reported
// it pinned, then the next link moved the site into the framework's range.

func TestPinUnlinkedDir_refusesAVersionTheFrameworkRulesOut(t *testing.T) {
	dir := unlinkedLaravel9(t)

	err := pinUnlinkedDir(dir, "8.5", "8.5", false)
	if err == nil || !strings.Contains(err.Error(), "lerd isolate 8.5 --force") {
		t.Fatalf("err = %v, want a refusal naming --force", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, ".php-version")); !os.IsNotExist(statErr) {
		t.Error("a refused pin wrote .php-version")
	}
}

func TestPinUnlinkedDir_forcedPinSaysLinkWillMoveIt(t *testing.T) {
	dir := unlinkedLaravel9(t)

	var err error
	out := captureStdout(t, func() { err = pinUnlinkedDir(dir, "8.5", "8.5", true) })
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, ".php-version")); strings.TrimSpace(string(got)) != "8.5" {
		t.Errorf(".php-version = %q, want 8.5", got)
	}
	if !strings.Contains(out, "PHP 8.2") || !strings.Contains(out, "lerd isolate 8.5 --force") {
		t.Errorf("output %q should say link runs it on 8.2 and how to switch after", out)
	}
}

func TestPinUnlinkedDir_pinsAVersionInsideTheRangeQuietly(t *testing.T) {
	dir := unlinkedLaravel9(t)

	var err error
	out := captureStdout(t, func() { err = pinUnlinkedDir(dir, "8.1", "8.1", false) })
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, ".php-version")); strings.TrimSpace(string(got)) != "8.1" {
		t.Errorf(".php-version = %q, want 8.1", got)
	}
	if strings.Contains(out, "--force") {
		t.Errorf("output %q warns about a pin the range allows", out)
	}
}

// unlinkedLaravel9 is a Laravel 9 project, whose definition allows 8.0–8.2,
// that is not a site.
func unlinkedLaravel9(t *testing.T) string {
	t.Helper()
	isolateUnitDir(t)
	storeDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	def := "name: laravel\nlabel: Laravel\nversion: \"9\"\npublic_dir: public\n" +
		"php:\n  min: \"8.0\"\n  max: \"8.2\"\n" +
		"detect:\n  - composer: laravel/framework\n"
	if err := os.WriteFile(filepath.Join(storeDir, "laravel@9.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	composer := `{"require":{"php":"^8.0","laravel/framework":"^9.1"}}`
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(composer), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// lerd unlink keeps the site in the registry marked ignored, so isolate there
// took the linked path and switched a site nothing serves.
func TestLinkedSiteAt_treatsAnUnlinkedSiteAsNoSite(t *testing.T) {
	dir := unlinkedLaravel9(t)
	if err := config.AddSite(config.Site{Name: "gone", Domains: []string{"gone.test"}, Path: dir, Ignored: true}); err != nil {
		t.Fatal(err)
	}
	if site := linkedSiteAt(dir); site != nil {
		t.Errorf("linkedSiteAt returned the ignored site %q", site.Name)
	}
}

func TestLinkedSiteAt_findsALinkedSite(t *testing.T) {
	dir := unlinkedLaravel9(t)
	if err := config.AddSite(config.Site{Name: "here", Domains: []string{"here.test"}, Path: dir}); err != nil {
		t.Fatal(err)
	}
	if site := linkedSiteAt(dir); site == nil || site.Name != "here" {
		t.Errorf("linkedSiteAt = %v, want the site here", site)
	}
}

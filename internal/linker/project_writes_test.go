package linker

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// A project that declares no domains gets the one the link derives from its
// directory, so writing it back only dirtied the committed file.
func TestSyncDomains_leavesADerivedDomainOutOfTheProject(t *testing.T) {
	dir := projectDir(t, "demo", "php_version: \"8.4\"\n")
	p := CLIPolicy("", false, nil)
	plan, err := Resolve(dir, testConfig(), p)
	if err != nil {
		t.Fatal(err)
	}

	syncDomains(plan, plan.Site, p, "test")

	if got := readFile(t, filepath.Join(dir, ".lerd.yaml")); strings.Contains(got, "domains") {
		t.Errorf(".lerd.yaml = %q, want no domains written for the derived one", got)
	}
}

// A project that does declare domains keeps them in step with the registry.
func TestSyncDomains_keepsDeclaredDomainsInStep(t *testing.T) {
	dir := projectDir(t, "demo", "domains:\n  - demo\n")
	p := CLIPolicy("", false, nil)
	plan, err := Resolve(dir, testConfig(), p)
	if err != nil {
		t.Fatal(err)
	}
	site := plan.Site
	site.Domains = append(site.Domains, "api.test")

	syncDomains(plan, site, p, "test")

	if got := readFile(t, filepath.Join(dir, ".lerd.yaml")); !strings.Contains(got, "api") {
		t.Errorf(".lerd.yaml = %q, want the api domain synced", got)
	}
}

// A name the user asked for is a choice the directory cannot reproduce, so it
// is recorded for the next machine that links the project.
func TestSyncDomains_recordsAnExplicitName(t *testing.T) {
	dir := projectDir(t, "demo", "php_version: \"8.4\"\n")
	p := CLIPolicy("shop", false, nil)
	plan, err := Resolve(dir, testConfig(), p)
	if err != nil {
		t.Fatal(err)
	}

	syncDomains(plan, plan.Site, p, "test")

	if got := readFile(t, filepath.Join(dir, ".lerd.yaml")); !strings.Contains(got, "shop") {
		t.Errorf(".lerd.yaml = %q, want the requested shop domain", got)
	}
}

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	// The developer's own global ignores could hide the file whatever lerd does.
	runGit(t, dir, "config", "core.excludesFile", os.DevNull)
	return dir
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// untrackedLocalFile reports whether git status in dir lists .lerd.local.yaml.
func untrackedLocalFile(t *testing.T, dir string) bool {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(out), config.LocalOverrideFile)
}

func writeLocalFile(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, config.LocalOverrideFile), []byte("php_version: \"8.4\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A project in a monorepo's subfolder has no .git of its own; git still knows
// where the repository's exclude file is and the project's path inside it.
func TestExcludeLocalOverride_reachesAProjectInASubfolder(t *testing.T) {
	repo := gitRepo(t)
	app := filepath.Join(repo, "apps", "api")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, app)
	if !untrackedLocalFile(t, app) {
		t.Fatal("precondition: git status should list the local file before it is excluded")
	}

	ExcludeLocalOverride(app)

	if untrackedLocalFile(t, app) {
		t.Error("git status in the subfolder project still lists the local file")
	}
}

// A worktree's .git is a file pointing at the repository it shares.
func TestExcludeLocalOverride_reachesAWorktreeCheckout(t *testing.T) {
	repo := gitRepo(t)
	runGit(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	wt := filepath.Join(t.TempDir(), "shop-feature")
	runGit(t, repo, "worktree", "add", "-q", "-b", "feature", wt)
	writeLocalFile(t, wt)
	if !untrackedLocalFile(t, wt) {
		t.Fatal("precondition: git status should list the local file before it is excluded")
	}

	ExcludeLocalOverride(wt)

	if untrackedLocalFile(t, wt) {
		t.Error("git status in the worktree still lists the local file")
	}
}

// A hand-written local override is untracked by design, so the link keeps it
// out of the working tree status the way lerd's own writes of it already do.
func TestExcludeLocalOverride_excludesAnExistingLocalFile(t *testing.T) {
	dir := gitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, config.LocalOverrideFile), []byte("php_version: \"8.4\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ExcludeLocalOverride(dir)
	ExcludeLocalOverride(dir)

	got := readFile(t, filepath.Join(dir, ".git", "info", "exclude"))
	if strings.Count(got, "/"+config.LocalOverrideFile) != 1 {
		t.Errorf("exclude = %q, want the local file listed once", got)
	}
}

func TestExcludeLocalOverride_leavesARepoWithoutALocalFileAlone(t *testing.T) {
	dir := gitRepo(t)

	ExcludeLocalOverride(dir)

	if got := readFile(t, filepath.Join(dir, ".git", "info", "exclude")); strings.Contains(got, config.LocalOverrideFile) {
		t.Errorf("exclude = %q, want the local file left out", got)
	}
}

func TestExcludeLocalOverride_ignoresADirectoryOutsideGit(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, config.LocalOverrideFile), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ExcludeLocalOverride(dir)

	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Errorf("a .git directory was created outside a repository: %v", err)
	}
}

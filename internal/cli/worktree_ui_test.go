package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func gitInitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-qm", "init")
	run("branch", "feat-existing")
	return dir
}

func TestNormalizeAddRequest(t *testing.T) {
	repo := gitInitRepo(t)

	// A local branch passes through untouched.
	in := WorktreeAddRequest{ExistingBranch: "feat-existing", DBChoice: "share", Build: "auto"}
	if got := normalizeAddRequest(repo, in); !reflect.DeepEqual(got, in) {
		t.Fatalf("local branch should pass through: got %+v", got)
	}

	// A non-local ref becomes a new-branch request named after its basename.
	got := normalizeAddRequest(repo, WorktreeAddRequest{ExistingBranch: "origin/feat-remote", DBChoice: "empty", RunMigrations: true, Build: "skip"})
	want := WorktreeAddRequest{NewBranch: "feat-remote", BaseRef: "origin/feat-remote", DBChoice: "empty", RunMigrations: true, Build: "skip"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("remote ref:\n got %+v\nwant %+v", got, want)
	}

	// New-branch requests are left alone.
	nb := WorktreeAddRequest{NewBranch: "feat-x", BaseRef: "main"}
	if got := normalizeAddRequest(repo, nb); !reflect.DeepEqual(got, nb) {
		t.Fatalf("new branch should pass through: got %+v", got)
	}
}

func TestBuildWorktreeAddGitArgs(t *testing.T) {
	cases := []struct {
		name    string
		req     WorktreeAddRequest
		path    string
		want    []string
		wantErr bool
	}{
		{
			name: "new branch, no base ref",
			req:  WorktreeAddRequest{NewBranch: "feat/x"},
			path: "/code/app-feat-x",
			want: []string{"worktree", "add", "-b", "feat/x", "/code/app-feat-x"},
		},
		{
			name: "new branch with base ref",
			req:  WorktreeAddRequest{NewBranch: "feat/x", BaseRef: "main"},
			path: "/code/app-feat-x",
			want: []string{"worktree", "add", "-b", "feat/x", "/code/app-feat-x", "main"},
		},
		{
			name: "existing branch",
			req:  WorktreeAddRequest{ExistingBranch: "hotfix"},
			path: "/code/app-hotfix",
			want: []string{"worktree", "add", "/code/app-hotfix", "hotfix"},
		},
		{
			name:    "neither branch set",
			req:     WorktreeAddRequest{},
			path:    "/code/app-x",
			wantErr: true,
		},
		{
			name:    "both branches set",
			req:     WorktreeAddRequest{NewBranch: "a", ExistingBranch: "b"},
			path:    "/code/app-x",
			wantErr: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := buildWorktreeAddGitArgs(c.req, c.path)
			if c.wantErr {
				if err == nil {
					t.Fatalf("expected error, got args %v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("args mismatch:\n got %v\nwant %v", got, c.want)
			}
		})
	}
}

func TestEnsureLocalOverrideExcluded(t *testing.T) {
	sitePath := gitRepo(t, "")
	for i := 0; i < 2; i++ {
		if err := ensureLocalOverrideExcluded(sitePath); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(filepath.Join(sitePath, ".git", "info", "exclude"))
	if n := strings.Count(string(data), "/.lerd.local.yaml\n"); n != 1 {
		t.Errorf("exclude has the pattern %d times, want once: %q", n, data)
	}
}

func TestApplyWorktreeDBChoice_noopChoices(t *testing.T) {
	// "share" and "" must not touch the registry or any database, so they
	// succeed even for a site that doesn't exist.
	site := &config.Site{Name: "ghost", Path: t.TempDir(), Domains: []string{"ghost.test"}}
	for _, c := range []string{"", "share"} {
		if err := ApplyWorktreeDBChoice(site, "feat-x", c, nil); err != nil {
			t.Fatalf("choice %q: unexpected error %v", c, err)
		}
	}
	if err := ApplyWorktreeDBChoice(site, "feat-x", "bogus", nil); err == nil {
		t.Fatal("expected error for unknown db choice")
	}
}

func TestRemoveWorktreeAndCleanup_unknownBranch(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	site := &config.Site{Name: "acme", Path: t.TempDir(), Domains: []string{"acme.test"}}
	if err := RemoveWorktreeAndCleanup(site, "nope", false, false, nil); err == nil {
		t.Fatal("expected error removing a branch with no worktree")
	}
}

func TestResolveBuildChoice(t *testing.T) {
	eligible := []string{"vite", "mix"}
	optedIn := []string{"vite"}
	scripts := []string{"build", "prod"}

	cases := []struct {
		name      string
		requested string
		eligible  []string
		optedIn   []string
		scripts   []string
		wantKind  string
		wantVal   string
	}{
		{"skip", "skip", eligible, optedIn, scripts, "skip", ""},
		{"auto picks opted-in worker", "auto", eligible, optedIn, scripts, "worker", "vite"},
		{"empty string == auto", "", eligible, optedIn, scripts, "worker", "vite"},
		{"auto falls back to first script", "auto", nil, nil, scripts, "script", "build"},
		{"auto falls back to skip", "auto", nil, nil, nil, "skip", ""},
		{"explicit eligible worker", "worker:mix", eligible, optedIn, scripts, "worker", "mix"},
		{"explicit script", "script:prod", eligible, optedIn, scripts, "script", "prod"},
		{"unavailable worker falls back to auto", "worker:gone", eligible, optedIn, scripts, "worker", "vite"},
		{"unavailable script falls back to auto", "script:gone", nil, nil, scripts, "script", "build"},
		{"garbage falls back to auto", "???", eligible, optedIn, scripts, "worker", "vite"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			k, v := resolveBuildChoice(c.requested, c.eligible, c.optedIn, c.scripts)
			if k != c.wantKind || v != c.wantVal {
				t.Fatalf("got (%q,%q) want (%q,%q)", k, v, c.wantKind, c.wantVal)
			}
		})
	}
}

func TestLogAutoBuildResolution(t *testing.T) {
	cases := []struct {
		name     string
		kind     string
		value    string
		contains []string
	}{
		{
			name:     "worker explains opt-in and that no build runs",
			kind:     "worker",
			value:    "vite",
			contains: []string{"Automatic", "asset worker", "\"vite\"", "opted-in", "replaces_build", "No `npm run build`"},
		},
		{
			name:     "script reports the chosen npm script",
			kind:     "script",
			value:    "build",
			contains: []string{"Automatic", "`npm run build`", "no asset worker opted in"},
		},
		{
			name:     "skip lists candidate script names and warns about manifest",
			kind:     "skip",
			value:    "",
			contains: []string{"Automatic", "nothing to do", "build/prod/build:prod/build-prod/production", "ViteManifestNotFoundException"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			logAutoBuildResolution(&buf, c.kind, c.value)
			got := buf.String()
			for _, want := range c.contains {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in output:\n%s", want, got)
				}
			}
		})
	}

	t.Run("unknown kind emits nothing", func(t *testing.T) {
		var buf bytes.Buffer
		logAutoBuildResolution(&buf, "weird", "x")
		if buf.Len() != 0 {
			t.Errorf("expected no output, got %q", buf.String())
		}
	})
}

// A worker left running while git deletes the tree writes back into it (Vite
// recreates its cache) and the removal fails half done, so the workers stop
// while the checkout is still there.
func TestRemoveWorktreeAndCleanup_stopsWorkersBeforeGitRemovesTheTree(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	repo := gitRepo(t, "")
	if out, err := exec.Command("git", "-C", repo, "commit", "-q", "--allow-empty", "-m", "init").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	wt := filepath.Join(repo, filepath.Base(repo)+"-feat")
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-q", wt, "-b", "feat").CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	site := &config.Site{Name: "acme", Path: repo, Domains: []string{"acme.test"}}

	treeThereAtStop := false
	orig := stopWorktreeUnitsFn
	stopWorktreeUnitsFn = func(siteName, wtBase string) {
		_, err := os.Stat(wt)
		treeThereAtStop = err == nil && siteName == "acme" && wtBase == filepath.Base(wt)
	}
	t.Cleanup(func() { stopWorktreeUnitsFn = orig })

	if err := RemoveWorktreeAndCleanup(site, "feat", false, false, nil); err != nil {
		t.Fatalf("RemoveWorktreeAndCleanup: %v", err)
	}
	if !treeThereAtStop {
		t.Error("the worktree's workers were not stopped while its checkout still existed")
	}
}

// The dashboard's add refuses a FrankenPHP worktree while nginx runs on the host,
// before git creates anything.
func TestRunWorktreeAdd_refusesAFrankenPHPWorktreeWithNginxOnTheHost(t *testing.T) {
	repo := gitInitRepo(t)
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := config.SetNginxOnHost(true); err != nil {
		t.Fatal(err)
	}
	site := &config.Site{Name: "franken", Domains: []string{"franken.test"}, Path: repo, Runtime: "frankenphp"}

	_, _, _, err := RunWorktreeAdd(site, WorktreeAddRequest{NewBranch: "feature", Build: "skip"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "lerd php:runtime container") {
		t.Fatalf("RunWorktreeAdd = %v, want a refusal naming the way out", err)
	}
	if out, _ := exec.Command("git", "-C", repo, "branch", "--list", "feature").Output(); len(out) > 0 {
		t.Error("git created the worktree's branch before the refusal")
	}
}

func TestWorktreeAddCmd_refusesAFrankenPHPWorktreeWithNginxOnTheHost(t *testing.T) {
	repo := gitInitRepo(t)
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := config.AddSite(config.Site{Name: "franken", Domains: []string{"franken.test"}, Path: repo, Runtime: "frankenphp"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SetNginxOnHost(true); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	cmd := newWorktreeAddCmd()
	cmd.SetArgs([]string{"-b", "feature", filepath.Join(repo, "feature")})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "lerd php:runtime container") {
		t.Fatalf("lerd worktree add = %v, want a refusal naming the way out", err)
	}
	if out, _ := exec.Command("git", "-C", repo, "branch", "--list", "feature").Output(); len(out) > 0 {
		t.Error("git created the worktree's branch before the refusal")
	}
}

// Removing a worktree from the dashboard forgets its started mark itself, since
// the watcher that would otherwise do it may be down.
func TestRemoveWorktreeAndCleanup_forgetsTheStartedMark(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	repo := gitRepo(t, "")
	if out, err := exec.Command("git", "-C", repo, "commit", "-q", "--allow-empty", "-m", "init").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	wt := filepath.Join(repo, filepath.Base(repo)+"-feat")
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-q", wt, "-b", "feat").CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	site := config.Site{Name: "acme", Path: repo, Domains: []string{"acme.test"}, HostPort: 3000}
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}
	if err := config.MarkWorktreeHostStarted("acme", filepath.Base(wt)); err != nil {
		t.Fatal(err)
	}
	orig := stopWorktreeUnitsFn
	stopWorktreeUnitsFn = func(string, string) {}
	t.Cleanup(func() { stopWorktreeUnitsFn = orig })

	if err := RemoveWorktreeAndCleanup(&site, "feat", false, false, nil); err != nil {
		t.Fatalf("RemoveWorktreeAndCleanup: %v", err)
	}
	if s, err := config.FindSite("acme"); err != nil || len(s.WorktreeHostStarted) != 0 {
		t.Errorf("WorktreeHostStarted = %v (err %v), want none", s.WorktreeHostStarted, err)
	}
}

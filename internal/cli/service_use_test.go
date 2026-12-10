package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func saveExternal(t *testing.T, svc *config.CustomService, password string) {
	t.Helper()
	if err := config.SaveCustomService(svc); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(config.ServiceFilesDir(svc.Name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ExternalDBPasswordFile(svc.Name), []byte(password), 0o600); err != nil {
		t.Fatal(err)
	}
}

// service use swaps the service filling the role for the server and writes the
// keys the framework reads for it, so lerd's own container is never started.
func TestUseService_PointsTheSiteAtAnExternalServer(t *testing.T) {
	for name, tc := range map[string]struct {
		svc      *config.CustomService
		password string
		yaml     string
		want     []string
	}{
		"redis": {
			&config.CustomService{Name: "cache", Family: "redis",
				EnvVars:  []string{"REDIS_HOST=lerd-redis", "REDIS_PORT=6379", "REDIS_PASSWORD=null", "CACHE_STORE=redis"},
				External: &config.ExternalDB{Host: "cache.lan", Port: 6380}},
			"pw", "services:\n  - redis\n",
			[]string{"REDIS_HOST=cache.lan\n", "REDIS_PORT=6380\n", "REDIS_PASSWORD=pw\n", "CACHE_STORE=redis\n"},
		},
		"redis with an ACL user": {
			&config.CustomService{Name: "cache", Family: "redis",
				EnvVars:  []string{"REDIS_HOST=lerd-redis", "REDIS_PORT=6379", "REDIS_PASSWORD=null", "REDIS_USERNAME=null", "CACHE_STORE=redis"},
				External: &config.ExternalDB{Host: "cache.lan", Port: 6380, User: "app"}},
			"pw", "services:\n  - redis\n",
			[]string{"REDIS_PASSWORD=pw\n", "REDIS_USERNAME=app\n"},
		},
		"meilisearch": {
			&config.CustomService{Name: "search", Family: "meilisearch",
				EnvVars:  []string{"SCOUT_DRIVER=meilisearch", "MEILISEARCH_HOST=http://lerd-meilisearch:7700"},
				External: &config.ExternalDB{Host: "search.lan", Port: 443, Scheme: "https"}},
			"key", "services:\n  - meilisearch\n",
			[]string{"MEILISEARCH_HOST=https://search.lan:443\n", "SCOUT_DRIVER=meilisearch\n"},
		},
		"mail": {
			&config.CustomService{Name: "mail", Family: "mailpit",
				EnvVars:  []string{"MAIL_MAILER=smtp", "MAIL_HOST=lerd-mailpit", "MAIL_PORT=1025"},
				External: &config.ExternalDB{Host: "smtp.lan", Port: 2525}},
			"", "services:\n  - mailpit\n",
			[]string{"MAIL_HOST=smtp.lan\n", "MAIL_PORT=2525\n", "MAIL_USERNAME=null\n"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=sqlite\n")
			if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(tc.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			saveExternal(t, tc.svc, tc.password)
			if err := useService(dir, tc.svc.Name); err != nil {
				t.Fatal(err)
			}
			got := envOf(t, dir)
			for _, line := range tc.want {
				if !strings.Contains(got, line) {
					t.Errorf("env lacks %q:\n%s", line, got)
				}
			}
			role := tc.svc.Family
			if slices.Contains(calls.started, role) {
				t.Errorf("started lerd's %s: %+v", role, calls.started)
			}
			proj, _ := config.LoadProjectConfig(dir)
			var listed []string
			for _, s := range proj.Services {
				listed = append(listed, s.Name)
			}
			if strings.Join(listed, ",") != tc.svc.Name {
				t.Errorf(".lerd.yaml services = %v", listed)
			}
		})
	}
}

// Moving from an ACL server to one without a user puts the username back to null.
func TestUseService_ASecondRedisWithoutAUserClearsTheFirstsUsername(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=sqlite\n")
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("services:\n  - redis\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	vars := []string{"REDIS_HOST=lerd-redis", "REDIS_PORT=6379", "REDIS_PASSWORD=null", "REDIS_USERNAME=null"}
	saveExternal(t, &config.CustomService{Name: "acl", Family: "redis", EnvVars: vars, External: &config.ExternalDB{Host: "a.lan", Port: 6380, User: "app"}}, "pw")
	saveExternal(t, &config.CustomService{Name: "plain", Family: "redis", EnvVars: vars, External: &config.ExternalDB{Host: "b.lan", Port: 6381}}, "pw")
	for _, name := range []string{"acl", "plain"} {
		if err := useService(dir, name); err != nil {
			t.Fatal(err)
		}
	}
	if got := envOf(t, dir); !strings.Contains(got, "REDIS_USERNAME=null\n") {
		t.Errorf("the first server's username stayed:\n%s", got)
	}
}

func TestUseService_RefusesAServiceLerdRuns(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=base64:x\n")
	if err := config.SaveCustomService(&config.CustomService{Name: "ours", Image: "img", Family: "redis"}); err != nil {
		t.Fatal(err)
	}
	err := useService(dir, "ours")
	if err == nil || !strings.Contains(err.Error(), "lerd service external ours --engine") {
		t.Fatalf("got %v", err)
	}
}

// --update rewrites the sites listing a server that is not a database, which
// have no database host to match it by.
func TestSiteOnExternal_GoesByTheProjectsChoiceForAServerThatIsNotADatabase(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=base64:x\n")
	svc := &config.CustomService{Name: "cache", Family: "redis", External: &config.ExternalDB{Host: "cache.lan", Port: 6379}}
	if siteOnExternal(dir, svc) {
		t.Error("the site has not picked it")
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("services:\n  - cache\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !siteOnExternal(dir, svc) {
		t.Error("the site lists it")
	}
}

// A worktree with no .lerd.yaml of its own stays on the parent's external redis
// when lerd env runs inside it, and lerd's redis is not started for it.
func TestRunEnv_AWorktreeFollowsItsParentsExternalRedis(t *testing.T) {
	main, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=sqlite\nREDIS_HOST=cache.lan\nREDIS_PORT=6380\n")
	saveExternal(t, &config.CustomService{Name: "cache", Family: "redis",
		EnvVars:  []string{"REDIS_HOST=lerd-redis", "REDIS_PORT=6379", "REDIS_PASSWORD=null"},
		External: &config.ExternalDB{Host: "cache.lan", Port: 6380}}, "pw")
	checkout := t.TempDir()
	meta := filepath.Join(main, ".git", "worktrees", "feat")
	for path, body := range map[string]string{
		filepath.Join(main, ".lerd.yaml"):  "services:\n  - cache\n",
		filepath.Join(meta, "HEAD"):        "ref: refs/heads/feat\n",
		filepath.Join(meta, "gitdir"):      filepath.Join(checkout, ".git") + "\n",
		filepath.Join(checkout, "artisan"): "",
		filepath.Join(checkout, ".env"):    "APP_KEY=base64:x\nDB_CONNECTION=sqlite\nREDIS_HOST=lerd-redis\nREDIS_PORT=6379\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(checkout)
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	got := envOf(t, checkout)
	for _, line := range []string{"REDIS_HOST=cache.lan\n", "REDIS_PORT=6380\n", "REDIS_PASSWORD=pw\n"} {
		if !strings.Contains(got, line) {
			t.Errorf("worktree env lacks %q:\n%s", line, got)
		}
	}
	if slices.Contains(calls.started, "redis") {
		t.Errorf("started lerd's redis for the worktree: %+v", calls.started)
	}
}

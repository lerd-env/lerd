package stats

import "testing"

func testRowContext() rowContext {
	return rowContext{
		lerd:      map[string]bool{"lerd-ui": true, "lerd-watcher": true, "lerd-nginx": true, "lerd-dns": true},
		sites:     []string{"app", "my-app", "acme"},
		installed: func(n string) bool { return n == "mysql" || n == "mariadb-11" },
		orphaned:  func(n string) bool { return n == "phpmyadmin" },
	}
}

func TestClassifyNamesWhatEachRowIs(t *testing.T) {
	cases := []struct{ name, kind, site string }{
		{"lerd-ui", KindLerd, ""},
		{"lerd-nginx", KindLerd, ""},
		{"lerd-mysql", KindService, ""},
		{"lerd-mariadb-11", KindService, ""},
		{"lerd-phpmyadmin", KindOrphaned, ""},
		{"lerd-php84-fpm", KindSiteRuntime, ""},
		{"lerd-native-php84", KindNativePHP, ""},
		{"lerd-fp-acme", KindSiteRuntime, "acme"},
		{"lerd-custom-my-app", KindSiteRuntime, "my-app"},
		{"lerd-cfpm-app", KindSiteRuntime, "app"},
		{"lerd-queue-acme", KindWorker, "acme"},
		{"lerd-vite-acme-feat-x", KindWorker, "acme"},
		{"lerd-unknown", "", ""},
	}
	for _, c := range cases {
		kind, site := classify(c.name, testRowContext())
		if kind != c.kind || site != c.site {
			t.Errorf("classify(%q) = %q, %q, want %q, %q", c.name, kind, site, c.kind, c.site)
		}
	}
}

// A site whose name ends another site's name must not claim that site's rows:
// the longest registered name wins.
func TestClassifyPicksTheLongestSite(t *testing.T) {
	for name, want := range map[string]string{
		"lerd-queue-my-app":     "my-app",
		"lerd-queue-app":        "app",
		"lerd-queue-my-app-wip": "my-app",
	} {
		if _, site := classify(name, testRowContext()); site != want {
			t.Errorf("classify(%q) site = %q, want %q", name, site, want)
		}
	}
}

func TestReadTagsEachRow(t *testing.T) {
	pinNumCPU(t, 1)
	pinRowContext(t, testRowContext())
	t.Cleanup(SetHostReader(func() ([]ContainerStat, error) {
		return []ContainerStat{{Name: "lerd-phpmyadmin", MemBytes: 2}, {Name: "lerd-queue-my-app", MemBytes: 1}}, nil
	}))

	got := map[string]ContainerStat{}
	for _, c := range Read().Containers {
		got[c.Name] = c
	}
	if c := got["lerd-phpmyadmin"]; c.Kind != KindOrphaned || !c.Orphaned {
		t.Errorf("phpmyadmin = %+v, want an orphaned row", c)
	}
	if c := got["lerd-queue-my-app"]; c.Kind != KindWorker || c.Site != "my-app" {
		t.Errorf("queue = %+v, want my-app's worker", c)
	}
}

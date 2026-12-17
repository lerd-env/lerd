package config

import "testing"

// acmeWithSQLite is a framework that wires both a database service and a
// SQLite file, the way the published Laravel definition does.
func acmeWithSQLite() *Framework {
	return &Framework{
		Name:   "acme",
		Detect: []FrameworkRule{{File: "acme.lock"}},
		Env: FrameworkEnvConf{
			File: ".env",
			Services: map[string]FrameworkServiceDef{
				"mysql": {
					Detect: []FrameworkServiceDetect{{Key: "DB_CONNECTION", ValuePrefix: "mysql"}},
					Vars:   []string{"DB_HOST=lerd-mysql", "DB_DATABASE={{site}}"},
				},
			},
			SQLite: &FrameworkServiceDef{
				Detect: []FrameworkServiceDetect{{Key: "DB_CONNECTION", ValuePrefix: "sqlite"}},
				Vars:   []string{"DB_CONNECTION=sqlite", "DB_DATABASE=database/database.sqlite"},
			},
		},
	}
}

func TestHasDatabase(t *testing.T) {
	setConfigDir(t)
	installStoreFramework(t, acmeWithSQLite())

	cases := []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{"a database service the framework detects", map[string]string{"acme.lock": "", ".env": "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=shop\n"}, true},
		// The framework's default file is used when the env names none.
		{"a SQLite connection without a file named", map[string]string{"acme.lock": "", ".env": "DB_CONNECTION=sqlite\n"}, true},
		{"a db block in .lerd.yaml", map[string]string{".lerd.yaml": "db:\n  service: postgres\n  database: shop\n"}, true},
		{"an env with no database at all", map[string]string{"acme.lock": "", ".env": "APP_NAME=shop\n"}, false},
		{"no framework and no env", map[string]string{"index.html": ""}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range tc.files {
				writeProjectFile(t, dir, name, body)
			}
			if got := HasDatabase(dir); got != tc.want {
				t.Errorf("HasDatabase = %v, want %v", got, tc.want)
			}
		})
	}
}

// db:shell reads the .lerd.yaml db block before the env, so the databases a
// plugin is handed must follow the same order or it opens a different one.
func TestSiteDatabases_FollowsTheDBShellOrder(t *testing.T) {
	setConfigDir(t)
	installStoreFramework(t, acmeWithSQLite())

	moved := t.TempDir()
	writeProjectFile(t, moved, "acme.lock", "")
	writeProjectFile(t, moved, ".env", "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=old_shop\n")
	writeProjectFile(t, moved, ".lerd.yaml", "db:\n  service: postgres\n  database: shop\n")
	if got := SiteDatabases(moved); len(got) != 1 || got[0] != (DBTarget{Service: "postgres", Database: "shop"}) {
		t.Errorf("SiteDatabases = %+v, want the .lerd.yaml block's postgres/shop", got)
	}

	// A block naming only a service makes db:shell open that server with no
	// database, so there is no database to hand a plugin.
	serviceOnly := t.TempDir()
	writeProjectFile(t, serviceOnly, "acme.lock", "")
	writeProjectFile(t, serviceOnly, ".env", "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=old_shop\n")
	writeProjectFile(t, serviceOnly, ".lerd.yaml", "db:\n  service: mysql\n")
	if got := SiteDatabases(serviceOnly); len(got) != 0 {
		t.Errorf("SiteDatabases = %+v, want none for a service-only block", got)
	}
	if HasDatabase(serviceOnly) {
		t.Error("a service-only db block names no database, so the site has none to browse")
	}
}

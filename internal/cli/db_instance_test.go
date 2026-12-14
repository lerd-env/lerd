package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A db command on an app with instances acts on one instance's database: the
// one -i names, else the shell's LERD_INSTANCE, and refuses with neither.
func TestDbCommand_actsOnAnInstancesDatabase(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("LERD_INSTANCE", "")
	storeDir := config.StoreFrameworksDir()
	def := "name: acme\nlabel: Acme\ndetect:\n  - file: acme.lock\nenv:\n  file: .env\n  services:\n    mysql:\n      detect:\n        - key: DB_CONNECTION\n          value_prefix: mysql\n      vars: [DB_HOST=lerd-mysql, \"DB_DATABASE={{site}}\"]\n"
	dir := filepath.Join(t.TempDir(), "acme")
	for path, body := range map[string]string{
		filepath.Join(storeDir, "acme.yaml"): def,
		filepath.Join(dir, "acme.lock"):      "",
		filepath.Join(dir, ".env"):           "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=acme\n",
		filepath.Join(dir, ".lerd.yaml"):     "framework: acme\ninstances:\n  eu: {}\n  us:\n    db: {database: shop_us}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, Framework: "acme"}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	resolve := func(args ...string) (string, error) {
		cmd := newDbShellCmd("shell")
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		err := cmd.PreRunE(cmd, nil)
		return cmd.Flags().Lookup("database").Value.String(), err
	}
	if db, err := resolve("-i", "eu"); err != nil || db != "acme_eu" {
		t.Errorf("-i eu: %q, %v; want acme_eu", db, err)
	}
	if db, err := resolve("-i", "us"); err != nil || db != "shop_us" {
		t.Errorf("-i us: %q, %v; want shop_us", db, err)
	}
	if _, err := resolve(); err == nil || !strings.Contains(err.Error(), "eu, us") {
		t.Errorf("no instance: err = %v, want a refusal listing eu, us", err)
	}
	if db, err := resolve("--database", "other"); err != nil || db != "other" {
		t.Errorf("--database: %q, %v; want other, untouched", db, err)
	}
	t.Setenv("LERD_INSTANCE", "us")
	if db, err := resolve(); err != nil || db != "shop_us" {
		t.Errorf("LERD_INSTANCE=us: %q, %v; want shop_us", db, err)
	}
}

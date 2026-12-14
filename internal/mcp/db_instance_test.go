package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A db action on an app with instances works on the instance it names, as
// the CLI's -i does, and refuses without one unless database names it.
func TestDBDatabaseArg_resolvesTheInstancesDatabase(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("LERD_INSTANCE", "")
	def := "name: acme\nlabel: Acme\ndetect:\n  - file: acme.lock\nenv:\n  file: .env\n  services:\n    mysql:\n      detect:\n        - key: DB_CONNECTION\n          value_prefix: mysql\n      vars: [DB_HOST=lerd-mysql, \"DB_DATABASE={{site}}\"]\n"
	dir := filepath.Join(t.TempDir(), "acme")
	for path, body := range map[string]string{
		filepath.Join(config.StoreFrameworksDir(), "acme.yaml"): def,
		filepath.Join(dir, "acme.lock"):                         "",
		filepath.Join(dir, ".env"):                              "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=acme\n",
		filepath.Join(dir, ".lerd.yaml"):                        "framework: acme\ninstances:\n  eu: {}\n  us:\n    db: {database: shop_us}\n",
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

	for _, c := range []struct {
		args    map[string]any
		want    string
		wantErr string
	}{
		{map[string]any{"instance": "us"}, "shop_us", ""},
		{map[string]any{"instance": "eu"}, "acme_eu", ""},
		{map[string]any{"database": "other"}, "other", ""},
		{map[string]any{}, "", "eu, us"},
		{map[string]any{"instance": "eu", "database": "other"}, "", "takes no database"},
	} {
		got, err := dbDatabaseArg(dir, c.args)
		if got != c.want || (c.wantErr == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("dbDatabaseArg(%v) = %q, %v; want %q, error containing %q", c.args, got, err, c.want, c.wantErr)
		}
	}
	// A snapshot's service override picks the server, and the instance still the database.
	if target, err := mcpSnapshotTarget(map[string]any{"path": dir, "service": "mysql", "instance": "us"}); err != nil || target.Database != "shop_us" {
		t.Errorf("snapshot on mysql as us = %+v, %v; want shop_us", target, err)
	}
}

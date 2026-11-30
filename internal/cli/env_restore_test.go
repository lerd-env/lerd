package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The backup sits next to the file it was taken from. For a plain dotenv
// project that is the long-standing .env.before_lerd at the project root; for a
// framework whose configuration lives elsewhere it follows the file, so a
// CakePHP app_local.php is never stored under a dotenv name at the root.
func TestEnvBackupPath(t *testing.T) {
	cases := []struct{ env, want string }{
		{".env", ".env.before_lerd"},
		{".env.local", ".env.local.before_lerd"},
		{"config/app_local.php", "config/app_local.php.before_lerd"},
		{"wp-config.php", "wp-config.php.before_lerd"},
		{"app/etc/env.php", "app/etc/env.php.before_lerd"},
	}
	for _, c := range cases {
		if got := envBackupPath(c.env); got != c.want {
			t.Errorf("envBackupPath(%q) = %q, want %q", c.env, got, c.want)
		}
	}
}

// Restoring puts the backup back over the file it came from. Writing it to a
// root .env instead left the real configuration untouched and dropped PHP
// source into a file the dotenv reader would then try to parse.
func TestRestoreEnvBackup_WritesTheFrameworkFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0755); err != nil {
		t.Fatal(err)
	}
	original := "<?php\nreturn ['Datasources' => ['default' => ['host' => 'db.example']]];\n"
	writeFile(t, dir, "config/app_local.php.before_lerd", original)
	writeFile(t, dir, "config/app_local.php", "<?php\nreturn ['Datasources' => ['default' => ['host' => 'lerd-mysql']]];\n")

	if err := restoreEnvBackup(dir, "config/app_local.php", "php-array"); err != nil {
		t.Fatalf("restoreEnvBackup: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dir, "config", "app_local.php"))
	if err != nil {
		t.Fatalf("reading restored file: %v", err)
	}
	if string(got) != original {
		t.Errorf("restored file = %q, want %q", got, original)
	}
	if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
		t.Error("restore invented a root .env for a framework that has none")
	}
}

func TestRestoreEnvBackup_MissingBackup(t *testing.T) {
	dir := t.TempDir()
	err := restoreEnvBackup(dir, "config/app_local.php", "php-array")
	if err == nil {
		t.Fatal("expected an error when no backup exists")
	}
	if !strings.Contains(err.Error(), "config/app_local.php.before_lerd") {
		t.Errorf("error should name the backup it looked for, got %q", err)
	}
}

// The plain dotenv case keeps working exactly as before, so a backup an older
// lerd wrote still restores.
func TestRestoreEnvBackup_PlainDotenvUnchanged(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ".env.before_lerd", "DB_HOST=127.0.0.1\n")
	writeFile(t, dir, ".env", "DB_HOST=lerd-mysql\n")

	if err := restoreEnvBackup(dir, ".env", "dotenv"); err != nil {
		t.Fatalf("restoreEnvBackup: %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, ".env"))
	if string(got) != "DB_HOST=127.0.0.1\n" {
		t.Errorf("restored .env = %q", got)
	}
}

// The first backup of an env file stays out of git without an edit to the
// project's .gitignore, which the repository tracks.
func TestRunEnv_KeepsTheBackupOutOfGit(t *testing.T) {
	dir, _ := foreignDBSite(t, dbnginEnv)
	gitOut(t, dir, "init", "-q")
	gitOut(t, dir, "config", "core.excludesFile", os.DevNull)
	writeFile(t, dir, ".gitignore", "/vendor\n")
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".env.before_lerd")); err != nil {
		t.Fatalf("no backup taken: %v", err)
	}
	if gi, _ := os.ReadFile(filepath.Join(dir, ".gitignore")); string(gi) != "/vendor\n" {
		t.Errorf("the project's .gitignore changed:\n%s", gi)
	}
	if status := gitOut(t, dir, "status", "--porcelain"); strings.Contains(status, ".env.before_lerd") {
		t.Errorf("git status still lists the backup:\n%s", status)
	}
}

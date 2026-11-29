package envfile

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Drupal's installer leaves settings.php read-only, which is correct for a
// deployed site and is not a reason for lerd to refuse to configure a local
// one. It failed with "permission denied" after already creating the databases,
// leaving the user to chmod by hand and undo the rest.
func TestApplyPhpVarsUpdates_writesAReadOnlyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.php")
	body := "<?php\n$databases['default']['default'] = ['driver' => 'sqlite'];\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}

	if err := ApplyPhpVarsUpdates(path, map[string]string{"databases.default.default.driver": "mysql"}); err != nil {
		t.Fatalf("ApplyPhpVarsUpdates on a read-only file: %v", err)
	}

	out, _ := os.ReadFile(path)
	if !strings.Contains(string(out), "'mysql'") {
		t.Errorf("the file was not updated:\n%s", out)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o444 {
		t.Errorf("mode = %v, want the 444 the framework hardened it to", info.Mode().Perm())
	}
}

// Every format goes through the same writer, so a hardened dotenv or wp-config
// behaves the same way.
func TestWriters_allHandleAHardenedFile(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name, seed string
		apply      func(string) error
		want       string
	}{
		{".env", "DB_HOST=old\n", func(p string) error {
			return ApplyUpdates(p, map[string]string{"DB_HOST": "lerd-mysql"})
		}, "lerd-mysql"},
		{"wp-config.php", "<?php\ndefine( 'DB_HOST', 'old' );\n", func(p string) error {
			return ApplyPhpConstUpdates(p, map[string]string{"DB_HOST": "lerd-mysql"})
		}, "lerd-mysql"},
		{"env.php", "<?php\nreturn ['db' => ['host' => 'old']];\n", func(p string) error {
			return ApplyPhpArrayUpdates(p, map[string]string{"db.host": "lerd-mysql"})
		}, "lerd-mysql"},
	}
	for _, c := range cases {
		path := filepath.Join(dir, c.name)
		if err := os.WriteFile(path, []byte(c.seed), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := c.apply(path); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		out, _ := os.ReadFile(path)
		if !strings.Contains(string(out), c.want) {
			t.Errorf("%s not updated:\n%s", c.name, out)
		}
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o444 {
			t.Errorf("%s mode = %v, want 444 restored", c.name, info.Mode().Perm())
		}
	}
}

// A writable file keeps the mode it had, untouched.
func TestWriteFile_leavesAWritableFileAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyUpdates(path, map[string]string{"A": "2"}); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 600 preserved", info.Mode().Perm())
	}
}

// The dashboard and the watcher can both write a site's .env in the same
// second. A writer that truncates before it writes lets the other read an
// empty file and write back only its own keys, losing APP_KEY and the rest.
func TestApplyUpdates_aConcurrentWriterNeverSeesAnEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	var body strings.Builder
	body.WriteString("APP_KEY=base64:keepme\n")
	for i := 0; i < 200; i++ {
		body.WriteString("FILLER_" + strings.Repeat("X", 40) + string(rune('A'+i%26)) + "=value\n")
	}
	if err := os.WriteFile(path, []byte(body.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	errs := make(chan error, 2)
	for w := 0; w < 2; w++ {
		go func(w int) {
			var first error
			for i := 0; i < 300; i++ {
				if err := ApplyUpdates(path, map[string]string{"WRITER_" + string(rune('A'+w)): strings.Repeat("v", i%7+1)}); err != nil && first == nil {
					first = err
				}
			}
			errs <- first
		}(w)
	}
	for w := 0; w < 2; w++ {
		if err := <-errs; err != nil {
			t.Fatalf("a concurrent write failed: %v", err)
		}
	}

	out, _ := os.ReadFile(path)
	if !strings.Contains(string(out), "APP_KEY=base64:keepme") {
		t.Fatalf("APP_KEY was lost by concurrent writers:\n%s", out)
	}
	if !strings.Contains(string(out), "WRITER_") {
		t.Fatalf("no write landed:\n%s", out)
	}
}

// A settings file lerd creates is only as readable as the user's umask allows:
// it can hold database passwords.
func TestApplyPhpVarsUpdates_aNewFileKeepsTheUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	path := filepath.Join(t.TempDir(), "settings.php")

	if err := ApplyPhpVarsUpdates(path, map[string]string{"databases.default.default.driver": "mysql"}); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 600 under umask 077", info.Mode().Perm())
	}
}

// A link to a settings file that does not exist yet stays a link, and the file
// appears where it points.
func TestApplyPhpVarsUpdates_keepsALinkToAFileNotThereYet(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "shared.php")
	link := filepath.Join(dir, "settings.php")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	if err := ApplyPhpVarsUpdates(link, map[string]string{"databases.default.default.driver": "mysql"}); err != nil {
		t.Fatal(err)
	}

	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("settings.php is no longer a symlink (%v)", err)
	}
	if out, _ := os.ReadFile(real); !strings.Contains(string(out), "'mysql'") {
		t.Errorf("the linked file was not written:\n%s", out)
	}
}

// A .env kept elsewhere and linked into the project stays a link: the new
// content lands in the file it points at.
func TestApplyUpdates_keepsASymlinkedEnvALink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "shared.env")
	if err := os.WriteFile(real, []byte("APP_KEY=base64:keepme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, ".env")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	if err := ApplyUpdates(link, map[string]string{"APP_URL": "https://demo.test"}); err != nil {
		t.Fatal(err)
	}

	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf(".env is no longer a symlink (%v)", err)
	}
	out, _ := os.ReadFile(real)
	if !strings.Contains(string(out), "APP_URL=https://demo.test") || !strings.Contains(string(out), "APP_KEY=base64:keepme") {
		t.Errorf("the linked file was not updated in full:\n%s", out)
	}
}

// Drupal leaves sites/default read-only as well as settings.php, so there is
// nowhere to put a file to rename; the write falls back to updating in place.
func TestApplyPhpVarsUpdates_writesInAReadOnlyDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.php")
	body := "<?php\n$databases['default']['default'] = ['driver' => 'sqlite'];\n"
	if err := os.WriteFile(path, []byte(body), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	if err := ApplyPhpVarsUpdates(path, map[string]string{"databases.default.default.driver": "mysql"}); err != nil {
		t.Fatalf("ApplyPhpVarsUpdates in a read-only directory: %v", err)
	}
	out, _ := os.ReadFile(path)
	if !strings.Contains(string(out), "'mysql'") {
		t.Errorf("the file was not updated:\n%s", out)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o444 {
		t.Errorf("mode = %v, want 444", info.Mode().Perm())
	}
}

package envfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeEnv(t *testing.T, content string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(f, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return f
}

func readEnv(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// ── ApplyUpdates ─────────────────────────────────────────────────────────────

func TestApplyUpdates_replacesExistingKey(t *testing.T) {
	f := writeEnv(t, "APP_NAME=MyApp\nAPP_URL=http://old.test\nAPP_ENV=local\n")
	if err := ApplyUpdates(f, map[string]string{"APP_URL": "https://new.test"}); err != nil {
		t.Fatal(err)
	}
	got := readEnv(t, f)
	if !strings.Contains(got, "APP_URL=https://new.test") {
		t.Errorf("expected new APP_URL, got:\n%s", got)
	}
	if strings.Contains(got, "http://old.test") {
		t.Error("old value should be gone")
	}
}

// A password with a '#' or a space reaches the app whole, and a value the user
// already quoted (an override) is written as it is.
func TestApplyUpdates_quotesValuesDotenvWouldCut(t *testing.T) {
	f := writeEnv(t, "REDIS_PASSWORD=null\n#DB_PASSWORD=\n")
	if err := ApplyUpdates(f, map[string]string{
		"REDIS_PASSWORD": "p#w",
		"DB_PASSWORD":    `a b"c\`,
		"MAIL_FROM_NAME": `"Acme Mail"`,
		"DB_USERNAME":    "me",
	}); err != nil {
		t.Fatal(err)
	}
	got := readEnv(t, f)
	for _, line := range []string{`REDIS_PASSWORD="p#w"`, `DB_PASSWORD="a b\"c\\"`, `MAIL_FROM_NAME="Acme Mail"`, "DB_USERNAME=me"} {
		if !strings.Contains(got, line+"\n") {
			t.Errorf("env lacks %s:\n%s", line, got)
		}
	}
	if v := ReadValues(f)["REDIS_PASSWORD"]; v != "p#w" {
		t.Errorf("read back %q, want p#w", v)
	}
}

// A value carried from one env file to another, as a worktree takes its parent's
// password, comes out the same: reading undoes the escapes writing added.
func TestApplyUpdates_roundTripsAQuotedValue(t *testing.T) {
	want := `p\a "s#s w`
	parent := writeEnv(t, "DB_PASSWORD=\n")
	if err := ApplyUpdates(parent, map[string]string{"DB_PASSWORD": want}); err != nil {
		t.Fatal(err)
	}
	carried := ReadValues(parent)["DB_PASSWORD"]
	if carried != want || ReadKey(parent, "DB_PASSWORD") != want {
		t.Fatalf("read back %q, want %q", carried, want)
	}
	worktree := writeEnv(t, "DB_PASSWORD=\n")
	if err := ApplyUpdates(worktree, map[string]string{"DB_PASSWORD": carried}); err != nil {
		t.Fatal(err)
	}
	if readEnv(t, worktree) != readEnv(t, parent) {
		t.Errorf("worktree got:\n%s\nparent has:\n%s", readEnv(t, worktree), readEnv(t, parent))
	}
}

func TestApplyUpdates_appendsMissingKey(t *testing.T) {
	f := writeEnv(t, "APP_NAME=MyApp\n")
	if err := ApplyUpdates(f, map[string]string{"APP_URL": "http://myapp.test"}); err != nil {
		t.Fatal(err)
	}
	got := readEnv(t, f)
	if !strings.Contains(got, "APP_URL=http://myapp.test") {
		t.Errorf("expected APP_URL to be appended, got:\n%s", got)
	}
	if !strings.Contains(got, "APP_NAME=MyApp") {
		t.Error("existing keys should be preserved")
	}
}

func TestApplyUpdates_preservesCommentsAndBlanks(t *testing.T) {
	f := writeEnv(t, "# App settings\nAPP_NAME=MyApp\n\n# DB\nDB_HOST=localhost\n")
	if err := ApplyUpdates(f, map[string]string{"DB_HOST": "db.internal"}); err != nil {
		t.Fatal(err)
	}
	got := readEnv(t, f)
	if !strings.Contains(got, "# App settings") {
		t.Error("comments should be preserved")
	}
	if !strings.Contains(got, "APP_NAME=MyApp") {
		t.Error("unrelated keys should be preserved")
	}
	if !strings.Contains(got, "DB_HOST=db.internal") {
		t.Error("updated key missing")
	}
}

func TestApplyUpdates_multipleUpdates(t *testing.T) {
	f := writeEnv(t, "APP_URL=http://old.test\nDB_HOST=localhost\nAPP_ENV=local\n")
	if err := ApplyUpdates(f, map[string]string{
		"APP_URL": "https://new.test",
		"DB_HOST": "db.prod",
	}); err != nil {
		t.Fatal(err)
	}
	got := readEnv(t, f)
	if !strings.Contains(got, "APP_URL=https://new.test") {
		t.Errorf("APP_URL not updated in:\n%s", got)
	}
	if !strings.Contains(got, "DB_HOST=db.prod") {
		t.Errorf("DB_HOST not updated in:\n%s", got)
	}
	if !strings.Contains(got, "APP_ENV=local") {
		t.Error("unrelated key should be preserved")
	}
}

func TestApplyUpdates_missingFile(t *testing.T) {
	err := ApplyUpdates("/nonexistent/.env", map[string]string{"K": "v"})
	if err == nil {
		t.Error("expected error for missing file")
	}
}

func TestApplyUpdates_emptyUpdates(t *testing.T) {
	content := "APP_NAME=MyApp\n"
	f := writeEnv(t, content)
	if err := ApplyUpdates(f, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	got := readEnv(t, f)
	if !strings.Contains(got, "APP_NAME=MyApp") {
		t.Error("file should be unchanged with empty updates")
	}
}

func TestApplyUpdates_skipsCommentedKeys(t *testing.T) {
	// A commented-out APP_URL should not be treated as a value to replace
	f := writeEnv(t, "# APP_URL=http://commented.test\nAPP_URL=http://real.test\n")
	if err := ApplyUpdates(f, map[string]string{"APP_URL": "https://new.test"}); err != nil {
		t.Fatal(err)
	}
	got := readEnv(t, f)
	if strings.Contains(got, "http://real.test") {
		t.Error("real APP_URL should have been replaced")
	}
	if !strings.Contains(got, "APP_URL=https://new.test") {
		t.Error("new APP_URL missing")
	}
	// Comment line should remain untouched
	if !strings.Contains(got, "# APP_URL=http://commented.test") {
		t.Error("comment line should be preserved as-is")
	}
}

func TestApplyUpdates_uncomments(t *testing.T) {
	f := writeEnv(t, "APP_NAME=MyApp\n# DB_HOST=127.0.0.1\n# DB_PORT=3306\nDB_DATABASE=laravel\n")
	if err := ApplyUpdates(f, map[string]string{
		"DB_HOST": "mysql.internal",
		"DB_PORT": "3307",
	}); err != nil {
		t.Fatal(err)
	}
	got := readEnv(t, f)
	if !strings.Contains(got, "DB_HOST=mysql.internal") {
		t.Errorf("commented DB_HOST should be uncommented and updated, got:\n%s", got)
	}
	if !strings.Contains(got, "DB_PORT=3307") {
		t.Errorf("commented DB_PORT should be uncommented and updated, got:\n%s", got)
	}
	// Should be in place, not appended at the end
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) != 4 {
		t.Errorf("expected 4 lines (no appended duplicates), got %d:\n%s", len(lines), got)
	}
	if !strings.Contains(got, "APP_NAME=MyApp") {
		t.Error("existing keys should be preserved")
	}
	if !strings.Contains(got, "DB_DATABASE=laravel") {
		t.Error("existing keys should be preserved")
	}
}

// ── ReadKeys ─────────────────────────────────────────────────────────────────

func TestReadKeys_returnsAllKeys(t *testing.T) {
	f := writeEnv(t, "APP_NAME=MyApp\nDB_HOST=localhost\nAPP_ENV=local\n")
	keys, err := ReadKeys(f)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"APP_NAME", "DB_HOST", "APP_ENV"}
	if len(keys) != len(want) {
		t.Fatalf("got %d keys, want %d", len(keys), len(want))
	}
	for i, k := range keys {
		if k != want[i] {
			t.Errorf("key[%d] = %q, want %q", i, k, want[i])
		}
	}
}

func TestReadKeys_skipsCommentsAndBlanks(t *testing.T) {
	f := writeEnv(t, "# a comment\nAPP_NAME=MyApp\n\n# another\nDB_HOST=localhost\n")
	keys, err := ReadKeys(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 {
		t.Fatalf("got %d keys, want 2: %v", len(keys), keys)
	}
	if keys[0] != "APP_NAME" || keys[1] != "DB_HOST" {
		t.Errorf("unexpected keys: %v", keys)
	}
}

func TestReadKeys_missingFile(t *testing.T) {
	_, err := ReadKeys("/nonexistent/.env")
	if err == nil {
		t.Error("expected error for missing file")
	}
}

// ── SyncPrimaryDomain ────────────────────────────────────────────────────────

func TestSyncPrimaryDomain_updatesAllReverbVars(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".env"), []byte(
		"APP_URL=https://old.test\n"+
			"VITE_REVERB_HOST=old.test\n"+
			"VITE_REVERB_SCHEME=https\n"+
			"VITE_REVERB_PORT=443\n",
	), 0644)

	if err := SyncPrimaryDomain(dir, ".env", "APP_URL", "new.test", false, 80); err != nil {
		t.Fatal(err)
	}
	got := readEnv(t, filepath.Join(dir, ".env"))

	if !strings.Contains(got, "APP_URL=http://new.test") {
		t.Errorf("APP_URL not updated:\n%s", got)
	}
	if !strings.Contains(got, "VITE_REVERB_HOST=new.test") {
		t.Errorf("VITE_REVERB_HOST not updated:\n%s", got)
	}
	if !strings.Contains(got, "VITE_REVERB_SCHEME=http") {
		t.Errorf("VITE_REVERB_SCHEME not updated:\n%s", got)
	}
	if !strings.Contains(got, "VITE_REVERB_PORT=80") {
		t.Errorf("VITE_REVERB_PORT not updated:\n%s", got)
	}
}

func TestSyncPrimaryDomain_skipsAbsentKeys(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".env"), []byte(
		"APP_URL=http://old.test\nAPP_NAME=MyApp\n",
	), 0644)

	if err := SyncPrimaryDomain(dir, ".env", "APP_URL", "new.test", true, 443); err != nil {
		t.Fatal(err)
	}
	got := readEnv(t, filepath.Join(dir, ".env"))

	if !strings.Contains(got, "APP_URL=https://new.test") {
		t.Errorf("APP_URL not updated:\n%s", got)
	}
	// VITE_REVERB_HOST should NOT be added
	if strings.Contains(got, "VITE_REVERB_HOST") {
		t.Errorf("VITE_REVERB_HOST should not be added when absent:\n%s", got)
	}
}

func TestSyncPrimaryDomain_noEnvFile_silent(t *testing.T) {
	err := SyncPrimaryDomain(t.TempDir(), ".env", "APP_URL", "new.test", true, 443)
	if err != nil {
		t.Errorf("expected no error for missing .env, got: %v", err)
	}
}

// TestApplyUpdates_rejectsNewlineInValue pins the fix for the env-overrides
// injection vector: a value containing \n could split a single .env line
// into two, silently introducing an unrelated key. Refuse the write so the
// caller surfaces a clean error instead of mutating .env in place.
func TestApplyUpdates_rejectsNewlineInValue(t *testing.T) {
	f := writeEnv(t, "APP_NAME=MyApp\n")
	err := ApplyUpdates(f, map[string]string{"APP_URL": "http://x.test\nADMIN_TOKEN=stolen"})
	if err == nil {
		t.Fatal("expected error for value containing newline, got nil")
	}
	if !strings.Contains(err.Error(), "newline") && !strings.Contains(err.Error(), "invalid") {
		t.Errorf("error should mention newline / invalid, got %v", err)
	}
	// .env must remain untouched.
	got := readEnv(t, f)
	if got != "APP_NAME=MyApp\n" {
		t.Errorf(".env was mutated despite invalid input; got:\n%s", got)
	}
}

// TestApplyUpdates_rejectsCarriageReturnInValue covers the same injection
// surface using \r alone (some Windows tooling produces CR-only values).
func TestApplyUpdates_rejectsCarriageReturnInValue(t *testing.T) {
	f := writeEnv(t, "APP_NAME=MyApp\n")
	err := ApplyUpdates(f, map[string]string{"FOO": "bar\rBAZ=evil"})
	if err == nil {
		t.Fatal("expected error for value containing CR, got nil")
	}
}

// TestApplyUpdates_rejectsNewlineInKey defends the same surface against
// key-side injection. ApplyUpdates also has to reject a literal '=' in the
// key, otherwise the resulting line still parses as the wrong key.
func TestApplyUpdates_rejectsNewlineInKey(t *testing.T) {
	f := writeEnv(t, "APP_NAME=MyApp\n")
	err := ApplyUpdates(f, map[string]string{"K1\nK2": "v"})
	if err == nil {
		t.Fatal("expected error for key containing newline, got nil")
	}
}

// TestApplyUpdates_rejectsEqualsInKey ensures keys with '=' don't slip
// through and corrupt the .env structure.
func TestApplyUpdates_rejectsEqualsInKey(t *testing.T) {
	f := writeEnv(t, "APP_NAME=MyApp\n")
	err := ApplyUpdates(f, map[string]string{"K=hack": "v"})
	if err == nil {
		t.Fatal("expected error for key containing =, got nil")
	}
}

// TestApplyUpdates_deterministicAppendOrder pins the fix for the map-range
// nondeterminism: two runs with identical inputs against an empty .env
// must produce identical bytes. Pre-fix the loop ranged over a Go map, so
// the first write of N new keys produced different byte orderings each
// run, defeating the "skip if unchanged" mtime guard on subsequent calls.
func TestApplyUpdates_deterministicAppendOrder(t *testing.T) {
	updates := map[string]string{
		"ZZZ": "1",
		"AAA": "2",
		"MMM": "3",
		"BBB": "4",
		"YYY": "5",
		"NNN": "6",
	}
	first := writeEnv(t, "APP_NAME=MyApp\n")
	if err := ApplyUpdates(first, updates); err != nil {
		t.Fatal(err)
	}
	firstOut := readEnv(t, first)

	for i := 0; i < 10; i++ {
		again := writeEnv(t, "APP_NAME=MyApp\n")
		if err := ApplyUpdates(again, updates); err != nil {
			t.Fatal(err)
		}
		againOut := readEnv(t, again)
		if firstOut != againOut {
			t.Fatalf("non-deterministic output on iteration %d:\nfirst:\n%s\nagain:\n%s", i, firstOut, againOut)
		}
	}
}

func TestReferencesContainer(t *testing.T) {
	cases := []struct {
		name    string
		content string
		service string
		want    bool
	}{
		{"bare host match", "DB_HOST=lerd-postgres\n", "postgres", true},
		{"host with port", "DB_HOST=lerd-postgres:5432\n", "postgres", true},
		{"host in url", "DB_URL=pgsql://u@lerd-postgres:5432/app\n", "postgres", true},
		{"bare not matched by versioned ref", "DB_HOST=lerd-postgres-18\n", "postgres", false},
		{"versioned matches itself", "DB_HOST=lerd-postgres-18\n", "postgres-18", true},
		{"versioned with port", "DB_HOST=lerd-postgres-18:5432\n", "postgres-18", true},
		{"bare not matched by suffix alternate", "DB_HOST=lerd-postgres-pgvector\n", "postgres", false},
		{"family alternate not matched by mismatch", "DB_HOST=lerd-mysql-5-7\n", "mysql", false},
		{"family alternate matches itself", "DB_HOST=lerd-mysql-5-7\n", "mysql-5-7", true},
		{"no reference", "DB_HOST=127.0.0.1\n", "postgres", false},
		{"match at EOF no newline", "DB_HOST=lerd-redis", "redis", true},
		{"commented reference ignored", "#DB_HOST=lerd-mysql\nDB_HOST=lerd-mariadb-10-11\n", "mysql", false},
		{"indented comment ignored", "  # DB_HOST=lerd-mysql\n", "mysql", false},
		{"active wins over commented", "#DB_HOST=lerd-mysql\nDB_HOST=lerd-mysql\n", "mysql", true},
		{"inline comment ignored", "DB_HOST=lerd-mariadb # was lerd-mysql\n", "mysql", false},
		{"live token before inline comment matches", "DB_HOST=lerd-mysql # note\n", "mysql", true},
		{"hash without leading space is not a comment", "DB_HOST=lerd-mysql#x\n", "mysql", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReferencesContainer(tc.content, tc.service); got != tc.want {
				t.Errorf("ReferencesContainer(%q, %q) = %v, want %v", tc.content, tc.service, got, tc.want)
			}
		})
	}
}

// ── ReadValues ───────────────────────────────────────────────────────────────

func TestReadValues_parsesUnquotesSkipsComments(t *testing.T) {
	f := writeEnv(t, "# comment\nDB_HOST=lerd-postgres\nDB_PORT=\"5432\"\nEMPTY=\nbroken line\n")
	got := ReadValues(f)
	if got["DB_HOST"] != "lerd-postgres" {
		t.Errorf("DB_HOST = %q, want lerd-postgres", got["DB_HOST"])
	}
	if got["DB_PORT"] != "5432" {
		t.Errorf("DB_PORT = %q, want 5432 (quotes stripped)", got["DB_PORT"])
	}
	if v, ok := got["EMPTY"]; !ok || v != "" {
		t.Errorf("EMPTY should be present and empty, got %q present=%v", v, ok)
	}
	if _, ok := got["# comment"]; ok {
		t.Error("comment line must not become a key")
	}
}

func TestReadValues_missingFileReturnsEmptyMap(t *testing.T) {
	got := ReadValues(filepath.Join(t.TempDir(), "nope.env"))
	if got == nil || len(got) != 0 {
		t.Errorf("missing file should yield empty non-nil map, got %v", got)
	}
}

func TestReadValues_firstOccurrenceWinsLikeReadKey(t *testing.T) {
	f := writeEnv(t, "DB_HOST=first\nDB_HOST=second\n")
	if got := ReadValues(f)["DB_HOST"]; got != "first" {
		t.Errorf("ReadValues DB_HOST = %q, want first (parity with ReadKey)", got)
	}
	if got := ReadKey(f, "DB_HOST"); got != "first" {
		t.Errorf("ReadKey DB_HOST = %q, want first", got)
	}
}

// A site whose PHP runs on the host reaches a service on loopback and its
// published port, or through the service's own domain, never through the
// lerd-<service> container name.
func TestReferencesHostWiring(t *testing.T) {
	env := "REDIS_HOST=127.0.0.1\nREDIS_PORT=6379\nMEILISEARCH_HOST=http://127.0.0.1:7701\n" +
		"AWS_ENDPOINT=https://rustfs.test\n# MAIL_PORT=1026\n"
	cases := []struct {
		name  string
		ports []string
		host  string
		want  bool
	}{
		{"published port as the whole value", []string{"6379"}, "", true},
		{"published port in a url", []string{"7701"}, "", true},
		{"service domain", nil, "rustfs.test", true},
		{"port only in a comment", []string{"1026"}, "", false},
		{"port that is a substring of another", []string{"637"}, "", false},
		{"nothing points at it", []string{"3307"}, "meilisearch.test", false},
	}
	for _, c := range cases {
		if got := ReferencesHostWiring(env, c.ports, c.host); got != c.want {
			t.Errorf("%s: ReferencesHostWiring() = %v, want %v", c.name, got, c.want)
		}
	}
}

// A port is an address, not a number that happens to appear: a key or a
// password carrying the digits is not a wiring, or a site would report a
// service as reached because its APP_KEY spelled the port.
func TestReferencesHostWiring_ignoresPortDigitsInsideAValue(t *testing.T) {
	env := "APP_KEY=base64:Zk6379QpLm\nDB_PASSWORD=s3cret6379\nMAIL_FROM=team6379@example.test\n"
	if ReferencesHostWiring(env, []string{"6379"}, "") {
		t.Error("ReferencesHostWiring() = true, want false: no value points at the port")
	}
}

// A key the personal .env.lerd_override pins keeps its value when the site is
// secured or renamed, as it does through lerd env.
func TestSyncPrimaryDomain_LeavesKeysTheOverrideFileSets(t *testing.T) {
	dir := t.TempDir()
	env := "APP_URL=http://localhost:8000\nVITE_REVERB_HOST=acme.test\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, OverrideFile), []byte("APP_URL=http://localhost:8000\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SyncPrimaryDomain(dir, ".env", "APP_URL", "shop.test", true, 443); err != nil {
		t.Fatal(err)
	}

	got, _ := os.ReadFile(filepath.Join(dir, ".env"))
	if !strings.Contains(string(got), "APP_URL=http://localhost:8000\n") {
		t.Errorf("the override file's APP_URL was written over:\n%s", got)
	}
	if !strings.Contains(string(got), "VITE_REVERB_HOST=shop.test\n") {
		t.Errorf("a key the override file leaves alone should still follow the domain:\n%s", got)
	}
}

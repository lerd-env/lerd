package sitedoctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	"github.com/geodro/lerd/internal/node"
)

func writeEnv(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// laravelLikeFW is a minimal framework whose env key generation drives the
// app_key check, used by the env-facing tests.
func laravelLikeFW() *config.Framework {
	return &config.Framework{
		Name:  "laravel",
		Label: "Laravel",
		Env: config.FrameworkEnvConf{
			File:        ".env",
			ExampleFile: ".env.example",
			KeyGeneration: &config.EnvKeyGeneration{
				EnvKey:  "APP_KEY",
				Command: "key:generate",
			},
		},
	}
}

func TestCheckEnvPresent(t *testing.T) {
	dir := t.TempDir()

	c, _ := checkEnvPresent(dir, ".env", ".env.example", false)
	if c.Status != StatusFail {
		t.Errorf("missing .env: got %q, want fail", c.Status)
	}

	writeEnv(t, dir, ".env", "APP_KEY=x\n")
	if c, _ := checkEnvPresent(dir, ".env", ".env.example", false); c.Status != StatusOK {
		t.Errorf("present .env: got %q, want ok", c.Status)
	}
}

func TestCheckAppKey(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	fw := laravelLikeFW()

	// Missing key → fail with the framework's generation command as the fix.
	writeEnv(t, dir, ".env", "APP_NAME=Acme\nAPP_KEY=\n")
	c, ok := checkAppKey(envPath, fw)
	if !ok || c.Status != StatusFail || c.Fix != "key:generate" {
		t.Errorf("empty APP_KEY: got ok=%v status=%q fix=%q, want true/fail/key:generate", ok, c.Status, c.Fix)
	}

	// Set key → ok, no fix.
	writeEnv(t, dir, ".env", "APP_KEY=base64:abcdef==\n")
	if c, ok := checkAppKey(envPath, fw); !ok || c.Status != StatusOK || c.Fix != "" {
		t.Errorf("set APP_KEY: got ok=%v status=%q fix=%q, want true/ok/none", ok, c.Status, c.Fix)
	}

	// Framework with no key generation → check skipped.
	if _, ok := checkAppKey(envPath, &config.Framework{Name: "wordpress"}); ok {
		t.Error("expected app_key skipped when the framework declares no key generation")
	}
}

func TestCheckEnvDrift(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	examplePath := filepath.Join(dir, ".env.example")

	// No .env.example → not applicable.
	writeEnv(t, dir, ".env", "APP_KEY=x\n")
	if _, ok := checkEnvDrift(dir, envPath, examplePath, false); ok {
		t.Error("expected drift check skipped when no .env.example")
	}

	// Example declares two keys the .env lacks → warn listing both.
	writeEnv(t, dir, ".env.example", "APP_KEY=\nNEW_ONE=\nNEW_TWO=\n")
	writeEnv(t, dir, ".env", "APP_KEY=x\n")
	c, ok := checkEnvDrift(dir, envPath, examplePath, false)
	if !ok || c.Status != StatusWarn {
		t.Fatalf("missing keys: got ok=%v status=%q, want true/warn", ok, c.Status)
	}
	if !strings.Contains(c.Detail, "NEW_ONE") || !strings.Contains(c.Detail, "NEW_TWO") {
		t.Errorf("detail should name the missing keys, got %q", c.Detail)
	}

	// All example keys present → ok.
	writeEnv(t, dir, ".env", "APP_KEY=x\nNEW_ONE=1\nNEW_TWO=2\n")
	if c, ok := checkEnvDrift(dir, envPath, examplePath, false); !ok || c.Status != StatusOK {
		t.Errorf("aligned env: got ok=%v status=%q, want true/ok", ok, c.Status)
	}

	// A provider supplies the values, so .env is meant to lack them → skipped.
	writeEnv(t, dir, ".env", "APP_KEY=x\n")
	if _, ok := checkEnvDrift(dir, envPath, examplePath, true); ok {
		t.Error("expected drift check skipped when an env_provider supplies the values")
	}
}

// Run reads the provider from .lerd.yaml, so a site on one reports no drift.
func TestRun_envProviderSkipsEnvDrift(t *testing.T) {
	dir := t.TempDir()
	writeEnv(t, dir, ".env", "APP_ENV=dev\n")
	writeEnv(t, dir, ".env.example", "APP_ENV=\nSECRET=\n")
	writeEnv(t, dir, ".lerd.yaml", "env_provider: op inject -i .env.tpl\n")
	fw := &config.Framework{Name: "generic", Env: config.FrameworkEnvConf{File: ".env", ExampleFile: ".env.example"}}
	for _, c := range Run(context.Background(), dir, fw).Checks {
		if c.Name == "env_drift" {
			t.Errorf("env_drift ran for a site whose env_provider supplies the values: %+v", c)
		}
	}
}

// TestCheckEnvDrift_classifiesRequiredVsOptional: only no-default keys (plus
// VITE_* the frontend needs) drive the warning; keys read with a default or
// never referenced are optional and must not turn the row red.
func TestCheckEnvDrift_classifiesRequiredVsOptional(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	examplePath := filepath.Join(dir, ".env.example")

	writeEnv(t, dir, ".env.example", "APP_KEY=\nDB_HOST=\nLOG_LEVEL=\nVITE_THING=\nVITE_STALE=\nUNUSED_KEY=\n")
	writeEnv(t, dir, ".env", "")

	mustMkdir(t, filepath.Join(dir, "config"))
	writeEnv(t, dir, filepath.Join("config", "app.php"),
		"<?php return [\n"+
			"  'key' => env('APP_KEY'),\n"+
			"  'host' => env('DB_HOST', '127.0.0.1'),\n"+
			"  'log' => env('LOG_LEVEL', 'debug'),\n"+
			"];\n")

	mustMkdir(t, filepath.Join(dir, "resources", "js"))
	writeEnv(t, dir, filepath.Join("resources", "js", "app.js"),
		"const api = import.meta.env.VITE_THING;\nconsole.log(api);\n")

	c, ok := checkEnvDrift(dir, envPath, examplePath, false)
	if !ok || c.Status != StatusWarn {
		t.Fatalf("got ok=%v status=%q, want true/warn", ok, c.Status)
	}
	if !strings.Contains(c.Detail, "APP_KEY") || !strings.Contains(c.Detail, "VITE_THING") {
		t.Errorf("detail should name required keys APP_KEY and VITE_THING, got %q", c.Detail)
	}
	for _, opt := range []string{"DB_HOST", "LOG_LEVEL", "UNUSED_KEY", "VITE_STALE"} {
		if strings.Contains(c.Detail, opt) {
			t.Errorf("optional key %q should not appear in the required list: %q", opt, c.Detail)
		}
	}
}

func TestProposeEnvMerge(t *testing.T) {
	dir := t.TempDir()
	writeEnv(t, dir, ".env.example", "APP_KEY=\nDB_HOST=localhost\nLOG_LEVEL=debug\n")
	writeEnv(t, dir, ".env", "APP_KEY=set\n")

	mustMkdir(t, filepath.Join(dir, "config"))
	writeEnv(t, dir, filepath.Join("config", "app.php"),
		"<?php return [\n"+
			"  'host' => env('DB_HOST'),\n"+ // required (no default)
			"  'log' => env('LOG_LEVEL', 'debug'),\n"+ // optional (has default)
			"];\n")

	prop, ok := ProposeEnvMerge(dir, nil)
	if !ok {
		t.Fatal("expected ok=true for a dotenv project with an example")
	}
	if prop.EnvFile != ".env" {
		t.Errorf("EnvFile = %q, want .env", prop.EnvFile)
	}
	if want := []string{"DB_HOST"}; !equalStrings(prop.Required, want) {
		t.Errorf("Required = %v, want %v", prop.Required, want)
	}
	if want := []string{"LOG_LEVEL"}; !equalStrings(prop.Optional, want) {
		t.Errorf("Optional = %v, want %v", prop.Optional, want)
	}
}

func TestProposeEnvMerge_noExampleSkips(t *testing.T) {
	dir := t.TempDir()
	writeEnv(t, dir, ".env", "APP_KEY=set\n")
	if _, ok := ProposeEnvMerge(dir, nil); ok {
		t.Error("expected ok=false when there's no .env.example")
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestCheckEnvDrift_ignoresCompiledPublicBundle(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	examplePath := filepath.Join(dir, ".env.example")

	writeEnv(t, dir, ".env.example", "VITE_STALE=\n")
	writeEnv(t, dir, ".env", "")

	mustMkdir(t, filepath.Join(dir, "public", "build", "assets"))
	writeEnv(t, dir, filepath.Join("public", "build", "assets", "app-abc123.js"),
		"const x=import.meta.env.VITE_STALE;console.log(x);\n")

	if refs := scanViteEnvRefs(dir); refs["VITE_STALE"] {
		t.Errorf("VITE_STALE in public/ should be ignored, got referenced")
	}

	c, ok := checkEnvDrift(dir, envPath, examplePath, false)
	if !ok {
		t.Fatalf("expected a drift check result")
	}
	if strings.Contains(c.Detail, "VITE_STALE") && c.Status == StatusWarn {
		t.Errorf("a public/-only VITE_ key must not be flagged required: %q", c.Detail)
	}
}

// TestCheckEnvCombo covers the APP_DEBUG-in-production footgun, expressed as a
// declarative env_combo check.
func TestCheckEnvCombo(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	spec := config.DoctorCheck{
		Name:   "app_debug",
		Type:   "env_combo",
		When:   map[string]string{"APP_ENV": "production"},
		WarnIf: map[string]string{"APP_DEBUG": "true"},
		Detail: "debug leaks",
	}

	// production + debug on → warn (and "1" is treated truthily).
	writeEnv(t, dir, ".env", "APP_ENV=production\nAPP_DEBUG=1\n")
	if c := checkEnvCombo(envfile.Reader(envPath, "dotenv"), spec); c.Status != StatusWarn {
		t.Errorf("prod+debug: got %q, want warn", c.Status)
	}
	// local + debug on → ok (When mismatch).
	writeEnv(t, dir, ".env", "APP_ENV=local\nAPP_DEBUG=true\n")
	if c := checkEnvCombo(envfile.Reader(envPath, "dotenv"), spec); c.Status != StatusOK {
		t.Errorf("local+debug: got %q, want ok", c.Status)
	}
	// production + debug off → ok (WarnIf mismatch).
	writeEnv(t, dir, ".env", "APP_ENV=production\nAPP_DEBUG=false\n")
	if c := checkEnvCombo(envfile.Reader(envPath, "dotenv"), spec); c.Status != StatusOK {
		t.Errorf("prod+nodebug: got %q, want ok", c.Status)
	}
}

// TestCheckEnvKeySet pins that an empty key warns by default and that a check
// can override the status to fail, the same as the other declared types.
func TestCheckEnvKeySet(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	spec := config.DoctorCheck{
		Name: "mailer_dsn", Type: "env_key_set",
		EnvKey: "MAILER_DSN", Detail: "mail is unconfigured", Fix: "mail:setup",
	}

	// Key set → ok.
	writeEnv(t, dir, ".env", "MAILER_DSN=smtp://localhost\n")
	if c := checkEnvKeySet(envfile.Reader(envPath, "dotenv"), spec); c.Status != StatusOK {
		t.Errorf("key set: got %q, want ok", c.Status)
	}

	// Empty (whitespace-only) key → warn, carrying the detail and fix.
	writeEnv(t, dir, ".env", "MAILER_DSN=   \n")
	c := checkEnvKeySet(envfile.Reader(envPath, "dotenv"), spec)
	if c.Status != StatusWarn || c.Detail != "mail is unconfigured" || c.Fix != "mail:setup" {
		t.Errorf("empty key: got status=%q detail=%q fix=%q, want warn/mail is unconfigured/mail:setup", c.Status, c.Detail, c.Fix)
	}

	// severity: fail escalates the same finding.
	strict := spec
	strict.Severity = "fail"
	if c := checkEnvKeySet(envfile.Reader(envPath, "dotenv"), strict); c.Status != StatusFail {
		t.Errorf("severity fail: got %q, want fail", c.Status)
	}
}

// TestCheckSymlink covers the public/storage link, expressed declaratively.
func TestCheckSymlink(t *testing.T) {
	spec := config.DoctorCheck{
		Name: "storage_link", Type: "symlink",
		Link: "public/storage", Target: "storage/app/public", RequiresDir: "public",
		Fix: "storage:link",
	}

	// No target dir → not applicable.
	bare := t.TempDir()
	if _, ok := checkSymlink(bare, spec); ok {
		t.Error("expected skip when the target dir is absent")
	}

	// Target + required dir exist, link missing → warn + fix.
	missing := t.TempDir()
	mustMkdir(t, filepath.Join(missing, "storage", "app", "public"))
	mustMkdir(t, filepath.Join(missing, "public"))
	c, ok := checkSymlink(missing, spec)
	if !ok || c.Status != StatusWarn || c.Fix != "storage:link" {
		t.Errorf("missing link: got ok=%v status=%q fix=%q, want true/warn/storage:link", ok, c.Status, c.Fix)
	}

	// Symlink present → ok.
	linked := t.TempDir()
	mustMkdir(t, filepath.Join(linked, "public"))
	mustMkdir(t, filepath.Join(linked, "storage", "app", "public"))
	if err := os.Symlink("../storage/app/public", filepath.Join(linked, "public", "storage")); err != nil {
		t.Fatal(err)
	}
	if c, ok := checkSymlink(linked, spec); !ok || c.Status != StatusOK {
		t.Errorf("present link: got ok=%v status=%q, want true/ok", ok, c.Status)
	}
}

// TestCheckCommand exercises the generic command check (and runCapture) with
// harmless shell commands rather than a real console.
// TestRun_SkipsCommandChecksWhenDatabaseBroken pins that a broken database
// suppresses the framework command checks (migrate:status etc.) so the report
// doesn't repeat the same remedy on a second "couldn't run" row.
func TestRun_SkipsCommandChecksWhenDatabaseBroken(t *testing.T) {
	dir := t.TempDir()
	writeEnv(t, dir, ".env", "DB_CONNECTION=sqlite\n") // default db file missing
	fw := &config.Framework{
		Name:     "laravel",
		Env:      config.FrameworkEnvConf{File: ".env"},
		Commands: []config.FrameworkCommand{{Name: "migrate"}},
		Doctor: &config.FrameworkDoctor{
			MigrateCommand: "migrate",
			Checks: []config.DoctorCheck{
				{Name: "migrations", Type: "command", Command: "echo Pending", FailIfOutputContains: "Pending", Fix: "migrate", Label: "Migrations"},
			},
		},
	}
	resp := Run(context.Background(), dir, fw)
	names := map[string]string{}
	for _, c := range resp.Checks {
		names[c.Name] = c.Status
	}
	if names["sqlite_database"] != StatusFail {
		t.Fatalf("expected sqlite_database to fail, got %q", names["sqlite_database"])
	}
	if _, ok := names["migrations"]; ok {
		t.Error("migration command check must be skipped when the database is broken")
	}
}

func TestCheckCommand(t *testing.T) {
	dir := t.TempDir()

	// Output contains the trigger → fail.
	fail := config.DoctorCheck{Name: "migrations", Type: "command", Command: "echo Pending", FailIfOutputContains: "Pending", Fix: "migrate", Detail: "pending"}
	if c := checkCommand(context.Background(), dir, fail); c.Status != StatusFail || c.Fix != "migrate" {
		t.Errorf("pending: got status=%q fix=%q, want fail/migrate", c.Status, c.Fix)
	}

	// Clean output → ok.
	ok := config.DoctorCheck{Name: "migrations", Type: "command", Command: "echo done", FailIfOutputContains: "Pending"}
	if c := checkCommand(context.Background(), dir, ok); c.Status != StatusOK {
		t.Errorf("clean: got %q, want ok", c.Status)
	}

	// Non-zero exit with UnknownOnError → unknown with no fix, since a "couldn't
	// run" failure is ambiguous and the offered remedy may not address it.
	unknown := config.DoctorCheck{Name: "migrations", Type: "command", Command: "exit 1", FailIfOutputContains: "Pending", UnknownOnError: true, Fix: "migrate"}
	if c := checkCommand(context.Background(), dir, unknown); c.Status != StatusUnknown || c.Fix != "" {
		t.Errorf("errored: got status=%q fix=%q, want unknown with no fix", c.Status, c.Fix)
	}

	// Non-zero exit naming FailIfErrorContains → a real finding with its fix: a
	// never-migrated database is the condition the check exists to catch, not an
	// unreachable dependency, even though migrate:status exits non-zero for it.
	never := config.DoctorCheck{
		Name: "migrations", Type: "command",
		Command:              "echo 'Migration table not found.' >&2; exit 1",
		FailIfOutputContains: "Pending",
		FailIfErrorContains:  "Migration table not found",
		UnknownOnError:       true,
		Fix:                  "migrate", Detail: "pending",
	}
	if c := checkCommand(context.Background(), dir, never); c.Status != StatusFail || c.Fix != "migrate" || c.Detail != "pending" {
		t.Errorf("never migrated: got status=%q fix=%q detail=%q, want fail/migrate/pending", c.Status, c.Fix, c.Detail)
	}

	// A different error still degrades to unknown, so genuine connectivity
	// failures keep their meaning.
	down := config.DoctorCheck{
		Name: "migrations", Type: "command",
		Command:             "echo 'SQLSTATE[HY000] connection refused' >&2; exit 1",
		FailIfErrorContains: "Migration table not found",
		UnknownOnError:      true,
		Fix:                 "migrate",
	}
	if c := checkCommand(context.Background(), dir, down); c.Status != StatusUnknown || c.Fix != "" {
		t.Errorf("unreachable: got status=%q fix=%q, want unknown with no fix", c.Status, c.Fix)
	}
}

func TestCheckNodeDeps(t *testing.T) {
	// node_modules missing → warn.
	dir := t.TempDir()
	if c := checkNodeDeps(dir); c.Status != StatusWarn {
		t.Errorf("no node_modules: got %q, want warn", c.Status)
	}

	// Installed but no lockfile → warn.
	noLock := t.TempDir()
	mustMkdir(t, filepath.Join(noLock, "node_modules"))
	if c := checkNodeDeps(noLock); c.Status != StatusWarn {
		t.Errorf("no lockfile: got %q, want warn", c.Status)
	}

	// Installed + lockfile → ok.
	good := t.TempDir()
	mustMkdir(t, filepath.Join(good, "node_modules"))
	writeEnv(t, good, "package-lock.json", "{}\n")
	if c := checkNodeDeps(good); c.Status != StatusOK {
		t.Errorf("installed+lock: got %q, want ok", c.Status)
	}
}

func TestCheckComposerDeps_noVendor(t *testing.T) {
	dir := t.TempDir()
	c := checkComposerDeps(context.Background(), dir)
	if c.Status != StatusWarn {
		t.Errorf("no vendor: got %q, want warn", c.Status)
	}
	if c.Fix != FixComposerInstall {
		t.Errorf("no vendor fix: got %q, want %q", c.Fix, FixComposerInstall)
	}
}

func TestNodeDeps_fixKey(t *testing.T) {
	dir := t.TempDir()
	if c := checkNodeDeps(dir); c.Fix != FixNpmInstall {
		t.Errorf("no node_modules fix: got %q, want %q", c.Fix, FixNpmInstall)
	}
}

func TestDoctorFixCommands_allowlist(t *testing.T) {
	for _, key := range []string{FixComposerInstall, FixComposerUpdate, FixNpmInstall, FixNpmAuditFix} {
		if DoctorFixCommands[key] == "" {
			t.Errorf("fix key %q has no command in the allowlist", key)
		}
	}
}

func TestComposerLockStale(t *testing.T) {
	if !composerLockStale("./composer.json is valid but your composer.lock file is not up to date") {
		t.Error("expected stale=true when validate flags the lock")
	}
	if composerLockStale("./composer.json is valid") {
		t.Error("expected stale=false on a clean validate")
	}
}

func TestParseComposerAudit(t *testing.T) {
	// Object form, two packages with one advisory each.
	if n := parseComposerAudit(`{"advisories":{"pkg/a":[{}],"pkg/b":[{}]}}`); n != 2 {
		t.Errorf("two advisories: got %d, want 2", n)
	}
	// Object form, one package with two advisories → counts advisories, not packages.
	if n := parseComposerAudit(`{"advisories":{"pkg/a":[{},{}]}}`); n != 2 {
		t.Errorf("two advisories one package: got %d, want 2", n)
	}
	// Empty object → clean.
	if n := parseComposerAudit(`Some warning line
{"advisories":{}}`); n != 0 {
		t.Errorf("clean audit (object): got %d, want 0", n)
	}
	// Empty array form (composer emits [] when there are no advisories) → clean.
	if n := parseComposerAudit(`{"advisories":[],"abandoned":[]}`); n != 0 {
		t.Errorf("clean audit (array): got %d, want 0", n)
	}
	if n := parseComposerAudit("not json"); n != -1 {
		t.Errorf("garbage: got %d, want -1", n)
	}
	// Finding #10: a warning printed AFTER the JSON payload must not degrade a real
	// count to "unknown" (json.Unmarshal rejects trailing data; the decoder ignores it).
	if n := parseComposerAudit("{\"advisories\":{\"pkg/a\":[{}]}}\nDeprecation: something\n"); n != 1 {
		t.Errorf("trailing warning after JSON: got %d, want 1", n)
	}
}

func TestParseNpmAudit(t *testing.T) {
	if n := parseNpmAudit(`{"metadata":{"vulnerabilities":{"total":5}}}`); n != 5 {
		t.Errorf("five vulns: got %d, want 5", n)
	}
	if n := parseNpmAudit(`{"metadata":{"vulnerabilities":{"total":0}}}`); n != 0 {
		t.Errorf("clean: got %d, want 0", n)
	}
	if n := parseNpmAudit("oops"); n != -1 {
		t.Errorf("garbage: got %d, want -1", n)
	}
	// Finding #2: npm audit on a pnpm/yarn/bun project errors with no metadata
	// block. That must read as "unknown" (-1), never a false clean (0).
	if n := parseNpmAudit(`{"error":{"code":"ENOLOCK","summary":"This command requires an existing lockfile."}}`); n != -1 {
		t.Errorf("ENOLOCK error JSON: got %d, want -1 (unknown), a 0 would be a false all-clear", n)
	}
	// Finding #10: a warning line after the JSON payload must still parse.
	if n := parseNpmAudit("{\"metadata\":{\"vulnerabilities\":{\"total\":2}}}\nnpm warn deprecated foo\n"); n != 2 {
		t.Errorf("trailing warning after JSON: got %d, want 2", n)
	}
}

// bun audit maps each vulnerable package to its advisories, and bun prints its
// .env line on stderr, which runCapture folds in ahead of the payload.
func TestParseBunAudit(t *testing.T) {
	two := "[4.80ms] \".env\"\n" + `{"lodash":[{"id":1,"severity":"high"},{"id":2,"severity":"moderate"}],"minimist":[{"id":3,"severity":"critical"}]}`
	if n := parseBunAudit(two); n != 2 {
		t.Errorf("two vulnerable packages: got %d, want 2", n)
	}
	if n := parseBunAudit("{}"); n != 0 {
		t.Errorf("clean: got %d, want 0", n)
	}
	if n := parseBunAudit("error: No lockfile was found"); n != -1 {
		t.Errorf("no lockfile: got %d, want -1, a 0 would be a false all-clear", n)
	}
}

// pnpm lists advisories, several per package; it is the packages that count.
// Without its metadata block the audit never ran, as with no lockfile.
func TestParsePnpmAudit(t *testing.T) {
	two := `{"actions":[],"advisories":{"1":{"module_name":"minimist"},"2":{"module_name":"lodash"},"3":{"module_name":"lodash"}},"muted":[],"metadata":{"vulnerabilities":{"moderate":2,"critical":1}}}`
	if n := parsePnpmAudit(two, 1); n != 2 {
		t.Errorf("two vulnerable packages: got %d, want 2", n)
	}
	if n := parsePnpmAudit(`{"actions":[],"advisories":{},"muted":[],"metadata":{"vulnerabilities":{"info":0}}}`, 0); n != 0 {
		t.Errorf("clean: got %d, want 0", n)
	}
	if n := parsePnpmAudit(`{"error":{"code":"ERR_PNPM_AUDIT_NO_LOCKFILE"}}`, 1); n != -1 {
		t.Errorf("no lockfile: got %d, want -1", n)
	}
}

// Yarn 1 prints a line per advisory and closes with a summary; no summary means
// the audit did not finish.
func TestParseYarnClassicAudit(t *testing.T) {
	two := `{"type":"auditAdvisory","data":{"advisory":{"module_name":"minimist"}}}
{"type":"auditAdvisory","data":{"advisory":{"module_name":"lodash"}}}
{"type":"auditAdvisory","data":{"advisory":{"module_name":"lodash"}}}
{"type":"auditSummary","data":{"vulnerabilities":{"critical":1}}}`
	if n := parseYarnClassicAudit(two, 28); n != 2 {
		t.Errorf("two vulnerable packages: got %d, want 2", n)
	}
	if n := parseYarnClassicAudit(`{"type":"auditSummary","data":{"vulnerabilities":{"info":0}}}`, 0); n != 0 {
		t.Errorf("clean: got %d, want 0", n)
	}
	if n := parseYarnClassicAudit(`{"type":"error","data":"Couldn't reach the registry"}`, 1); n != -1 {
		t.Errorf("no summary: got %d, want -1", n)
	}
}

// Yarn 2 and later print a line per advisory and nothing at all when clean, so
// only a successful exit makes an empty answer a clean one.
func TestParseYarnBerryAudit(t *testing.T) {
	two := `{"value":"lodash","children":{"ID":1,"Severity":"high"}}
{"value":"lodash","children":{"ID":2,"Severity":"moderate"}}
{"value":"minimist","children":{"ID":3,"Severity":"critical"}}`
	if n := parseYarnBerryAudit(two, 1); n != 2 {
		t.Errorf("two vulnerable packages: got %d, want 2", n)
	}
	if n := parseYarnBerryAudit("", 0); n != 0 {
		t.Errorf("clean: got %d, want 0", n)
	}
	if n := parseYarnBerryAudit("➤ YN0035: The remote server failed to provide the requested resource", 1); n != -1 {
		t.Errorf("failed run: got %d, want -1", n)
	}
}

// Each project is audited by the manager its lockfile belongs to, the same one
// lerd installs it with.
func TestNodeAuditorFor(t *testing.T) {
	cases := []struct {
		files      map[string]string
		tool, args string
	}{
		{map[string]string{"pnpm-lock.yaml": "lockfileVersion: '9.0'"}, "pnpm", "audit --json"},
		{map[string]string{"yarn.lock": "# yarn lockfile v1\n"}, "yarn", "audit --json"},
		{map[string]string{"yarn.lock": "__metadata:\n  version: 8\n"}, "yarn", "npm audit --all --recursive --json"},
		{map[string]string{"package-lock.json": "{}"}, "", ""},
		{map[string]string{"package.json": `{"packageManager":"pnpm@10.0.0"}`}, "pnpm", "audit --json"},
	}
	for _, c := range cases {
		dir := t.TempDir()
		if _, ok := c.files["package.json"]; !ok {
			c.files["package.json"] = "{}"
		}
		for name, body := range c.files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		a := nodeAuditorFor(dir)
		if a.tool != c.tool || a.args != c.args {
			t.Errorf("%v: got %q %q, want %q %q", c.files, a.tool, a.args, c.tool, c.args)
		}
	}
}

// fakeNode stands in for the active Node manager; only what the corepack route
// reads is filled in.
type fakeNode struct{ node.Manager }

func (fakeNode) Available() bool                  { return true }
func (fakeNode) ExecPrefix(version string) string { return "fnm exec --using=" + version + " --" }

// With no pnpm or yarn binary around, the audit runs through corepack under the
// project's Node, the way lerd installs and runs those projects.
func TestManagerAuditCommand_fallsBackToCorepack(t *testing.T) {
	origLook, origNode := lookJSBin, activeNode
	t.Cleanup(func() { lookJSBin, activeNode = origLook, origNode })
	lookJSBin = func(string) (string, bool) { return "", false }
	activeNode = func() node.Manager { return fakeNode{} }

	site := t.TempDir()
	if err := os.WriteFile(filepath.Join(site, ".nvmrc"), []byte("22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok := managerAuditCommand(nodeAuditor{tool: "pnpm", args: "audit --json"}, site)
	want := "COREPACK_ENABLE_DOWNLOAD_PROMPT=0 fnm exec --using=22 -- corepack pnpm audit --json"
	if !ok || got != want {
		t.Fatalf("got %q, %v\nwant %q", got, ok, want)
	}
	if _, ok := managerAuditCommand(nodeAuditor{tool: "bun", args: "audit --json"}, site); ok {
		t.Error("bun has no corepack route, want none")
	}
}

// A pnpm project whose manager is installed gets a real answer from it.
func TestCheckNodeAudit_pnpmProjectIsAuditedByPnpm(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	script := "#!/bin/sh\n[ \"$1 $2\" = \"audit --json\" ] || exit 9\n" +
		`echo '{"advisories":{"1":{"module_name":"lodash"}},"metadata":{"vulnerabilities":{"high":1}}}'` + "\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "pnpm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	site := t.TempDir()
	for _, f := range []string{"package.json", "pnpm-lock.yaml"} {
		if err := os.WriteFile(filepath.Join(site, f), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := checkNodeAudit(context.Background(), site)
	if c.Status != StatusWarn || !strings.Contains(c.Detail, "1 node package with") || !strings.Contains(c.Detail, "pnpm update") {
		t.Fatalf("got %+v, want a warning for one package that names pnpm update", c)
	}
}

// A bun project has no package-lock.json for npm audit to read, so its audit
// goes to bun, found in ~/.bun/bin the way the installer puts it there.
func TestCheckNodeAudit_bunProjectIsAuditedByBun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".bun", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n[ \"$1 $2\" = \"audit --json\" ] || exit 9\necho '{\"lodash\":[{\"id\":1}]}'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "bun"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	site := t.TempDir()
	for _, f := range []string{"package.json", "bun.lock"} {
		if err := os.WriteFile(filepath.Join(site, f), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := checkNodeAudit(context.Background(), site)
	if c.Status != StatusWarn || !strings.Contains(c.Detail, "bun update") {
		t.Fatalf("got %+v, want a warning that names bun update", c)
	}
	if c.Fix != "" {
		t.Errorf("fix = %q, npm audit fix would not touch a bun lockfile", c.Fix)
	}
}

func TestHumanize(t *testing.T) {
	cases := map[string]string{"node_audit": "Node Audit", "php_version": "Php Version", "migrations": "Migrations"}
	for in, want := range cases {
		if got := humanize(in); got != want {
			t.Errorf("humanize(%q)=%q, want %q", in, got, want)
		}
	}
}

func TestApplyLabels(t *testing.T) {
	resp := Response{Checks: []Check{
		{Name: "node_audit"},
		{Name: "composer_deps"},
		{Name: "migrations", Label: "Migrations"},
		{Name: "custom_thing"},
	}}
	applyLabels(&resp)
	want := []string{"Node Audit", "Composer Dependencies", "Migrations", "Custom Thing"}
	for i, w := range want {
		if resp.Checks[i].Label != w {
			t.Errorf("check %d label=%q, want %q", i, resp.Checks[i].Label, w)
		}
	}
}

func TestValueMatches(t *testing.T) {
	cases := []struct {
		actual, expected string
		want             bool
	}{
		{"true", "true", true},
		{"1", "true", true},
		{"on", "true", true},
		{"false", "true", false},
		{"", "false", true},
		{"production", "production", true},
		{"Production", "production", true},
		{"local", "production", false},
	}
	for _, c := range cases {
		if got := valueMatches(c.actual, c.expected); got != c.want {
			t.Errorf("valueMatches(%q,%q)=%v, want %v", c.actual, c.expected, got, c.want)
		}
	}
}

func TestCheckPHPVersion(t *testing.T) {
	fw := &config.Framework{Label: "Laravel", PHP: config.FrameworkPHP{Min: "8.3", Max: "8.5"}}

	below := t.TempDir()
	writeEnv(t, below, ".php-version", "8.0\n")
	if c, ok := checkPHPVersion(below, fw); !ok || c.Status != StatusWarn {
		t.Errorf("below min: got ok=%v status=%q, want true/warn", ok, c.Status)
	}

	inRange := t.TempDir()
	writeEnv(t, inRange, ".php-version", "8.4\n")
	if c, ok := checkPHPVersion(inRange, fw); !ok || c.Status != StatusOK {
		t.Errorf("in range: got ok=%v status=%q, want true/ok", ok, c.Status)
	}

	above := t.TempDir()
	writeEnv(t, above, ".php-version", "8.9\n")
	if c, ok := checkPHPVersion(above, fw); !ok || c.Status != StatusWarn {
		t.Errorf("above max: got ok=%v status=%q, want true/warn", ok, c.Status)
	}

	// No declared range → skipped.
	if _, ok := checkPHPVersion(inRange, &config.Framework{}); ok {
		t.Error("expected php_version skipped when the framework declares no range")
	}
}

// TestRun_frameworkAgnostic: a non-Laravel framework with no key generation
// still gets the universal env baseline (env_present + env_drift), proving the
// engine no longer hard-codes Laravel.
func TestRun_frameworkAgnostic(t *testing.T) {
	dir := t.TempDir()
	writeEnv(t, dir, ".env", "APP_ENV=dev\n")
	writeEnv(t, dir, ".env.example", "APP_ENV=\nSECRET=\n")

	fw := &config.Framework{
		Name:  "generic",
		Label: "Generic",
		Env:   config.FrameworkEnvConf{File: ".env", ExampleFile: ".env.example"},
	}
	resp := Run(context.Background(), dir, fw)

	names := map[string]string{}
	for _, c := range resp.Checks {
		names[c.Name] = c.Status
	}
	if _, ok := names["env_present"]; !ok {
		t.Error("expected env_present to run for a non-Laravel framework")
	}
	if names["env_drift"] == "" {
		t.Error("expected env_drift to run for a non-Laravel framework")
	}
	if _, ok := names["app_key"]; ok {
		t.Error("app_key must be skipped for a framework with no key generation")
	}
}

// TestRun_phpConstFramework: a WordPress-style framework that stores config in
// wp-config.php (php-const) must not be flagged for a missing .env, and the
// dotenv-only checks must be skipped.
func TestRun_phpConstFramework(t *testing.T) {
	dir := t.TempDir()
	writeEnv(t, dir, "wp-config.php", "<?php define('DB_NAME', 'wp');\n")

	fw := &config.Framework{
		Name:  "wordpress",
		Label: "WordPress",
		Env: config.FrameworkEnvConf{
			FallbackFile:   "wp-config.php",
			FallbackFormat: "php-const",
			Services:       map[string]config.FrameworkServiceDef{"mysql": {}},
		},
	}
	resp := Run(context.Background(), dir, fw)

	names := map[string]string{}
	for _, c := range resp.Checks {
		names[c.Name] = c.Status
	}
	if names["env_present"] != StatusOK {
		t.Errorf("wp-config.php present should pass env_present, got %q", names["env_present"])
	}
	if _, ok := names["env_drift"]; ok {
		t.Error("env_drift must be skipped for a php-const framework")
	}
}

func TestCheckSQLiteDatabase(t *testing.T) {
	migrateFW := &config.Framework{
		Commands: []config.FrameworkCommand{{Name: "migrate"}},
		Doctor:   &config.FrameworkDoctor{MigrateCommand: "migrate"},
	}

	t.Run("missing file fails with migrate fix", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env", "DB_CONNECTION=sqlite\n")
		c, ok := checkSQLiteDatabase(dir, filepath.Join(dir, ".env"), "dotenv", migrateFW)
		if !ok || c.Status != StatusFail || c.Fix != "migrate" {
			t.Fatalf("missing default sqlite db should fail with a migrate fix, got ok=%v %+v", ok, c)
		}
	})

	t.Run("empty file fails with migrate fix", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env", "DB_CONNECTION=sqlite\n")
		mustMkdir(t, filepath.Join(dir, "database"))
		writeEnv(t, filepath.Join(dir, "database"), "database.sqlite", "")
		c, ok := checkSQLiteDatabase(dir, filepath.Join(dir, ".env"), "dotenv", migrateFW)
		if !ok || c.Status != StatusFail || c.Fix != "migrate" {
			t.Fatalf("empty sqlite db should fail with a migrate fix, got ok=%v %+v", ok, c)
		}
	})

	t.Run("no migrate command means no fix offered", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env", "DB_CONNECTION=sqlite\n")
		c, ok := checkSQLiteDatabase(dir, filepath.Join(dir, ".env"), "dotenv", &config.Framework{})
		if !ok || c.Status != StatusFail || c.Fix != "" {
			t.Fatalf("a framework without a migrate command must not offer a fix, got ok=%v %+v", ok, c)
		}
	})

	t.Run("populated file passes", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env", "DB_CONNECTION=sqlite\n")
		mustMkdir(t, filepath.Join(dir, "database"))
		writeEnv(t, filepath.Join(dir, "database"), "database.sqlite", "SQLite format 3\x00")
		c, ok := checkSQLiteDatabase(dir, filepath.Join(dir, ".env"), "dotenv", migrateFW)
		if !ok || c.Status != StatusOK {
			t.Fatalf("populated sqlite db should pass, got ok=%v %+v", ok, c)
		}
	})

	t.Run("non-sqlite connection is skipped", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env", "DB_CONNECTION=mysql\n")
		if _, ok := checkSQLiteDatabase(dir, filepath.Join(dir, ".env"), "dotenv", migrateFW); ok {
			t.Error("a non-sqlite connection must not produce a database check")
		}
	})

	t.Run("in-memory database is skipped", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env", "DB_CONNECTION=sqlite\nDB_DATABASE=:memory:\n")
		if _, ok := checkSQLiteDatabase(dir, filepath.Join(dir, ".env"), "dotenv", migrateFW); ok {
			t.Error("an in-memory sqlite database has no file to check")
		}
	})

	t.Run("absolute db path honoured", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "custom.sqlite")
		writeEnv(t, dir, ".env", "DB_CONNECTION=sqlite\nDB_DATABASE="+dbPath+"\n")
		c, ok := checkSQLiteDatabase(dir, filepath.Join(dir, ".env"), "dotenv", migrateFW)
		if !ok || c.Status != StatusFail {
			t.Fatalf("missing absolute sqlite db should fail, got ok=%v %+v", ok, c)
		}
	})
}

// dependencyCheckTasks skips the composer audit when vendor/ is absent (the deps
// check already flags that, and the audit could only burn a container-exec
// timeout to reach "unknown").
func TestDependencyCheckTasks_SkipsComposerAuditWithoutVendor(t *testing.T) {
	t.Run("composer.json without vendor: deps only, no audit", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, "composer.json", "{}")
		if got := len(dependencyCheckTasks(context.Background(), dir, nil, Options{})); got != 1 {
			t.Errorf("want 1 task (deps only), got %d", got)
		}
	})

	t.Run("composer.json with vendor: deps and audit", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, "composer.json", "{}")
		mustMkdir(t, filepath.Join(dir, "vendor"))
		if got := len(dependencyCheckTasks(context.Background(), dir, nil, Options{})); got != 2 {
			t.Errorf("want 2 tasks (deps + audit), got %d", got)
		}
	})
}

// TestApplies covers the doctor's applicability gate: a host-proxy site with no
// framework and no PHP/Node manifest has nothing to check and hides the button,
// while anything with a framework definition or a composer.json/package.json to
// inspect stays eligible.
func TestApplies(t *testing.T) {
	t.Run("no framework, no manifests: not applicable", func(t *testing.T) {
		if Applies(t.TempDir(), nil) {
			t.Error("a frameworkless site with nothing to check should not offer the doctor")
		}
	})

	t.Run("composer.json alone: applicable", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, "composer.json", "{}")
		if !Applies(dir, nil) {
			t.Error("composer.json gives the composer checks something to inspect")
		}
	})

	t.Run("composer disabled by framework: not from composer", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, "composer.json", "{}")
		if Applies(dir, &config.Framework{Name: "static", Composer: "false"}) {
			t.Error("a framework that opts out of composer must not be pulled in by composer.json")
		}
	})

	t.Run("package.json alone: applicable", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, "package.json", "{}")
		if !Applies(dir, nil) {
			t.Error("package.json gives the node checks something to inspect")
		}
	})

	t.Run("framework with env config: applicable", func(t *testing.T) {
		if !Applies(t.TempDir(), laravelLikeFW()) {
			t.Error("a framework that manages an env file always has env checks to run")
		}
	})

	t.Run("framework with required services only: applicable", func(t *testing.T) {
		if !Applies(t.TempDir(), &config.Framework{Name: "x", Requires: []string{"mysql"}}) {
			t.Error("a required-service declaration is a check")
		}
	})

	t.Run("framework with a php range only: applicable", func(t *testing.T) {
		fw := &config.Framework{Name: "x"}
		fw.PHP.Min = "8.2"
		if !Applies(t.TempDir(), fw) {
			t.Error("a declared PHP range drives the php_version check")
		}
	})

	t.Run("framework with declared doctor checks only: applicable", func(t *testing.T) {
		fw := &config.Framework{Name: "x", Doctor: &config.FrameworkDoctor{
			Checks: []config.DoctorCheck{{Name: "c", Type: "env_key_set", EnvKey: "K"}},
		}}
		if !Applies(t.TempDir(), fw) {
			t.Error("a framework's own declared checks make the doctor apply")
		}
	})

	t.Run("frameworkless with a committed .env.example: applicable", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env.example", "APP_KEY=\n")
		if !Applies(dir, nil) {
			t.Error("a committed dotenv example drives the env_drift check without a framework")
		}
	})

	t.Run("bare framework, no manifests: not applicable", func(t *testing.T) {
		if Applies(t.TempDir(), &config.Framework{Name: "x"}) {
			t.Error("a framework with no env, services, checks or range and no manifest has nothing to run")
		}
	})
}

// A missing MySQL or Postgres schema takes the site down exactly as a missing
// SQLite file does, but the doctor had no check for it: the framework's own
// migration check degrades to "couldn't run" and is not counted, so a 500ing
// site reported 0 failing.
func TestCheckServerDatabase(t *testing.T) {
	// The resolution reads the framework store and the service presets, so the
	// config directories are sandboxed away from the developer's own install.
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	env := "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=shop\n"

	t.Run("missing schema fails with a create fix", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env", env)
		restore := stubDatabaseLister(func(string) ([]string, error) { return []string{"other", "lerd"}, nil })
		defer restore()
		c, ok := checkServerDatabase(dir)
		if !ok || c.Status != StatusFail {
			t.Fatalf("a missing schema should fail, got ok=%v %+v", ok, c)
		}
	})

	t.Run("existing schema passes", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env", env)
		restore := stubDatabaseLister(func(string) ([]string, error) { return []string{"shop"}, nil })
		defer restore()
		c, ok := checkServerDatabase(dir)
		if !ok || c.Status != StatusOK {
			t.Fatalf("an existing schema should pass, got ok=%v %+v", ok, c)
		}
	})

	t.Run("an unreachable engine is not reported as a missing schema", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env", env)
		restore := stubDatabaseLister(func(string) ([]string, error) { return nil, errors.New("engine down") })
		defer restore()
		orig := serviceInstalledFn
		serviceInstalledFn = func(string) bool { return true }
		defer func() { serviceInstalledFn = orig }()
		if _, ok := checkServerDatabase(dir); ok {
			t.Fatal("an engine that could not be queried should produce no check")
		}
	})

	t.Run("sqlite is left to the sqlite check", func(t *testing.T) {
		dir := t.TempDir()
		writeEnv(t, dir, ".env", "DB_CONNECTION=sqlite\n")
		if _, ok := checkServerDatabase(dir); ok {
			t.Fatal("sqlite should be skipped")
		}
	})
}

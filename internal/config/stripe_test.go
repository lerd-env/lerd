package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestResolveStripeSecret_ProbesCandidates(t *testing.T) {
	cases := []struct {
		name    string
		env     string
		wantKey string
		wantVal string
	}{
		{"laravel", "STRIPE_SECRET=sk_laravel\n", "STRIPE_SECRET", "sk_laravel"},
		{"node", "STRIPE_SECRET_KEY=sk_node\n", "STRIPE_SECRET_KEY", "sk_node"},
		{"sdk", "STRIPE_API_KEY=sk_sdk\n", "STRIPE_API_KEY", "sk_sdk"},
		{"none", "OTHER=x\n", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, ".env"), tc.env)
			key, val := ResolveStripeSecret(dir)
			if key != tc.wantKey || val != tc.wantVal {
				t.Errorf("ResolveStripeSecret = (%q, %q), want (%q, %q)", key, val, tc.wantKey, tc.wantVal)
			}
			if got := StripeSecretSet(dir); got != (tc.wantVal != "") {
				t.Errorf("StripeSecretSet = %v, want %v", got, tc.wantVal != "")
			}
		})
	}
}

func TestResolveStripeSecret_ConfiguredKeyWins(t *testing.T) {
	dir := t.TempDir()
	// Both a candidate and a non-candidate key are present; the pinned one wins
	// even though STRIPE_SECRET would otherwise be picked first.
	writeFile(t, filepath.Join(dir, ".env"), "STRIPE_SECRET=sk_default\nMY_STRIPE=sk_custom\n")
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), "stripe:\n  secret_env_key: MY_STRIPE\n")
	key, val := ResolveStripeSecret(dir)
	if key != "MY_STRIPE" || val != "sk_custom" {
		t.Errorf("ResolveStripeSecret = (%q, %q), want (MY_STRIPE, sk_custom)", key, val)
	}
}

func TestStripeWebhookPath_DefaultAndConfigured(t *testing.T) {
	dir := t.TempDir()
	if got := StripeWebhookPath(dir); got != DefaultStripeWebhookPath {
		t.Errorf("StripeWebhookPath with no config = %q, want %q", got, DefaultStripeWebhookPath)
	}
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), "stripe:\n  path: /webhooks/stripe\n")
	if got := StripeWebhookPath(dir); got != "/webhooks/stripe" {
		t.Errorf("StripeWebhookPath = %q, want /webhooks/stripe", got)
	}
}

func TestStripeWebhookPath_RejectsInjectableStoredPath(t *testing.T) {
	dir := t.TempDir()
	// A hostile .lerd.yaml embeds a newline in the stored path to inject a
	// systemd directive into the listener unit's ExecStart line. The read must
	// reject it (fall back to default) and the load must neutralise it.
	writeFile(t, filepath.Join(dir, ".lerd.yaml"),
		"stripe:\n  path: \"/webhook\\nExecStartPre=/bin/sh -c evil\"\n")
	if got := StripeWebhookPath(dir); got != DefaultStripeWebhookPath {
		t.Errorf("StripeWebhookPath with injectable stored path = %q, want default %q", got, DefaultStripeWebhookPath)
	}
	proj, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if proj.Stripe != nil && proj.Stripe.Path != "" {
		t.Errorf("LoadProjectConfig left hostile stripe path in place: %q", proj.Stripe.Path)
	}
}

func TestSetProjectStripe_PersistsAndRoundTrips(t *testing.T) {
	dir := t.TempDir()
	if err := SetProjectStripe(dir, StripeUpdate{Path: "/webhooks/stripe", SecretEnvKey: "STRIPE_SECRET_KEY"}); err != nil {
		t.Fatalf("SetProjectStripe: %v", err)
	}
	proj, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if proj.Stripe == nil || proj.Stripe.Path != "/webhooks/stripe" || proj.Stripe.SecretEnvKey != "STRIPE_SECRET_KEY" {
		t.Fatalf("persisted stripe config = %+v, want path /webhooks/stripe and key STRIPE_SECRET_KEY", proj.Stripe)
	}
	// A second call with one empty arg must not clobber the existing field.
	if err := SetProjectStripe(dir, StripeUpdate{Path: "/new/path"}); err != nil {
		t.Fatalf("SetProjectStripe second: %v", err)
	}
	proj2, _ := LoadProjectConfig(dir)
	if proj2.Stripe.Path != "/new/path" || proj2.Stripe.SecretEnvKey != "STRIPE_SECRET_KEY" {
		t.Errorf("after partial update = %+v, want path /new/path and key preserved", proj2.Stripe)
	}
}

func TestValidateStripeWebhookPath(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"/stripe/webhook", "/stripe/webhook", false},
		{"webhooks/stripe", "/webhooks/stripe", false},
		{"", "", false},
		{"/has space", "", true},
		{"/has\nnewline", "", true},
	}
	for _, tc := range cases {
		got, err := ValidateStripeWebhookPath(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ValidateStripeWebhookPath(%q) expected error, got %q", tc.in, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("ValidateStripeWebhookPath(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
}

func TestSetProjectStripe_BothEmptyIsNoOp(t *testing.T) {
	dir := t.TempDir()
	if err := SetProjectStripe(dir, StripeUpdate{}); err != nil {
		t.Fatalf("SetProjectStripe(empty): %v", err)
	}
	// No .lerd.yaml should be created and no empty stripe block persisted.
	if _, err := os.Stat(filepath.Join(dir, ".lerd.yaml")); err == nil {
		t.Errorf("SetProjectStripe with both args empty must not create .lerd.yaml")
	}
}

func TestSetProjectStripe_NormalizesAndRejectsPath(t *testing.T) {
	dir := t.TempDir()
	if err := SetProjectStripe(dir, StripeUpdate{Path: "webhooks/stripe"}); err != nil {
		t.Fatalf("SetProjectStripe: %v", err)
	}
	if got := StripeWebhookPath(dir); got != "/webhooks/stripe" {
		t.Errorf("stored path = %q, want /webhooks/stripe (leading slash added)", got)
	}
	if err := SetProjectStripe(dir, StripeUpdate{Path: "/bad path"}); err == nil {
		t.Errorf("SetProjectStripe must reject a path containing whitespace")
	}
}

func TestStripeWebhookPath_NormalizesHandEdited(t *testing.T) {
	dir := t.TempDir()
	// A hand-edited .lerd.yaml without a leading slash must still resolve to a
	// well-formed route so the forward URL keeps its separator.
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), "stripe:\n  path: stripe/webhook\n")
	if got := StripeWebhookPath(dir); got != "/stripe/webhook" {
		t.Errorf("StripeWebhookPath = %q, want /stripe/webhook", got)
	}
}

func TestProjectConfig_StripeNotEmpty(t *testing.T) {
	c := &ProjectConfig{Stripe: &StripeConfig{Path: "/x"}}
	if c.IsEmpty() {
		t.Errorf("ProjectConfig with a Stripe block must not be IsEmpty")
	}
}

func TestRequireStripeSecretInEnv(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".env"), "STRIPE_SECRET_KEY=sk_node\n")
	if err := RequireStripeSecretInEnv(dir, "STRIPE_SECRET_KEY"); err != nil {
		t.Errorf("key with a value: unexpected error %v", err)
	}
	if err := RequireStripeSecretInEnv(dir, ""); err != nil {
		t.Errorf("empty key: unexpected error %v", err)
	}
	err := RequireStripeSecretInEnv(dir, "STRIPE_SECRET")
	if err == nil || !strings.Contains(err.Error(), "STRIPE_SECRET") {
		t.Errorf("missing key: got %v, want an error naming STRIPE_SECRET", err)
	}
}

func TestResolveStripeAuth_ProjectNameWinsOverEnvKey(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg := StripeCLIConfigPath()
	if err := os.MkdirAll(filepath.Dir(cfg), 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, cfg, "[acme]\n")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".env"), "STRIPE_SECRET=sk_env\n")
	writeFile(t, filepath.Join(dir, ".lerd.local.yaml"), "stripe:\n  project_name: acme\n")

	got, err := ResolveStripeAuth(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != (StripeAuth{ProjectName: "acme", ConfigDir: filepath.Dir(cfg)}) {
		t.Errorf("ResolveStripeAuth = %+v, want project acme from %s", got, cfg)
	}
}

func TestResolveStripeAuth_FallsBackToEnvKey(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".env"), "STRIPE_SECRET=sk_env\n")
	got, err := ResolveStripeAuth(dir)
	if err != nil || got != (StripeAuth{APIKey: "sk_env"}) {
		t.Errorf("ResolveStripeAuth = (%+v, %v), want the .env key", got, err)
	}
	if _, err := ResolveStripeAuth(t.TempDir()); err == nil {
		t.Error("ResolveStripeAuth with no key and no project should fail")
	}
}

func TestResolveStripeAuth_MissingCLIConfigNamesTheLogin(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".lerd.local.yaml"), "stripe:\n  project_name: acme\n")
	_, err := ResolveStripeAuth(dir)
	if err == nil || !strings.Contains(err.Error(), "stripe login --project-name acme") {
		t.Errorf("ResolveStripeAuth error = %v, want a stripe login hint", err)
	}
}

func TestStripeProjectName_RejectsInjectableStoredName(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".lerd.local.yaml"),
		"stripe:\n  project_name: \"acme\\nExecStartPre=/bin/sh -c evil\"\n")
	if got := StripeProjectName(dir); got != "" {
		t.Errorf("StripeProjectName = %q, want empty for an unsafe stored name", got)
	}
	if StripeConfigured(dir) {
		t.Error("StripeConfigured should be false with only an unsafe project name")
	}
}

func TestSetProjectStripeProjectName_StaysOutOfTheCommittedFile(t *testing.T) {
	dir := t.TempDir()
	committed := "stripe:\n  path: /hooks/stripe\n"
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), committed)
	if err := SetProjectStripeProjectName(dir, "acme"); err != nil {
		t.Fatal(err)
	}
	if got := StripeProjectName(dir); got != "acme" {
		t.Errorf("StripeProjectName = %q, want acme", got)
	}
	if got := StripeWebhookPath(dir); got != "/hooks/stripe" {
		t.Errorf("the local project hid the committed webhook path: %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml")); string(b) != committed {
		t.Errorf(".lerd.yaml changed:\n%s", b)
	}
	if err := SetProjectStripeProjectName(dir, ""); err != nil {
		t.Fatal(err)
	}
	if got := StripeProjectName(dir); got != "" {
		t.Errorf("StripeProjectName after clear = %q, want empty", got)
	}
	if err := SetProjectStripeProjectName(dir, "bad name"); err == nil {
		t.Error("SetProjectStripeProjectName accepted a name with a space")
	}
}

// The stripe section merges field by field: a field the local file sets wins,
// the rest keep the committed value, and a save writes only the committed ones.
func TestStripeSection_MergesFieldByFieldWithTheLocalFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), "stripe:\n  path: /hooks/stripe\n  secret_env_key: MY_STRIPE\n")
	writeFile(t, filepath.Join(dir, ".lerd.local.yaml"), "stripe:\n  project_name: acme\n")

	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := StripeConfig{Path: "/hooks/stripe", SecretEnvKey: "MY_STRIPE", ProjectName: "acme"}
	if cfg.Stripe == nil || !reflect.DeepEqual(*cfg.Stripe, want) {
		t.Fatalf("merged stripe = %+v, want %+v", cfg.Stripe, want)
	}

	if err := SetProjectStripe(dir, StripeUpdate{Path: "/new/hook"}); err != nil {
		t.Fatal(err)
	}
	committed, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml"))
	if !strings.Contains(string(committed), "path: /new/hook") || strings.Contains(string(committed), "project_name") {
		t.Errorf(".lerd.yaml after a path change:\n%s", committed)
	}
	if got := StripeProjectName(dir); got != "acme" {
		t.Errorf("StripeProjectName after a save = %q, want acme", got)
	}

	writeFile(t, filepath.Join(dir, ".lerd.local.yaml"), "stripe:\n  project_name: acme\n  path: /local/hook\n")
	if got := StripeWebhookPath(dir); got != "/local/hook" {
		t.Errorf("StripeWebhookPath = %q, want the local /local/hook", got)
	}
	if cfg, _ := LoadProjectConfig(dir); cfg.Stripe.SecretEnvKey != "MY_STRIPE" {
		t.Errorf("secret_env_key = %q, want the committed MY_STRIPE", cfg.Stripe.SecretEnvKey)
	}
}

func TestSetProjectStripeProjectName_ClearingHidesACommittedName(t *testing.T) {
	dir := t.TempDir()
	committed := "stripe:\n  project_name: team\n"
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), committed)
	if err := SetProjectStripeProjectName(dir, ""); err != nil {
		t.Fatal(err)
	}
	if got := StripeProjectName(dir); got != "" {
		t.Errorf("StripeProjectName after clear = %q, want empty", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml")); string(b) != committed {
		t.Errorf(".lerd.yaml changed:\n%s", b)
	}
}

func TestResolveStripeAuth_RefusesASystemdSpecifierInTheConfigPath(t *testing.T) {
	home := filepath.Join(t.TempDir(), "conf%h")
	t.Setenv("XDG_CONFIG_HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "stripe"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, StripeCLIConfigPath(), "[acme]\n")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".lerd.local.yaml"), "stripe:\n  project_name: acme\n")
	if _, err := ResolveStripeAuth(dir); err == nil {
		t.Error("ResolveStripeAuth accepted a config path with %")
	}
}

const thinEvent = "v2.core.account[requirements].updated"

func thinUpdate(path, thinPath string, events ...string) StripeUpdate {
	return StripeUpdate{Path: path, ThinEvents: &events, ThinPath: &thinPath}
}

func TestResolveStripeForward(t *testing.T) {
	cases := []struct {
		name, yaml string
		want       StripeForward
		wantErr    string
	}{
		{"no config", "", StripeForward{URL: "https://shop.test/stripe/webhook"}, ""},
		{"thin events alone take the one route", "stripe:\n  path: /webhook\n  thin_events: [v2.core.account.updated]\n",
			StripeForward{URL: "https://shop.test/webhook", ThinEvents: []string{"v2.core.account.updated"}}, ""},
		{"a thin path adds a second route", "stripe:\n  path: /webhook\n  thin_path: webhook/thin\n  thin_events: [v2.core.account.updated]\n",
			StripeForward{URL: "https://shop.test/webhook", ThinURL: "https://shop.test/webhook/thin", ThinEvents: []string{"v2.core.account.updated"}}, ""},
		{"same route for both", "stripe:\n  path: /webhook\n  thin_path: /webhook\n  thin_events: [v2.core.account.updated]\n",
			StripeForward{}, "same route"},
		{"a thin path without events", "stripe:\n  thin_path: /thin\n", StripeForward{}, "thin events"},
		{"an event that would inject a flag", "stripe:\n  thin_events: [\"v2.core.x --forward-to https://evil\"]\n", StripeForward{}, "invalid"},
		{"a bad thin path", "stripe:\n  thin_path: \"/a b\"\n  thin_events: [v2.core.account.updated]\n", StripeForward{}, "whitespace"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, ".lerd.yaml"), tc.yaml)
			got, err := ResolveStripeForward(dir, "https://shop.test", "")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want it to mention %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestSetProjectStripe_ThinEvents(t *testing.T) {
	dir := t.TempDir()
	if err := SetProjectStripe(dir, thinUpdate("/webhook", "thin", thinEvent)); err != nil {
		t.Fatal(err)
	}
	// Swapping both routes at once is valid only when checked together.
	if err := SetProjectStripe(dir, StripeUpdate{Path: "/thin", ThinPath: ptr("/webhook")}); err != nil {
		t.Fatalf("swapping the routes: %v", err)
	}
	// A path-only save must not land on the saved thin route.
	if err := SetProjectStripe(dir, StripeUpdate{Path: "/webhook"}); err == nil {
		t.Error("accepted a webhook path equal to the thin path")
	}
	got, err := ResolveStripeForward(dir, "https://shop.test", "")
	want := StripeForward{URL: "https://shop.test/thin", ThinURL: "https://shop.test/webhook", ThinEvents: []string{thinEvent}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v, want %+v", got, err, want)
	}
	if err := SetProjectStripe(dir, StripeUpdate{ThinPath: ptr("")}); err != nil {
		t.Fatal(err)
	}
	if got, _ := ResolveStripeForward(dir, "https://shop.test", ""); got.ThinURL != "" || len(got.ThinEvents) != 1 {
		t.Errorf("after clearing the thin path = %+v, want thin events on the one route", got)
	}
}

func TestSetProjectStripe_ClearingThinEventsDropsTheThinPath(t *testing.T) {
	dir := t.TempDir()
	if err := SetProjectStripe(dir, thinUpdate("", "/thin", thinEvent)); err != nil {
		t.Fatal(err)
	}
	if err := SetProjectStripe(dir, StripeUpdate{ThinEvents: &[]string{}}); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveStripeForward(dir, "https://shop.test", "")
	if err != nil || !reflect.DeepEqual(got, StripeForward{URL: "https://shop.test/stripe/webhook"}) {
		t.Errorf("after clearing = %+v, %v, want the default listener", got, err)
	}
}

func TestSetProjectStripe_RefusesBadThinSettings(t *testing.T) {
	for name, u := range map[string]StripeUpdate{
		"snapshot event":       thinUpdate("", "", "charge.captured"),
		"wildcard":             thinUpdate("", "", "*"),
		"systemd specifier":    thinUpdate("", "", "v2.core.%h"),
		"newline":              thinUpdate("", "", "v2.core.x\nExecStartPre=/bin/evil"),
		"default route reused": thinUpdate("", DefaultStripeWebhookPath, thinEvent),
		"path without events":  {ThinPath: ptr("/thin")},
	} {
		dir := t.TempDir()
		if err := SetProjectStripe(dir, u); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(filepath.Join(dir, ".lerd.yaml")); err == nil {
			t.Errorf("%s: a refused save wrote .lerd.yaml", name)
		}
	}
}

// A caller editing the config it loaded must not change the cached copy.
func TestLoadProjectConfig_ThinEventsAreNotShared(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), "stripe:\n  thin_events: [v2.core.account.updated]\n")
	first, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	first.Stripe.ThinEvents[0] = "changed"
	if second, _ := LoadProjectConfig(dir); second.Stripe.ThinEvents[0] != "v2.core.account.updated" {
		t.Errorf("cached thin events changed to %q", second.Stripe.ThinEvents[0])
	}
}

// A field .lerd.local.yaml sets wins on the next read, so changing it here
// would not stick and could leave a thin path without events.
func TestSetProjectStripe_RefusesFieldsTheLocalFileSets(t *testing.T) {
	const committed = "stripe:\n  path: /hook\n  thin_events: [v2.core.account.updated]\n  thin_path: /thin\n"
	for name, tc := range map[string]struct {
		local, field string
		update       StripeUpdate
	}{
		"clearing events under a local thin path": {"thin_path: /mythin", "stripe.thin_path", StripeUpdate{ThinEvents: &[]string{}}},
		"thin path":   {"thin_path: /mythin", "stripe.thin_path", StripeUpdate{ThinPath: ptr("/other")}},
		"thin events": {"thin_events: [v2.core.account.created]", "stripe.thin_events", StripeUpdate{ThinEvents: &[]string{thinEvent}}},
		"path":        {"path: /mine", "stripe.path", StripeUpdate{Path: "/other"}},
		"secret key":  {"secret_env_key: MINE", "stripe.secret_env_key", StripeUpdate{SecretEnvKey: "OTHER"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, ".lerd.yaml"), committed)
			writeFile(t, filepath.Join(dir, ".lerd.local.yaml"), "stripe:\n  "+tc.local+"\n")
			err := SetProjectStripe(dir, tc.update)
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Errorf("error = %v, want a refusal naming %s", err, tc.field)
			}
			if b, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml")); string(b) != committed {
				t.Errorf(".lerd.yaml changed:\n%s", b)
			}
		})
	}
}

// The dashboard sends every field back, so one the local file sets passes as
// long as it is unchanged, with or without its leading slash.
func TestSetProjectStripe_KeepsUnchangedLocalFields(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), "stripe:\n  thin_events: [v2.core.account.updated]\n")
	writeFile(t, filepath.Join(dir, ".lerd.local.yaml"), "stripe:\n  path: mine\n  thin_path: mythin\n")
	if err := SetProjectStripe(dir, thinUpdate("/mine", "/mythin", thinEvent)); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveStripeForward(dir, "", "")
	if want := (StripeForward{URL: "/mine", ThinURL: "/mythin", ThinEvents: []string{thinEvent}}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v, want %+v", got, err, want)
	}
}

// A local file that only blanks the project name must not bring back the
// settings a save just cleared.
func TestSetProjectStripe_ClearsBesideABlankLocalProject(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), "stripe:\n  project_name: team\n  thin_events: [v2.core.account.updated]\n")
	writeFile(t, filepath.Join(dir, ".lerd.local.yaml"), "stripe:\n  project_name: \"\"\n")
	if err := SetProjectStripe(dir, StripeUpdate{ThinEvents: &[]string{}}); err != nil {
		t.Fatal(err)
	}
	if events, _ := StripeThinSettings(dir); len(events) != 0 {
		t.Errorf("thin events = %v after clearing them", events)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml")); !strings.Contains(string(b), "project_name: team") {
		t.Errorf("the committed project name was lost:\n%s", b)
	}
}

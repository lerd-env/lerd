package plugins

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const shareManifest = "api_version: 1\nname: %s\nshare_tools:\n  - name: tunnel\n    label: Tunnel\n    run: bin/run\n"

func TestShareTools_ListsEveryPluginToolUnderItsPluginName(t *testing.T) {
	isolate(t)
	writePlugin(t, Dir(), "relay", strings.Replace(shareManifest, "%s", "relay", 1))
	writePlugin(t, Dir(), "plain", "api_version: 1\nname: plain\n")

	got := ShareTools()
	if len(got) != 1 || got[0].ID() != "relay:tunnel" || got[0].Label != "Tunnel" {
		t.Fatalf("got %+v, want only relay:tunnel", got)
	}
	if ShareToolByID("relay:tunnel") == nil {
		t.Fatal("an installed tool must be found by its id")
	}
	for _, id := range []string{"tunnel", "relay:other", "ngrok", ""} {
		if ShareToolByID(id) != nil {
			t.Fatalf("%q must not resolve to a plugin tool", id)
		}
	}
}

func TestReadManifest_ShareToolRefusals(t *testing.T) {
	cases := map[string]string{
		"must be lowercase": "share_tools:\n  - name: Tunnel\n    label: T\n    run: bin/run\n",
		"needs a label":     "share_tools:\n  - name: tunnel\n    run: bin/run\n",
		"declared twice":    "share_tools:\n  - name: tunnel\n    label: T\n    run: bin/run\n  - name: tunnel\n    label: U\n    run: bin/run\n",
		"bin/nope":          "share_tools:\n  - name: tunnel\n    label: T\n    run: bin/nope\n",
		"not a path":        "share_tools:\n  - name: tunnel\n    label: T\n    run: bin/run\n    binary: ../relay\n",
		"absolute HTTP":     "share_tools:\n  - name: tunnel\n    label: T\n    run: bin/run\n    binary: relay\n    install_url: javascript:alert(1)\n",
		"needs a binary":    "share_tools:\n  - name: tunnel\n    label: T\n    run: bin/run\n    install_url: https://relay.example/download\n",
	}
	for want, tools := range cases {
		dir := writePlugin(t, t.TempDir(), "p", "api_version: 1\nname: p\n"+tools)
		if _, err := ReadPlugin(dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", want, err)
		}
	}
}

func TestParseShareURL(t *testing.T) {
	cases := []struct {
		line, want string
		ok         bool
	}{
		{`{"lerd_url":"https://abc.relay.example"}`, "https://abc.relay.example", true},
		{`  {"lerd_url":"http://abc.relay.example:8080/"}  `, "http://abc.relay.example:8080/", true},
		{`Added route abc → 127.0.0.1:41234`, "", false},
		{`https://abc.relay.example`, "", false},
		// A JSON log line from the tool or a child it runs is not the announcement.
		{`{"lvl":"info","msg":"listening","url":"http://127.0.0.1:41234"}`, "", false},
		// A field lerd does not know yet is skipped, so the line can grow
		// without an older lerd waiting for a URL it refused.
		{`{"lerd_url":"https://abc.relay.example","expires":"1h"}`, "https://abc.relay.example", true},
		{`{"lerd_url":"ftp://abc.relay.example"}`, "", false},
		{`{"lerd_url":"https://"}`, "", false},
		{`{"lerd_url":""}`, "", false},
	}
	for _, c := range cases {
		got, ok := ParseShareURL(c.line)
		if got != c.want || ok != c.ok {
			t.Errorf("ParseShareURL(%q) = %q, %v; want %q, %v", c.line, got, ok, c.want, c.ok)
		}
	}
}

const optionsManifest = `api_version: 1
name: relay
share_tools:
  - name: tunnel
    label: Relay
    run: bin/run
    options:
      - {key: route_name, label: Route name, type: text, description: A readable name}
      - {key: token, label: Token, type: secret}
`

func TestShareOptions_RefusedByName(t *testing.T) {
	cases := map[string]string{
		`type "color"`:       "      - {key: hue, label: Hue, type: color}\n",
		`key "Route"`:        "      - {key: Route, label: R, type: text}\n",
		`option "a" needs a`: "      - {key: a, type: text}\n",
		`"a" is declared tw`: "      - {key: a, label: A, type: text}\n      - {key: a, label: B, type: text}\n",
	}
	for want, opts := range cases {
		m := "api_version: 1\nname: p\nshare_tools:\n  - name: tunnel\n    label: T\n    run: bin/run\n    options:\n" + opts
		dir := writePlugin(t, t.TempDir(), "p", m)
		if _, err := ReadPlugin(dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", want, err)
		}
	}
}

func TestShareOptions_SetReportAndEnv(t *testing.T) {
	isolate(t)
	writePlugin(t, Dir(), "relay", optionsManifest)
	tool := ShareToolByID("relay:tunnel")

	if err := tool.SetOptions(map[string]string{"route_name": "shop", "token": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	got := tool.OptionStatus()
	if got[0].Value != "shop" || !got[0].Set || got[1].Value != "" || !got[1].Set {
		t.Fatalf("status = %+v, want the text value shown and the secret only marked set", got)
	}
	env, err := tool.OptionEnv()
	if err != nil {
		t.Fatal(err)
	}
	if env["LERD_OPTION_ROUTE_NAME"] != "shop" || env["LERD_OPTION_TOKEN"] != "s3cret" {
		t.Fatalf("env = %v", env)
	}

	// A key left out stays as it was; an empty value clears it.
	if err := tool.SetOptions(map[string]string{"route_name": ""}); err != nil {
		t.Fatal(err)
	}
	env, _ = tool.OptionEnv()
	if _, ok := env["LERD_OPTION_ROUTE_NAME"]; ok || env["LERD_OPTION_TOKEN"] != "s3cret" {
		t.Fatalf("env = %v, want route_name cleared and the token kept", env)
	}

	if err := tool.SetOptions(map[string]string{"colour": "red"}); err == nil || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("err = %v, want an unknown option refused by name", err)
	}
}

// The CLI and the dashboard can save different keys at once; neither may
// drop the other's change.
func TestShareOptions_ConcurrentSavesKeepEveryKey(t *testing.T) {
	isolate(t)
	writePlugin(t, Dir(), "relay", optionsManifest)
	tool := ShareToolByID("relay:tunnel")
	var wg sync.WaitGroup
	for _, key := range []string{"route_name", "token"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				if err := tool.SetOptions(map[string]string{key: fmt.Sprint(key, i)}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	env, err := tool.OptionEnv()
	if err != nil {
		t.Fatal(err)
	}
	if env["LERD_OPTION_ROUTE_NAME"] != "route_name49" || env["LERD_OPTION_TOKEN"] != "token49" {
		t.Fatalf("env = %v, want both keys' last values", env)
	}
}

func TestShareOptions_SecretsAreReadableOnlyByTheUser(t *testing.T) {
	isolate(t)
	writePlugin(t, Dir(), "relay", optionsManifest)
	tool := ShareToolByID("relay:tunnel")
	if err := tool.SetOptions(map[string]string{"token": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(tool.optionsFile())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}

// The dashboard's service runs with a bare PATH, so a plugin's requirement
// is found where lerd finds its own tools, ~/.local/bin included.
func TestRequires_FoundInTheUsersLocalBin(t *testing.T) {
	isolate(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	local := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "relaycli"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	dir := writePlugin(t, t.TempDir(), "p", "api_version: 1\nname: p\nrequires: [relaycli]\n")
	if _, err := ReadPlugin(dir); err != nil {
		t.Fatalf("a requirement in ~/.local/bin must count as present: %v", err)
	}
}

// Share options can hold secrets and only the tool reads them, so a removed
// plugin takes them with it.
func TestRemove_DropsShareOptions(t *testing.T) {
	isolate(t)
	writePlugin(t, Dir(), "relay", optionsManifest)
	tool := ShareToolByID("relay:tunnel")
	if err := tool.SetOptions(map[string]string{"token": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	if err := Remove("relay"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(tool.optionsFile())); !os.IsNotExist(err) {
		t.Errorf("share options still there after remove, stat err = %v", err)
	}
}

// A save that raced a remove must not write the removed plugin's settings back.
func TestShareOptions_SaveAfterRemoveIsRefused(t *testing.T) {
	isolate(t)
	writePlugin(t, Dir(), "relay", optionsManifest)
	tool := ShareToolByID("relay:tunnel")
	if err := Remove("relay"); err != nil {
		t.Fatal(err)
	}
	if err := tool.SetOptions(map[string]string{"token": "s3cret"}); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("err = %v, want the save refused", err)
	}
	if _, err := os.Stat(tool.optionsFile()); !os.IsNotExist(err) {
		t.Errorf("settings written back for a removed plugin, stat err = %v", err)
	}
}

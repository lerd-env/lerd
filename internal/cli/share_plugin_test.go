package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/plugins"
)

// installShareToolPlugin puts a plugin named relay with one share tool, whose
// run file is script, into an isolated plugins directory.
func installShareToolPlugin(t *testing.T, script string) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(plugins.Dir(), "relay")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "api_version: 1\nname: relay\nshare_tools:\n  - name: tunnel\n    label: Relay\n    run: bin/share\n"
	if err := os.WriteFile(filepath.Join(dir, plugins.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "share"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestShareTools_listsPluginToolsAfterTheBuiltIns(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	installShareToolPlugin(t, "")
	info := ShareTools()
	last := info.Tools[len(info.Tools)-1]
	if last.Name != "relay:tunnel" || last.Label != "Relay" || !last.Installed {
		t.Fatalf("last tool = %+v, want the plugin's, installed", last)
	}
	if info.Auto == "relay:tunnel" {
		t.Fatal("a plugin tool is only used when picked, never by auto-detection")
	}
}

func TestResolveTunnelTool_pluginTool(t *testing.T) {
	installShareToolPlugin(t, "")
	tool, err := resolveTunnelTool("relay:tunnel", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := shareToolCanonicalName(tool); got != "relay:tunnel" {
		t.Fatalf("canonical name = %q", got)
	}
}

func TestPickShareTool_defaultFromARemovedPluginSaysSo(t *testing.T) {
	installShareToolPlugin(t, "")
	_, err := pickShareTool(false, false, false, false, false, false, "", "gone:tunnel", "", "")
	if err == nil || !strings.Contains(err.Error(), "gone:tunnel") {
		t.Fatalf("err = %v, want the missing tool named", err)
	}
	tool, err := pickShareTool(false, false, false, false, false, false, "", "relay:tunnel", "", "")
	if err != nil || shareToolCanonicalName(tool) != "relay:tunnel" {
		t.Fatalf("an installed plugin default must be picked, got %v, %v", tool, err)
	}
}

func TestParseTunnelURL_pluginToolReadsItsAnnouncement(t *testing.T) {
	if u, ok := parseTunnelURL("relay:tunnel", `{"lerd_url":"https://abc.relay.example"}`); !ok || u != "https://abc.relay.example" {
		t.Fatalf("got %q, %v", u, ok)
	}
	if _, ok := parseTunnelURL("relay:tunnel", "https://abc.relay.example"); ok {
		t.Fatal("a plugin tool announces its URL only through the JSON line")
	}
}

// A plugin's script often starts the real tunnel as a child. Stopping the
// share must take the child down too, or the site stays public.
func TestPluginShareTool_runsWithTheProxyAndStopsItsChildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	installShareToolPlugin(t, `sleep 300 &
echo $! > `+pidFile+`
echo "connecting to 127.0.0.1:$LERD_PORT"
echo "{\"lerd_url\":\"https://$LERD_SITE.relay.example/$LERD_DOMAIN\"}"
wait
`)
	tool, err := resolveTunnelTool("relay:tunnel", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	target := shareTarget{name: "acme", domain: "acme.test"}
	cmd, stop, err := buildTunnelCommand(tool, "", target, 80, 443, true)
	if err != nil {
		t.Fatal(err)
	}
	key := "plugin-share-test"
	url, err := startTunnelProcess(key, shareToolCanonicalName(tool), cmd, stop, 5*time.Second, "", "")
	t.Cleanup(func() { stopTunnelByKey(key) })
	if err != nil {
		t.Fatal(err)
	}
	if url != "https://acme.relay.example/acme.test" {
		t.Fatalf("url = %q, want the site and domain the plugin was handed", url)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	child, _ := strconv.Atoi(strings.TrimSpace(string(raw)))

	if !stopTunnelByKey(key) {
		t.Fatal("the plugin tunnel must be tracked like any other")
	}
	for range 100 {
		if syscall.Kill(child, 0) != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("child %d of the plugin's script outlived the share", child)
}

func TestPluginShareTool_exitWithoutAURLReportsWhatItSaid(t *testing.T) {
	installShareToolPlugin(t, "echo 'relay: not logged in' >&2; exit 1\n")
	tool, err := resolveTunnelTool("relay:tunnel", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cmd, stop, err := buildTunnelCommand(tool, "", shareTarget{name: "acme", domain: "acme.test"}, 80, 443, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = startTunnelProcess("plugin-share-fail", "relay:tunnel", cmd, stop, 5*time.Second, "", "")
	if err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("err = %v, want the plugin's own message", err)
	}
}

func TestRunShare_toolFlagStandsAlone(t *testing.T) {
	err := runShare(nil, true, false, false, false, false, false, "", "", "", "relay:tunnel")
	if err == nil || !strings.Contains(err.Error(), "--tool") {
		t.Fatalf("err = %v, want --tool refused next to a tool flag", err)
	}
	err = runShare(nil, false, false, false, false, false, false, "shop.example.com", "", "", "relay:tunnel")
	if err == nil || !strings.Contains(err.Error(), "--tool") {
		t.Fatalf("err = %v, want --tool refused next to --domain", err)
	}
}

// The menu's Auto row names what a bare start runs, and a plugin default is
// what runs.
func TestAutoShareToolName_namesAnInstalledPluginDefault(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ssh"))
	installShareToolPlugin(t, "")
	if got := autoShareToolName("relay:tunnel", ""); got != "relay:tunnel" {
		t.Fatalf("auto = %q, want the plugin default", got)
	}
	if got := autoShareToolName("gone:tunnel", ""); got != "localhost-run" {
		t.Fatalf("auto = %q, want detection when the default's plugin is gone", got)
	}
}

func installOptionPlugin(t *testing.T, script string) {
	t.Helper()
	installShareToolPlugin(t, script)
	manifest := "api_version: 1\nname: relay\nshare_tools:\n  - name: tunnel\n    label: Relay\n    run: bin/share\n    options:\n      - {key: region, label: Region, type: text}\n      - {key: token, label: Token, type: secret}\n"
	if err := os.WriteFile(filepath.Join(plugins.Dir(), "relay", plugins.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestShareTools_reportsPluginOptionsWithoutSecrets(t *testing.T) {
	installOptionPlugin(t, "")
	if err := SetShareToolOptions("relay:tunnel", map[string]string{"region": "eu", "token": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	info := ShareTools()
	opts := info.Tools[len(info.Tools)-1].Options
	if len(opts) != 2 || opts[0].Value != "eu" || opts[1].Value != "" || !opts[1].Set {
		t.Fatalf("options = %+v", opts)
	}
}

func TestSetShareToolOptions_refusesABuiltInOrUnknownTool(t *testing.T) {
	installOptionPlugin(t, "")
	for _, id := range []string{"ngrok", "gone:tunnel"} {
		if err := SetShareToolOptions(id, map[string]string{"region": "eu"}); err == nil || !strings.Contains(err.Error(), id) {
			t.Fatalf("%s: err = %v", id, err)
		}
	}
}

func TestPluginShareTool_getsItsOptions(t *testing.T) {
	installOptionPlugin(t, `echo "{\"lerd_url\":\"https://$LERD_OPTION_REGION.relay.example/$LERD_OPTION_TOKEN\"}"; exec sleep 30`+"\n")
	if err := SetShareToolOptions("relay:tunnel", map[string]string{"region": "eu", "token": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	tool, err := resolveTunnelTool("relay:tunnel", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cmd, stop, err := buildTunnelCommand(tool, "", shareTarget{name: "acme", domain: "acme.test"}, 80, 443, true)
	if err != nil {
		t.Fatal(err)
	}
	key := "plugin-share-options"
	url, err := startTunnelProcess(key, "relay:tunnel", cmd, stop, 5*time.Second, "", "")
	t.Cleanup(func() { stopTunnelByKey(key) })
	if err != nil || url != "https://eu.relay.example/s3cret" {
		t.Fatalf("url = %q, err = %v", url, err)
	}
}

func TestShareOptionCmd_setsShowsAndClears(t *testing.T) {
	installOptionPlugin(t, "")
	run := func(args ...string) string {
		t.Helper()
		var out strings.Builder
		cmd := NewShareOptionCmd()
		cmd.SetOut(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}
	run("relay:tunnel", "region", "eu")
	run("relay:tunnel", "token", "s3cret")
	shown := run("relay:tunnel")
	if !strings.Contains(shown, "region") || !strings.Contains(shown, "eu") || strings.Contains(shown, "s3cret") || !strings.Contains(shown, "token") {
		t.Fatalf("listing = %q, want region's value and the token only marked set", shown)
	}
	run("relay:tunnel", "region", "none")
	if strings.Contains(run("relay:tunnel"), "eu") {
		t.Fatal("none clears the option")
	}
}

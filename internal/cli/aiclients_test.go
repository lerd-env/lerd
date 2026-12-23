package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/hostbin"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/podman"
	toml "github.com/pelletier/go-toml/v2"
)

// TestMain stubs the Claude Code CLI seam so the cli test suite never mutates the
// developer's real `claude mcp` registration (RemoveGlobalAISkills and the
// enable-global path otherwise shell out to the live binary).
//
// The install prefixes are emptied for the same reason: tests that hand a
// fixture PATH are describing a host with only what they set up, and searching
// /opt/homebrew/bin would let a developer's own cloudflared or Node decide the
// result. Tests that exercise the fallback set their own.
func TestMain(m *testing.M) {
	claudeAvailable = func() bool { return false }
	claudeMCP = func(args ...string) ([]byte, error) { return nil, nil }
	claudePlugin = func(args ...string) ([]byte, error) { return nil, nil }
	hostbin.ExtraDirs = func() []string { return nil }
	// A test must never ask the machine's own watcher to start its services.
	askWatcherToEnsure = func(string, func()) (bool, error) { return false, nil }
	// Nor ask the machine's own dashboard to drop shares.
	pruneInstanceSharesFn = func(*config.Site) {}
	// Nor read the machine's own PHP containers when deciding what to stop.
	fpmRunsACommand = func(string) bool { return false }
	// Nor the machine's own choice of runtime for its service containers.
	podman.AppleUnitFn = func(string) bool { return false }
	servicesOnAppleFn = func() bool { return false }
	// A developer running Claude Code under another profile would otherwise
	// have the global skill tests write into that real profile.
	os.Unsetenv("CLAUDE_CONFIG_DIR")
	// Nor install Node through the machine's own version manager.
	managesNodeFn = func() bool { return false }
	platform.Current.TrayHost = true
	// Inside WSL the enable-global path would otherwise write the real Windows profile.
	platform.Current.WindowsSide = false
	// Securing a site generates a CA when none is there, and on macOS the
	// default CAROOT ignores the XDG vars the tests redirect.
	caroot, err := os.MkdirTemp("", "lerd-test-caroot-*")
	if err != nil {
		panic(err)
	}
	os.Setenv("CAROOT", caroot)
	code := m.Run()
	os.RemoveAll(caroot)
	os.Exit(code)
}

// TestCopilotUsesServersKey verifies the VS Code config quirk: the top-level key
// is "servers" (not "mcpServers") and each entry carries "type":"stdio".
func TestCopilotUsesServersKey(t *testing.T) {
	dir := t.TempDir()
	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("WriteProjectAISkills: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, ".vscode", "mcp.json"))
	if err != nil {
		t.Fatalf("read .vscode/mcp.json: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse .vscode/mcp.json: %v", err)
	}
	if _, bad := cfg["mcpServers"]; bad {
		t.Errorf("VS Code config must not use mcpServers key: %s", data)
	}
	servers, ok := cfg["servers"].(map[string]any)
	if !ok {
		t.Fatalf("VS Code config missing servers key: %s", data)
	}
	lerd, ok := servers["lerd"].(map[string]any)
	if !ok {
		t.Fatalf("servers.lerd missing: %s", data)
	}
	if lerd["type"] != "stdio" {
		t.Errorf("servers.lerd.type should be stdio, got %v", lerd["type"])
	}
	if lerd["command"] != "lerd" {
		t.Errorf("servers.lerd.command should be lerd, got %v", lerd["command"])
	}
}

// TestGeminiUsesMcpServersKey confirms Gemini's settings.json keeps the standard
// mcpServers key (a regression guard alongside the VS Code servers quirk).
func TestGeminiUsesMcpServersKey(t *testing.T) {
	dir := t.TempDir()
	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("WriteProjectAISkills: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".gemini", "settings.json"))
	if err != nil {
		t.Fatalf("read .gemini/settings.json: %v", err)
	}
	if !strings.Contains(string(data), `"mcpServers"`) {
		t.Errorf("gemini settings.json should use mcpServers key: %s", data)
	}
}

// TestAntigravityGlobalConfig confirms Antigravity registers at its HOME-level
// path with the mcpServers key and no stdio type field, and that it has no
// project-scoped MCP config (its project scope is a no-op).
func TestAntigravityGlobalConfig(t *testing.T) {
	home := t.TempDir()
	var ag aiClient
	for _, c := range aiClients {
		if c.Name == "antigravity" {
			ag = c
		}
	}
	if ag.Name == "" {
		t.Fatal("antigravity client not registered")
	}
	if ag.ProjectMCP != "" {
		t.Errorf("antigravity should be global-only, got ProjectMCP=%q", ag.ProjectMCP)
	}
	if err := writeClientMCP(filepath.Join(home, ag.GlobalMCP), ag); err != nil {
		t.Fatalf("writeClientMCP: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"))
	if err != nil {
		t.Fatalf("read antigravity config: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse: %v", err)
	}
	servers, _ := cfg["mcpServers"].(map[string]any)
	lerd, ok := servers["lerd"].(map[string]any)
	if !ok {
		t.Fatalf("mcpServers.lerd missing: %s", data)
	}
	if _, hasType := lerd["type"]; hasType {
		t.Errorf("antigravity entry should not carry a type field: %s", data)
	}
}

func TestMergeCodexTOML_createsAndPreservesOther(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	seed := "model = \"o4\"\n\n[mcp_servers.other]\ncommand = \"x\"\n"
	if err := os.WriteFile(path, []byte(seed), 0644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err := mergeCodexTOML(path); err != nil {
		t.Fatalf("mergeCodexTOML: %v", err)
	}

	data, _ := os.ReadFile(path)
	doc := map[string]any{}
	if err := toml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if doc["model"] != "o4" {
		t.Errorf("top-level model key was lost: %s", data)
	}
	servers, _ := doc["mcp_servers"].(map[string]any)
	if _, ok := servers["other"]; !ok {
		t.Errorf("unrelated mcp_servers.other was dropped: %s", data)
	}
	lerd, ok := servers["lerd"].(map[string]any)
	if !ok {
		t.Fatalf("mcp_servers.lerd not added: %s", data)
	}
	if lerd["command"] != "lerd" {
		t.Errorf("lerd.command should be lerd, got %v", lerd["command"])
	}
}

func TestMergeCodexTOML_idempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := mergeCodexTOML(path); err != nil {
		t.Fatalf("first: %v", err)
	}
	first, _ := os.ReadFile(path)
	if err := mergeCodexTOML(path); err != nil {
		t.Fatalf("second: %v", err)
	}
	second, _ := os.ReadFile(path)
	if string(first) != string(second) {
		t.Errorf("mergeCodexTOML not idempotent:\n%s\n---\n%s", first, second)
	}
}

func TestRemoveCodexTOML_removesOnlyLerd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	seed := "[mcp_servers.lerd]\ncommand = \"lerd\"\n\n[mcp_servers.other]\ncommand = \"x\"\n"
	if err := os.WriteFile(path, []byte(seed), 0644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	changed, err := removeCodexTOML(path)
	if err != nil {
		t.Fatalf("removeCodexTOML: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true")
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "[mcp_servers.lerd]") {
		t.Errorf("lerd entry should be gone: %s", data)
	}
	if !strings.Contains(string(data), "[mcp_servers.other]") {
		t.Errorf("other entry was dropped: %s", data)
	}
}

func TestRemoveCodexTOML_deletesFileWhenEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[mcp_servers.lerd]\ncommand = \"lerd\"\n"), 0644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	changed, err := removeCodexTOML(path)
	if err != nil {
		t.Fatalf("removeCodexTOML: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("empty config.toml should be removed, err=%v", err)
	}
}

// TestCopilotInstructionsPreserveUserContent confirms the sentinel merge keeps a
// user's existing copilot-instructions.md content when the lerd block is added.
func TestCopilotInstructionsPreserveUserContent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".github", "copilot-instructions.md")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(p, []byte("# House rules\n\nUse tabs.\n"), 0644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("WriteProjectAISkills: %v", err)
	}

	got, _ := os.ReadFile(p)
	if !strings.Contains(string(got), "Use tabs.") {
		t.Errorf("user instructions were dropped:\n%s", got)
	}
	if !strings.Contains(string(got), "<!-- lerd:begin -->") {
		t.Errorf("lerd block not added:\n%s", got)
	}
}

// TestWriteGlobalMCPConfigs_writesFileBackedClients checks the global MCP config
// path for the file-backed clients. It deliberately bypasses writeGlobalMCPConfigs
// (which would shell out to the real `claude mcp add` CLI and mutate this
// machine's actual registration) by driving writeClientMCP per client.
func TestWriteGlobalMCPConfigs_writesFileBackedClients(t *testing.T) {
	home := t.TempDir()
	for _, c := range aiClients {
		if c.GlobalViaCLI || c.GlobalMCP == "" {
			continue
		}
		if err := writeClientMCP(filepath.Join(home, c.GlobalMCP), c); err != nil {
			t.Fatalf("writeClientMCP(%s): %v", c.Name, err)
		}
	}
	for _, rel := range []string{
		filepath.Join(".cursor", "mcp.json"),
		filepath.Join(".codeium", "windsurf", "mcp_config.json"),
		filepath.Join(".junie", "mcp", "mcp.json"),
		filepath.Join(".gemini", "settings.json"),
		filepath.Join(".codex", "config.toml"),
		filepath.Join(".config", "Code", "User", "mcp.json"),
		filepath.Join(".gemini", "config", "mcp_config.json"),
	} {
		if _, err := os.Stat(filepath.Join(home, rel)); err != nil {
			t.Errorf("global MCP config %s missing: %v", rel, err)
		}
	}
	// Global JSON entries must not carry LERD_SITE_PATH.
	data, _ := os.ReadFile(filepath.Join(home, ".gemini", "settings.json"))
	if strings.Contains(string(data), "LERD_SITE_PATH") {
		t.Errorf("global entry should not pin LERD_SITE_PATH: %s", data)
	}
}

// TestRefreshGlobalAISkills_onlyTouchesExisting confirms `lerd update` does not
// expand a user's footprint: a global user who only had the Claude skill keeps
// it refreshed but does not get ~/.gemini/GEMINI.md or ~/.codex/AGENTS.md created.
func TestRefreshGlobalAISkills_onlyTouchesExisting(t *testing.T) {
	home := t.TempDir()
	skill := filepath.Join(home, ".claude", "skills", "lerd", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(skill, []byte("stale"), 0644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err := RefreshGlobalAISkills(home, false); err != nil {
		t.Fatalf("RefreshGlobalAISkills: %v", err)
	}

	if got, _ := os.ReadFile(skill); string(got) == "stale" {
		t.Error("existing SKILL.md was not refreshed")
	}
	for _, rel := range []string{
		filepath.Join(".gemini", "GEMINI.md"),
		filepath.Join(".codex", "AGENTS.md"),
		filepath.Join(".cursor", "rules", "lerd.mdc"),
	} {
		if _, err := os.Stat(filepath.Join(home, rel)); !os.IsNotExist(err) {
			t.Errorf("refresh created %s for a client the user never enabled (err=%v)", rel, err)
		}
	}
}

// TestRefreshGlobalAISkills_skipsForeignSentinelFile confirms refresh does not
// adopt a user's own AGENTS.md/GEMINI.md that lacks the lerd sentinel block.
func TestRefreshGlobalAISkills_skipsForeignSentinelFile(t *testing.T) {
	home := t.TempDir()
	agents := filepath.Join(home, ".codex", "AGENTS.md")
	if err := os.MkdirAll(filepath.Dir(agents), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(agents, []byte("# my own codex notes\n"), 0644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err := RefreshGlobalAISkills(home, false); err != nil {
		t.Fatalf("RefreshGlobalAISkills: %v", err)
	}

	got, _ := os.ReadFile(agents)
	if strings.Contains(string(got), "<!-- lerd:begin -->") {
		t.Errorf("refresh injected a lerd block into a user's own AGENTS.md:\n%s", got)
	}
}

// TestRefreshProjectAISkills_onlyTouchesExisting confirms project refresh updates
// only the clients already set up and does not add new client files to the repo.
func TestRefreshProjectAISkills_onlyTouchesExisting(t *testing.T) {
	dir := t.TempDir()
	// Simulate an old opt-in: Claude MCP config + skill present, nothing else.
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"),
		[]byte(`{"mcpServers":{"lerd":{"command":"lerd","args":["mcp"]}}}`), 0644); err != nil {
		t.Fatalf("seed mcp.json: %v", err)
	}
	skill := filepath.Join(dir, ".claude", "skills", "lerd", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(skill, []byte("stale"), 0644); err != nil {
		t.Fatalf("seed skill: %v", err)
	}

	if err := RefreshProjectAISkills(dir, false); err != nil {
		t.Fatalf("RefreshProjectAISkills: %v", err)
	}

	if got, _ := os.ReadFile(skill); string(got) == "stale" {
		t.Error("existing SKILL.md was not refreshed")
	}
	for _, rel := range []string{".vscode/mcp.json", ".gemini/settings.json", "GEMINI.md", "AGENTS.md", ".github/copilot-instructions.md", ".cursor/mcp.json"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
			t.Errorf("project refresh created %s for a client never opted into (err=%v)", rel, err)
		}
	}
}

// TestRefreshProjectAISkills_respectsOptOut confirms a project with
// mcp_inject: false in .lerd.yaml is left untouched on the automatic refresh
// path, so a self-update never rewrites its committed MCP config.
func TestRefreshProjectAISkills_respectsOptOut(t *testing.T) {
	dir := t.TempDir()
	stale := []byte(`{"mcpServers":{"lerd":{"command":"lerd","args":["mcp"]}}}`)
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), stale, 0644); err != nil {
		t.Fatalf("seed mcp.json: %v", err)
	}
	skill := filepath.Join(dir, ".claude", "skills", "lerd", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(skill, []byte("stale"), 0644); err != nil {
		t.Fatalf("seed skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("mcp_inject: false\n"), 0644); err != nil {
		t.Fatalf("seed .lerd.yaml: %v", err)
	}

	if err := RefreshProjectAISkills(dir, false); err != nil {
		t.Fatalf("RefreshProjectAISkills: %v", err)
	}

	if got, _ := os.ReadFile(skill); string(got) != "stale" {
		t.Error("opted-out project had its SKILL.md rewritten")
	}
	if got, _ := os.ReadFile(filepath.Join(dir, ".mcp.json")); string(got) != string(stale) {
		t.Errorf("opted-out project had its .mcp.json rewritten: %s", got)
	}
}

// TestSweepLegacySharedAIMCP_removesLerdKeepsBoost confirms the .ai/mcp/mcp.json
// cleanup strips only lerd's entry, leaves a Boost-owned entry intact, and
// deletes the file plus its empty parents when lerd was the sole server.
func TestSweepLegacySharedAIMCP_removesLerdKeepsBoost(t *testing.T) {
	// Boost owns the file: lerd's entry is stripped, laravel-boost stays.
	shared := t.TempDir()
	p := filepath.Join(shared, ".ai", "mcp", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := `{"mcpServers":{"laravel-boost":{"command":"php"},"lerd":{"command":"lerd","args":["mcp"]}}}`
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if !sweepLegacySharedAIMCP(shared) {
		t.Fatal("sweep should report a change")
	}
	got, _ := os.ReadFile(p)
	if strings.Contains(string(got), `"lerd"`) {
		t.Errorf("lerd entry should be gone: %s", got)
	}
	if !strings.Contains(string(got), "laravel-boost") {
		t.Errorf("laravel-boost entry should survive: %s", got)
	}

	// lerd-only file: the whole .ai/mcp/mcp.json and its empty parents are removed.
	solo := t.TempDir()
	sp := filepath.Join(solo, ".ai", "mcp", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(sp), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(sp, []byte(`{"mcpServers":{"lerd":{"command":"lerd"}}}`), 0644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if !sweepLegacySharedAIMCP(solo) {
		t.Fatal("sweep should report a change for the solo file")
	}
	if _, err := os.Stat(filepath.Join(solo, ".ai")); !os.IsNotExist(err) {
		t.Errorf("empty .ai directory should be removed, err=%v", err)
	}

	// No file: no-op.
	if sweepLegacySharedAIMCP(t.TempDir()) {
		t.Error("sweep of a dir with no .ai/mcp/mcp.json should report no change")
	}
}

// TestProjectMCP_isPortable confirms project-scoped JSON entries carry no
// machine-specific data: no LERD_SITE_PATH and no absolute site path, so a
// committed .mcp.json stays identical across every teammate's checkout.
func TestProjectMCP_isPortable(t *testing.T) {
	dir := t.TempDir()
	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("WriteProjectAISkills: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	if strings.Contains(string(data), "LERD_SITE_PATH") {
		t.Errorf("project entry should not pin LERD_SITE_PATH: %s", data)
	}
	if strings.Contains(string(data), dir) {
		t.Errorf("project entry should not bake in the absolute site dir %s: %s", dir, data)
	}
}

// mergeServerJSON must leave a config that already carries an equivalent lerd
// entry byte-for-byte untouched, so a committed, hand-formatted .mcp.json isn't
// reindented (a spurious git diff) on every install/update. A differing or
// missing entry still writes, and unrelated servers are preserved.
func TestMergeServerJSON_IdempotentOnUnchangedEntry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".mcp.json")

	original := []byte(`{
  "mcpServers": {
    "lerd": {
      "command": "lerd",
      "args": ["mcp"]
    },
    "other": {
      "command": "their-tool"
    }
  }
}
`)
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}

	entry := map[string]any{"command": "lerd", "args": []string{"mcp"}}
	if err := mergeServerJSON(path, "mcpServers", entry); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(original) {
		t.Errorf("file rewritten though the lerd entry was unchanged:\n--- before ---\n%s\n--- after ---\n%s", original, after)
	}

	// A genuinely different entry must still be written, preserving other servers.
	if err := mergeServerJSON(path, "mcpServers", map[string]any{"command": "lerd", "args": []string{"mcp", "--verbose"}}); err != nil {
		t.Fatal(err)
	}
	changed, _ := os.ReadFile(path)
	if string(changed) == string(original) {
		t.Fatal("a differing entry should have been written")
	}
	if !strings.Contains(string(changed), "their-tool") {
		t.Fatal("unrelated server must be preserved on write")
	}
	if !strings.Contains(string(changed), "--verbose") {
		t.Fatal("updated lerd entry must be written")
	}
}

// OpenCode does not use the mcpServers shape every other JSON client shares: the
// entry lives under "mcp", carries type "local" rather than "stdio", and takes
// the whole invocation as one command array (#1542).
func TestOpenCodeEntryShape(t *testing.T) {
	home := t.TempDir()
	var oc aiClient
	for _, c := range aiClients {
		if c.Name == "opencode" {
			oc = c
		}
	}
	if oc.Name == "" {
		t.Fatal("opencode client not registered")
	}
	if oc.ProjectMCP != "opencode.json" {
		t.Errorf("project config should be opencode.json in the project root, got %q", oc.ProjectMCP)
	}
	if want := filepath.Join(".config", "opencode", "opencode.json"); oc.GlobalMCP != want {
		t.Errorf("global config = %q, want %q", oc.GlobalMCP, want)
	}

	if err := writeClientMCP(filepath.Join(home, oc.GlobalMCP), oc); err != nil {
		t.Fatalf("writeClientMCP: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".config", "opencode", "opencode.json"))
	if err != nil {
		t.Fatalf("read opencode config: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse: %v", err)
	}
	servers, _ := cfg["mcp"].(map[string]any)
	lerd, ok := servers["lerd"].(map[string]any)
	if !ok {
		t.Fatalf("mcp.lerd missing: %s", data)
	}
	if lerd["type"] != "local" {
		t.Errorf(`type = %v, want "local": %s`, lerd["type"], data)
	}
	if lerd["enabled"] != true {
		t.Errorf("entry should be enabled: %s", data)
	}
	cmd, ok := lerd["command"].([]any)
	if !ok {
		t.Fatalf("command should be an array, got %T: %s", lerd["command"], data)
	}
	if len(cmd) != 2 || cmd[0] != "lerd" || cmd[1] != "mcp" {
		t.Errorf(`command = %v, want ["lerd","mcp"]: %s`, cmd, data)
	}
	if _, hasArgs := lerd["args"]; hasArgs {
		t.Errorf("OpenCode folds args into command, so args must not be written: %s", data)
	}
}

// The lerd entry must be removable again without disturbing a user's own servers.
func TestOpenCodeRemoveKeepsOtherServers(t *testing.T) {
	home := t.TempDir()
	var oc aiClient
	for _, c := range aiClients {
		if c.Name == "opencode" {
			oc = c
		}
	}
	path := filepath.Join(home, oc.GlobalMCP)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	seed := `{"$schema":"https://opencode.ai/config.json","mcp":{"other":{"type":"local","command":["x"]}}}`
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeClientMCP(path, oc); err != nil {
		t.Fatalf("writeClientMCP: %v", err)
	}
	if !mcpConfigHasLerd(path, oc) {
		t.Fatal("lerd entry not detected after write")
	}
	changed, err := removeClientMCP(path, oc)
	if err != nil || !changed {
		t.Fatalf("removeClientMCP: changed=%v err=%v", changed, err)
	}
	data, _ := os.ReadFile(path)
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse after remove: %v", err)
	}
	servers, _ := cfg["mcp"].(map[string]any)
	if _, still := servers["lerd"]; still {
		t.Errorf("lerd entry survived removal: %s", data)
	}
	if _, other := servers["other"]; !other {
		t.Errorf("removal took the user's own server with it: %s", data)
	}
	if cfg["$schema"] == nil {
		t.Errorf("removal dropped the $schema key: %s", data)
	}
}

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/geodro/lerd/internal/mcp"
	"github.com/geodro/lerd/internal/plugins"
)

// TestEveryMCPToolIsDocumented guards against doc drift: the single canonical
// reference (aidocs/lerd-reference.md, embedded as lerdReference and shared by
// every client) is hand-maintained, not generated from the tool list, so a
// newly registered MCP tool must be added by hand. This fails until that
// happens. Names are matched backtick-wrapped to avoid substring false
// positives (e.g. "node" inside "site_node").
func TestEveryMCPToolIsDocumented(t *testing.T) {
	for _, name := range mcp.ToolNames() {
		token := "`" + name + "`"
		if !strings.Contains(lerdReference, token) {
			t.Errorf("tool %q is missing from aidocs/lerd-reference.md", name)
		}
	}
}

// TestEveryMCPActionIsDocumented is the same guard one level down. Tool names
// alone drifted clean while `tls_renew` and `preset_search` shipped documented
// nowhere, so an assistant reading the reference could not know they existed.
// Actions are matched backtick-wrapped, the form the reference lists them in.
func TestEveryMCPActionIsDocumented(t *testing.T) {
	for tool, actions := range mcp.ToolActions() {
		for _, action := range actions {
			if !strings.Contains(lerdReference, "`"+action+"`") {
				t.Errorf("action %q of tool %q is missing from aidocs/lerd-reference.md", action, tool)
			}
		}
	}
}

func TestWriteGlobalAISkills_writesEveryClientFile(t *testing.T) {
	home := t.TempDir()

	if err := WriteGlobalAISkills(home, false); err != nil {
		t.Fatalf("WriteGlobalAISkills: %v", err)
	}

	expect := []string{
		filepath.Join(home, ".claude", "skills", "lerd", "SKILL.md"),
		filepath.Join(home, ".claude", "skills", "lerd", "plugins.md"),
		filepath.Join(home, ".cursor", "rules", "lerd.mdc"),
		filepath.Join(home, ".junie", "guidelines.md"),
	}
	for _, path := range expect {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("expected %s to exist: %v", path, err)
		}
		if info.Size() == 0 {
			t.Errorf("%s is empty", path)
		}
	}

	skill, err := os.ReadFile(filepath.Join(home, ".claude", "skills", "lerd", "SKILL.md"))
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	if string(skill) != renderClaudeSkill() {
		t.Errorf("SKILL.md content does not match renderClaudeSkill()")
	}

	rules, err := os.ReadFile(filepath.Join(home, ".cursor", "rules", "lerd.mdc"))
	if err != nil {
		t.Fatalf("read lerd.mdc: %v", err)
	}
	if string(rules) != renderCursorRules() {
		t.Errorf("lerd.mdc content does not match renderCursorRules()")
	}

	guidelines, err := os.ReadFile(filepath.Join(home, ".junie", "guidelines.md"))
	if err != nil {
		t.Fatalf("read guidelines.md: %v", err)
	}
	if !strings.Contains(string(guidelines), "<!-- lerd:begin -->") {
		t.Errorf("guidelines.md missing lerd block sentinel")
	}
	if !strings.Contains(string(guidelines), "<!-- lerd:end -->") {
		t.Errorf("guidelines.md missing lerd end sentinel")
	}
}

func TestWriteGlobalAISkills_idempotent(t *testing.T) {
	home := t.TempDir()

	if err := WriteGlobalAISkills(home, false); err != nil {
		t.Fatalf("first call: %v", err)
	}
	if err := WriteGlobalAISkills(home, false); err != nil {
		t.Fatalf("second call: %v", err)
	}

	guidelines, err := os.ReadFile(filepath.Join(home, ".junie", "guidelines.md"))
	if err != nil {
		t.Fatalf("read guidelines: %v", err)
	}
	if got := strings.Count(string(guidelines), "<!-- lerd:begin -->"); got != 1 {
		t.Errorf("expected 1 lerd:begin sentinel, got %d", got)
	}
	if got := strings.Count(string(guidelines), "<!-- lerd:end -->"); got != 1 {
		t.Errorf("expected 1 lerd:end sentinel, got %d", got)
	}
}

func TestWriteGlobalAISkills_preservesExistingGuidelines(t *testing.T) {
	home := t.TempDir()

	guidelinesPath := filepath.Join(home, ".junie", "guidelines.md")
	if err := os.MkdirAll(filepath.Dir(guidelinesPath), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	existing := "# Project guidelines\n\nFollow house style.\n"
	if err := os.WriteFile(guidelinesPath, []byte(existing), 0644); err != nil {
		t.Fatalf("seed guidelines: %v", err)
	}

	if err := WriteGlobalAISkills(home, false); err != nil {
		t.Fatalf("WriteGlobalAISkills: %v", err)
	}

	got, err := os.ReadFile(guidelinesPath)
	if err != nil {
		t.Fatalf("read guidelines: %v", err)
	}
	if !strings.Contains(string(got), "Follow house style.") {
		t.Errorf("existing guidelines content was dropped")
	}
	if !strings.Contains(string(got), "<!-- lerd:begin -->") {
		t.Errorf("lerd block not appended")
	}
}

func TestMcpEnabledGlobally_noMarkers(t *testing.T) {
	home := t.TempDir()
	if mcpEnabledGlobally(home) {
		t.Errorf("expected false when no markers present")
	}
}

func TestMcpEnabledGlobally_detectsClaudeSkill(t *testing.T) {
	home := t.TempDir()
	skill := filepath.Join(home, ".claude", "skills", "lerd", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(skill, []byte("x"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !mcpEnabledGlobally(home) {
		t.Errorf("expected true when SKILL.md marker exists")
	}
}

func TestMcpEnabledGlobally_detectsCursorRules(t *testing.T) {
	home := t.TempDir()
	rules := filepath.Join(home, ".cursor", "rules", "lerd.mdc")
	if err := os.MkdirAll(filepath.Dir(rules), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(rules, []byte("x"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !mcpEnabledGlobally(home) {
		t.Errorf("expected true when lerd.mdc marker exists")
	}
}

func TestMCPGlobalConfigured_readsTheMarkersAlone(t *testing.T) {
	home := t.TempDir()
	if MCPGlobalConfigured(home) {
		t.Errorf("expected false when no markers present")
	}
	rules := filepath.Join(home, ".cursor", "rules", "lerd.mdc")
	if err := os.MkdirAll(filepath.Dir(rules), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(rules, []byte("x"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !MCPGlobalConfigured(home) {
		t.Errorf("expected true once enable-global's marker exists")
	}
}

func TestMCPGlobalConfigured_neverAsksClaude(t *testing.T) {
	asked := false
	prev := claudeMCP
	claudeMCP = func(args ...string) ([]byte, error) { asked = true; return nil, nil }
	t.Cleanup(func() { claudeMCP = prev })

	MCPGlobalConfigured(t.TempDir())
	if asked {
		t.Error("the dashboard's check ran the claude CLI; it reads files only")
	}
}

func TestWriteGlobalAISkills_replacesExistingLerdBlock(t *testing.T) {
	home := t.TempDir()

	guidelinesPath := filepath.Join(home, ".junie", "guidelines.md")
	if err := os.MkdirAll(filepath.Dir(guidelinesPath), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	stale := "# guidelines\n\n<!-- lerd:begin -->\nstale lerd content\n<!-- lerd:end -->\n"
	if err := os.WriteFile(guidelinesPath, []byte(stale), 0644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err := WriteGlobalAISkills(home, false); err != nil {
		t.Fatalf("WriteGlobalAISkills: %v", err)
	}

	got, err := os.ReadFile(guidelinesPath)
	if err != nil {
		t.Fatalf("read guidelines: %v", err)
	}
	if strings.Contains(string(got), "stale lerd content") {
		t.Errorf("stale lerd block was not replaced")
	}
	if !strings.Contains(string(got), "Lerd, a local PHP development environment") {
		t.Errorf("fresh lerd block not written")
	}
}

func TestProjectHasLerdSkills(t *testing.T) {
	dir := t.TempDir()
	if ProjectHasLerdSkills(dir) {
		t.Fatalf("empty dir should not be opted in")
	}

	skill := filepath.Join(dir, ".claude", "skills", "lerd", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(skill, []byte("x"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !ProjectHasLerdSkills(dir) {
		t.Errorf("SKILL.md presence should signal opt-in")
	}

	dir2 := t.TempDir()
	guidelines := filepath.Join(dir2, ".junie", "guidelines.md")
	if err := os.MkdirAll(filepath.Dir(guidelines), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(guidelines, []byte("header only, no lerd markers\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if ProjectHasLerdSkills(dir2) {
		t.Errorf("guidelines without lerd marker should not signal opt-in")
	}

	if err := os.WriteFile(guidelines, []byte("junk\n<!-- lerd:begin -->\nstuff\n<!-- lerd:end -->\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !ProjectHasLerdSkills(dir2) {
		t.Errorf("guidelines with lerd marker should signal opt-in")
	}
}

func TestWriteProjectAISkills_writesAllArtefacts(t *testing.T) {
	dir := t.TempDir()
	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("WriteProjectAISkills: %v", err)
	}

	want := []string{
		".mcp.json",
		".cursor/mcp.json",
		".junie/mcp/mcp.json",
		".gemini/settings.json",
		".vscode/mcp.json",
		".claude/skills/lerd/SKILL.md",
		".cursor/rules/lerd.mdc",
		".junie/guidelines.md",
		"GEMINI.md",
		"AGENTS.md",
		".github/copilot-instructions.md",
	}
	for _, rel := range want {
		info, err := os.Stat(filepath.Join(dir, rel))
		if err != nil {
			t.Errorf("missing %s: %v", rel, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("%s is empty", rel)
		}
	}
	// Codex MCP is global-only: no project config file should be written.
	if _, err := os.Stat(filepath.Join(dir, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Errorf("expected no project .codex/config.toml (Codex is global-only), err=%v", err)
	}
	// Windsurf is global-only and .ai/ belongs to Laravel Boost: lerd must never
	// write a project .ai/mcp/mcp.json.
	if _, err := os.Stat(filepath.Join(dir, ".ai", "mcp", "mcp.json")); !os.IsNotExist(err) {
		t.Errorf("expected no project .ai/mcp/mcp.json (Windsurf is global-only), err=%v", err)
	}
	if !ProjectHasLerdSkills(dir) {
		t.Errorf("ProjectHasLerdSkills should return true after WriteProjectAISkills")
	}
}

// A plugin's skill lands beside lerd's own as lerd-<plugin>, and goes with it.
func TestWriteProjectAISkills_writesAndRemovesPluginSkills(t *testing.T) {
	isolatePlugins(t)
	if err := plugins.Scaffold("hello", filepath.Join(plugins.Dir(), "hello")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("WriteProjectAISkills: %v", err)
	}
	skill := filepath.Join(dir, ".claude", "skills", "lerd-hello", "SKILL.md")
	data, err := os.ReadFile(skill)
	if err != nil || !strings.Contains(string(data), "hello_greet") {
		t.Fatalf("plugin skill not written: %v %q", err, data)
	}
	if err := RemoveProjectAISkills(dir, false); err != nil {
		t.Fatalf("RemoveProjectAISkills: %v", err)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Errorf("plugin skill should be removed with lerd's, err=%v", err)
	}
}

// Eject runs after the plugin may be gone, so it cannot learn the skill to
// remove from the plugins installed now.
func TestRemoveProjectAISkills_removesTheSkillOfAPluginSinceRemoved(t *testing.T) {
	isolatePlugins(t)
	if err := plugins.Scaffold("hello", filepath.Join(plugins.Dir(), "hello")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("WriteProjectAISkills: %v", err)
	}
	if err := plugins.Remove("hello"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveProjectAISkills(dir, false); err != nil {
		t.Fatalf("RemoveProjectAISkills: %v", err)
	}
	skill := filepath.Join(dir, ".claude", "skills", "lerd-hello", "SKILL.md")
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Errorf("a removed plugin's skill must go on eject, err=%v", err)
	}
}

// A refresh drops the skill of a plugin removed since it was written, so the
// assistant is not told about tools that no longer exist.
func TestWriteProjectAISkills_dropsTheSkillOfAPluginSinceRemoved(t *testing.T) {
	isolatePlugins(t)
	if err := plugins.Scaffold("hello", filepath.Join(plugins.Dir(), "hello")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("WriteProjectAISkills: %v", err)
	}
	if err := plugins.Remove("hello"); err != nil {
		t.Fatal(err)
	}
	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("WriteProjectAISkills: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude", "skills", "lerd-hello")); !os.IsNotExist(err) {
		t.Errorf("a removed plugin's skill must go on refresh, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude", "skills", "lerd", "SKILL.md")); err != nil {
		t.Errorf("lerd's own skill must stay: %v", err)
	}
}

func TestWriteProjectAISkills_skipsUnchangedFiles(t *testing.T) {
	dir := t.TempDir()
	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("first call: %v", err)
	}

	skill := filepath.Join(dir, ".claude", "skills", "lerd", "SKILL.md")
	rules := filepath.Join(dir, ".cursor", "rules", "lerd.mdc")

	oldSkillMtime := mtimeOrFail(t, skill)
	oldRulesMtime := mtimeOrFail(t, rules)

	time.Sleep(10 * time.Millisecond)

	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("second call: %v", err)
	}

	if got := mtimeOrFail(t, skill); !got.Equal(oldSkillMtime) {
		t.Errorf("SKILL.md was rewritten despite unchanged content (mtime changed from %v to %v)", oldSkillMtime, got)
	}
	if got := mtimeOrFail(t, rules); !got.Equal(oldRulesMtime) {
		t.Errorf("lerd.mdc was rewritten despite unchanged content (mtime changed from %v to %v)", oldRulesMtime, got)
	}
}

func TestWriteProjectAISkills_rewritesWhenContentChanges(t *testing.T) {
	dir := t.TempDir()
	skill := filepath.Join(dir, ".claude", "skills", "lerd", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(skill, []byte("stale content, older schema"), 0644); err != nil {
		t.Fatalf("write stale: %v", err)
	}

	if err := WriteProjectAISkills(dir, false); err != nil {
		t.Fatalf("refresh: %v", err)
	}

	got, err := os.ReadFile(skill)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != renderClaudeSkill() {
		t.Errorf("stale SKILL.md was not refreshed")
	}
}

func mtimeOrFail(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.ModTime()
}

func TestRemoveMCPServerEntry_missingFileIsNoop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	changed, err := removeServerJSON(path, "mcpServers", "lerd")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if changed {
		t.Errorf("missing file should not report changed=true")
	}
}

func TestRemoveMCPServerEntry_missingEntryIsNoop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	_ = os.WriteFile(path, []byte(`{"mcpServers":{"other":{"command":"x"}}}`), 0644)

	changed, err := removeServerJSON(path, "mcpServers", "lerd")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if changed {
		t.Errorf("missing entry should not report changed=true")
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"other"`) {
		t.Errorf("other entry was lost: %s", data)
	}
}

func TestRemoveMCPServerEntry_preservesOtherEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	_ = os.WriteFile(path, []byte(`{"mcpServers":{"lerd":{"command":"lerd"},"other":{"command":"x"}}}`), 0644)

	changed, err := removeServerJSON(path, "mcpServers", "lerd")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true")
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), `"lerd"`) {
		t.Errorf("lerd entry should be gone: %s", data)
	}
	if !strings.Contains(string(data), `"other"`) {
		t.Errorf("other entry was dropped: %s", data)
	}
}

func TestRemoveMCPServerEntry_deletesFileWhenEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	_ = os.WriteFile(path, []byte(`{"mcpServers":{"lerd":{"command":"lerd"}}}`), 0644)

	changed, err := removeServerJSON(path, "mcpServers", "lerd")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file should be removed when empty, got err=%v", err)
	}
}

func TestStripJunieLerdSection_removesDelimitedBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "guidelines.md")
	content := "# Project guidelines\n\nsomething custom\n\n<!-- lerd:begin -->\nlerd stuff\n<!-- lerd:end -->\n"
	_ = os.WriteFile(path, []byte(content), 0644)

	changed, err := stripSentinelSection(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true")
	}
	got, _ := os.ReadFile(path)
	if strings.Contains(string(got), "lerd:begin") || strings.Contains(string(got), "lerd stuff") {
		t.Errorf("lerd block should be gone:\n%s", got)
	}
	if !strings.Contains(string(got), "something custom") {
		t.Errorf("user content was lost:\n%s", got)
	}
}

func TestStripJunieLerdSection_deletesFileWhenOnlyLerdBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "guidelines.md")
	content := "<!-- lerd:begin -->\nlerd stuff\n<!-- lerd:end -->\n"
	_ = os.WriteFile(path, []byte(content), 0644)

	changed, err := stripSentinelSection(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file should be removed when only lerd block present, got err=%v", err)
	}
}

func TestStripJunieLerdSection_missingFileIsNoop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "guidelines.md")
	changed, err := stripSentinelSection(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if changed {
		t.Errorf("missing file should not report changed=true")
	}
}

func TestRemoveGlobalAISkills_roundTripWithWrite(t *testing.T) {
	home := t.TempDir()
	if err := WriteGlobalAISkills(home, false); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := RemoveGlobalAISkills(home, false); err != nil {
		t.Fatalf("remove: %v", err)
	}
	for _, rel := range []string{
		".claude/skills/lerd/SKILL.md",
		".cursor/rules/lerd.mdc",
		".junie/guidelines.md",
	} {
		if _, err := os.Stat(filepath.Join(home, rel)); !os.IsNotExist(err) {
			t.Errorf("%s should be removed, err=%v", rel, err)
		}
	}
}

func TestRemoveProjectAISkills_roundTripWithWrite(t *testing.T) {
	abs := t.TempDir()
	if err := WriteProjectAISkills(abs, false); err != nil {
		t.Fatalf("write: %v", err)
	}
	if ProjectHasLerdSkills(abs) == false {
		t.Fatal("precondition: write should have produced markers")
	}
	if err := RemoveProjectAISkills(abs, false); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if ProjectHasLerdSkills(abs) {
		t.Errorf("ProjectHasLerdSkills should be false after remove")
	}
	for _, rel := range []string{
		".claude/skills/lerd/SKILL.md",
		".cursor/rules/lerd.mdc",
		".mcp.json",
		".cursor/mcp.json",
		".ai/mcp/mcp.json",
		".junie/mcp/mcp.json",
		".junie/guidelines.md",
		".gemini/settings.json",
		".vscode/mcp.json",
		"GEMINI.md",
		"AGENTS.md",
		".github/copilot-instructions.md",
	} {
		if _, err := os.Stat(filepath.Join(abs, rel)); !os.IsNotExist(err) {
			t.Errorf("%s should be removed, err=%v", rel, err)
		}
	}
}

func TestRunMCPEject_roundTripWithInject(t *testing.T) {
	dir := t.TempDir()
	if err := runMCPInject(dir); err != nil {
		t.Fatalf("inject: %v", err)
	}
	if !ProjectHasLerdSkills(dir) {
		t.Fatal("precondition: inject should have produced markers")
	}
	if err := runMCPEject(dir); err != nil {
		t.Fatalf("eject: %v", err)
	}
	if ProjectHasLerdSkills(dir) {
		t.Errorf("ProjectHasLerdSkills should be false after eject")
	}
	if _, err := os.Stat(filepath.Join(dir, ".mcp.json")); !os.IsNotExist(err) {
		t.Errorf(".mcp.json should be gone after eject, err=%v", err)
	}
}

func TestRemoveProjectAISkills_preservesUnrelatedMCPEntries(t *testing.T) {
	abs := t.TempDir()
	_ = os.WriteFile(filepath.Join(abs, ".mcp.json"),
		[]byte(`{"mcpServers":{"lerd":{"command":"lerd"},"other":{"command":"x"}}}`), 0644)

	if err := RemoveProjectAISkills(abs, false); err != nil {
		t.Fatalf("remove: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(abs, ".mcp.json"))
	if err != nil {
		t.Fatalf("file should be preserved when other entries remain: %v", err)
	}
	if strings.Contains(string(data), `"lerd"`) {
		t.Errorf("lerd should be gone: %s", data)
	}
	if !strings.Contains(string(data), `"other"`) {
		t.Errorf("other should be preserved: %s", data)
	}
}

func TestIsLerdBuiltImage_matchers(t *testing.T) {
	tests := []struct {
		ref  string
		want bool
	}{
		{"lerd-php84-fpm:local", true},
		{"lerd-php83-fpm:local", true},
		{"lerd-custom-my-app:local", true},
		{"lerd-dnsmasq:local", true},
		// What podman actually prints for a local build, which is the only
		// spelling the purge ever sees.
		{"localhost/lerd-php85-fpm:local", true},
		{"localhost/lerd-custom-my-app:local", true},
		{"localhost/lerd-dnsmasq:local", true},
		// Pulled, not built here: the base image lerd's own FPM image is built
		// from is not lerd's to delete.
		{"ghcr.io/lerd-env/lerd-php85-fpm-base:2f38fdd78a9f", false},
		{"docker.io/library/mysql:8.0", false},
		{"docker.io/dunglas/frankenphp:php8.4-alpine", false},
		{"lerd-nginx:alpine", false},
		{"some-other:tag", false},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			if got := isLerdBuiltImage(tt.ref); got != tt.want {
				t.Errorf("isLerdBuiltImage(%q) = %v, want %v", tt.ref, got, tt.want)
			}
		})
	}
}

// TestLerdReference_underSizeCeiling guards against accidental re-bloat of the
// single canonical reference. It ships into every registered project and
// globally for every client, so drift upward gets expensive fast. Raise the
// ceiling only when adding content that justifies the bytes. Unifying the three
// former per-client constants onto this one leaner reference dropped the prior
// 57000-byte SKILL.md ceiling to 26000; bumped to this for the `workspace` tool
// group and for the package-manager, worker-state and preset-metadata rules an
// assistant was previously getting wrong, then 28500 → 28700 for the `diag`
// `doctor_fix` action, then 28700 → 29400 for the runtime `ini_*` php.ini
// actions and the shared-vs-per-version guidance, then 29400 → 29700 for the
// fnm/nvm version-manager choice (`node.manager`), then 29700 → 30300 for the
// db `import` provider-dump handling and the `php_list` base-image update flag,
// then 30300 → 30800 for the worktree `wait` action and the readiness rule it
// exists to replace: an assistant that guesses from the tree's contents races
// the watcher's installer, and no amount of probing files can tell it apart,
// then 30800 → 31000 for the reverse-proxy public share, so the sharing rule
// names every route rather than reading as though only tunnels exist, then
// 31000 → 31300 for the snapshot a data wipe now takes first: without it an
// assistant hands back the renamed data dir as the recovery path, which after
// a version change is a directory nothing installed can read, then 31300 →
// 33200 for the env contract, which is what stops an assistant hand-editing a
// settings.php or reading Laravel's key names on a project that declares none,
// plus sqlite as a wiring rather than a service, and the doctor fixes that run
// on the host rather than in the container, then 33200 → 33450 for the nginx
// `scope`: a site has two override files and an assistant that does not know
// the location one writes fastcgi_param into the file nginx ignores, then
// 33450 → 33650 for the worker options an assistant reads off the framework
// definition, which replace the three queue arguments the tool used to name
// itself and cover every worker a definition makes tunable, then 33650 → 34100
// for the image download an assistant has to relay and confirm rather than
// start on someone else's connection, then 34100 → 34800 for scheduled
// snapshots: an assistant that cannot see the schedule offers a snapshot as a
// rollback point without knowing retention is about to drop it, and cannot tell
// the user how to keep the one they care about. The two lines were written
// tight and the action list carries the rest, then 34800 → 34950 for the
// schedule's selection mode, which decides whether an unlisted site is covered
// or ignored: without it an assistant reads an opt-in policy's empty covered
// list as a broken schedule and tells the user to fix what is working, and
// 34950 → 35000 for the line saying the schedule's own switch overrides a
// site that opted in, which is the difference between "off" and "mostly off".
func TestLerdReference_underSizeCeiling(t *testing.T) {
	// Raised for 1.35.0, which adds the native runtime and the registry
	// backups to the surface an assistant has to know about. Around 800 bytes
	// of existing prose was compressed first, which is what the message below
	// asks for before the number moves.
	//
	// 35500 → 36500 for the refusals this release introduces, which an
	// assistant meets rather than reads about: every db action refuses on a
	// sqlite project, which is the state a fresh Laravel clone is in; a version
	// pin is refused by the floor composer recorded when it installed, not only
	// by what composer.json declares; and a key .lerd.local.yaml owns cannot be
	// set from here at all. Each one looks like a broken tool if it arrives
	// unexplained. The site_doctor entry was compressed first.
	//
	// 36500 → 36850 for browser logs: the loop that reads a page's own
	// JavaScript errors, and that an empty result means nothing while it is off,
	// then 36850 → 37000 for the presets that add a frontend library's events,
	// then 37000 → 37450 for the request tool, which reads one request's lenses
	// by the id its recent row carries, then 37450 → 37600 for dumps_buffer,
	// which makes room when a request left the buffer before it was read.
	//
	// 37600 → 38150 for what 1.37 leaves an assistant to misread: secrets an
	// env_provider keeps out of .env on purpose, a sleeping service that wakes
	// on its own, and front_controller in place of a hand-written override.
	//
	// 38150 → 38300 for fastcgi_params, which keeps a framework-wide param in
	// its definition rather than in a per-site location override.
	const ceiling = 41650 // 38300 → 38750 for the plugin tool and its guide, → 39000 for lerd lsp, → 39400 for service external and use, → 39800 for runtime lang_*, → 40250 for runtime updates and update, → 40450 for trust_host_ca, → 40900 for instances, their db, workers and site list, → 41450 for instance_add, instance_remove and reading one's doctor and timing, → 41650 for project_add and project_remove
	if got := len(lerdReference); got > ceiling {
		t.Errorf("lerd-reference.md is %d bytes, ceiling is %d — trim before raising", got, ceiling)
	}
}

func TestSkillDescription_mentionsWorktrees(t *testing.T) {
	if !strings.Contains(skillDescription, "worktree") {
		t.Error("skill description should name worktrees so worktree requests load the skill")
	}
}

func TestSkillDescription_mentionsBrowserErrors(t *testing.T) {
	for name, d := range map[string]string{"skill": skillDescription, "cursor": cursorDescription} {
		if !strings.Contains(d, "JavaScript errors") || !strings.Contains(d, "console warnings") {
			t.Errorf("%s description should name JavaScript errors and console warnings so a broken page loads the skill", name)
		}
	}
}

func TestGlobalAISkills_followClaudeConfigDir(t *testing.T) {
	home := t.TempDir()
	profile := filepath.Join(home, ".claude-work")
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	skill := filepath.Join(profile, "skills", "lerd", "SKILL.md")

	if err := WriteGlobalAISkills(home, false); err != nil {
		t.Fatalf("WriteGlobalAISkills: %v", err)
	}
	if _, err := os.Stat(skill); err != nil {
		t.Fatalf("skill not written under CLAUDE_CONFIG_DIR: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Errorf("~/.claude was written although CLAUDE_CONFIG_DIR is set (err=%v)", err)
	}
	if !MCPGlobalConfigured(home) {
		t.Error("MCPGlobalConfigured misses the skill under CLAUDE_CONFIG_DIR")
	}

	if err := RemoveGlobalAISkills(home, false); err != nil {
		t.Fatalf("RemoveGlobalAISkills: %v", err)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Errorf("skill under CLAUDE_CONFIG_DIR not removed (err=%v)", err)
	}
}

// TestRenderClaudeSkill_frontmatterIsValidYAML guards against unquoted colons
// such as "MCP tools: run", which make strict YAML readers reject the skill.
func TestRenderClaudeSkill_frontmatterIsValidYAML(t *testing.T) {
	skill := renderClaudeSkill()
	rest, ok := strings.CutPrefix(skill, "---\n")
	if !ok {
		t.Fatal("SKILL.md does not start with frontmatter")
	}
	end := strings.Index(rest, "\n---")
	if end < 0 {
		t.Fatal("frontmatter is never closed")
	}
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(rest[:end]), &meta); err != nil {
		t.Fatalf("frontmatter is not valid YAML: %v", err)
	}
	if meta.Name != "lerd" {
		t.Errorf("frontmatter name is %q, want lerd", meta.Name)
	}
	if meta.Description != skillDescription {
		t.Errorf("quoted description does not round-trip the text")
	}
}

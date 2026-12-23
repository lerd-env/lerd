package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/plugins"
)

// jsonEqual reports whether a and b serialise to the same canonical JSON. Go
// sorts map keys on marshal, so this compares structure and values regardless of
// key order or the Go-side slice type ([]string vs the []any a decode produces).
func jsonEqual(a, b any) bool {
	ab, err1 := json.Marshal(a)
	bb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ab, bb)
}

// mcpFormat selects how a client's MCP server config file is written.
type mcpFormat int

const (
	fmtJSONMcpServers mcpFormat = iota // {"mcpServers": {...}} — Claude, Cursor, Junie, Windsurf, Gemini
	fmtJSONServers                     // {"servers": {...}} with "type":"stdio" — VS Code / Copilot
	fmtTOMLCodex                       // [mcp_servers.lerd] in ~/.codex/config.toml
	fmtJSONOpenCode                    // {"mcp": {...}} with "type":"local" — OpenCode
)

// ctxFormat selects how a client's context/instructions doc is written.
type ctxFormat int

const (
	ctxOverwrite ctxFormat = iota // lerd owns the whole file (SKILL.md)
	ctxSentinel                   // the user's file, holding a lerd block between sentinel comments
)

// ctxFile is one doc a client loads. Project and Global are relative to the
// project root and $HOME, "" when not used at that scope. Content is lazy, so a
// plugin's skill is read only when it is written.
type ctxFile struct {
	Project string
	Global  string
	Format  ctxFormat
	Plugin  string // the plugin a skill belongs to, recorded when it is written
	Content func() string
}

// aiClient is one supported AI coding assistant and where lerd registers with it.
type aiClient struct {
	Name         string    // identifier, used only in log lines
	ProjectMCP   string    // MCP config path rel to project root; "" = no project scope (Codex)
	GlobalMCP    string    // MCP config path rel to $HOME; "" = none (Claude uses CLI)
	MCPFormat    mcpFormat // how the MCP config file is encoded
	ServerKey    string    // top-level JSON key: "mcpServers" or "servers"
	NeedsType    bool      // inject "type":"stdio" into the entry (VS Code only)
	GlobalViaCLI bool      // register global scope via `claude mcp add` instead of a file
	Contexts     []ctxFile // context/instructions docs this client loads
	SkillsDir    string    // where the client loads skills from, rel to project root and $HOME; "" = no skills
	Replaces     []ctxFile // always-loaded docs an older lerd put the guide in; refresh moves them to the skill, eject removes them
	WindowsDir   string    // folder in a Windows profile that means the client is installed there
	WindowsMCP   string    // GlobalMCP in a Windows profile when it differs
}

// clientContexts is the client's own docs plus, for a client that loads skills,
// one lerd-<plugin>/SKILL.md per installed plugin that ships a skill.
func clientContexts(c aiClient) []ctxFile {
	if c.SkillsDir == "" {
		return c.Contexts
	}
	out := append([]ctxFile(nil), c.Contexts...)
	list, _ := plugins.Load()
	for _, p := range list {
		if p.MCP == nil || p.MCP.Skill == "" {
			continue
		}
		path := filepath.Join(c.SkillsDir, "lerd-"+p.Name, "SKILL.md")
		skill := filepath.Join(p.Dir, p.MCP.Skill)
		out = append(out, ctxFile{
			Project: path,
			Global:  path,
			Format:  ctxOverwrite,
			Plugin:  p.Name,
			Content: func() string {
				data, _ := os.ReadFile(skill)
				return string(data)
			},
		})
	}
	return out
}

// staleSkillContexts is the skill of every plugin lerd wrote one for that is
// no longer installed, so eject and refresh can still find it. Nil when the
// installed plugins cannot be read, so a read error never removes a skill.
func staleSkillContexts(c aiClient) []ctxFile {
	if c.SkillsDir == "" {
		return nil
	}
	list, err := plugins.Load()
	if err != nil {
		return nil
	}
	installed := map[string]bool{}
	for _, p := range list {
		installed[p.Name] = true
	}
	var out []ctxFile
	for _, name := range writtenPluginSkills() {
		if installed[name] {
			continue
		}
		path := filepath.Join(c.SkillsDir, "lerd-"+name, "SKILL.md")
		out = append(out, ctxFile{Project: path, Global: path, Format: ctxOverwrite, Plugin: name})
	}
	return out
}

// removableContexts is everything eject removes for a client: what lerd
// writes now, the skills of plugins removed since, and docs it used to write.
func removableContexts(c aiClient) []ctxFile {
	out := append(clientContexts(c), staleSkillContexts(c)...)
	return append(out, c.Replaces...)
}

// lerdSkill is lerd's skill and the plugin guide beside it, in a client's
// project and user skills folders; "" leaves that scope out.
func lerdSkill(projectDir, globalDir string) []ctxFile {
	at := func(dir, name string) string {
		if dir == "" {
			return ""
		}
		return filepath.Join(dir, "lerd", name)
	}
	return []ctxFile{{
		Project: at(projectDir, "SKILL.md"),
		Global:  at(globalDir, "SKILL.md"),
		Format:  ctxOverwrite,
		Content: renderSkill,
	}, {
		// A topic guide beside the skill, so plugin authoring loads only when needed.
		Project: at(projectDir, "plugins.md"),
		Global:  at(globalDir, "plugins.md"),
		Format:  ctxOverwrite,
		Content: func() string { return plugins.Guide },
	}}
}

// oldGuide is a doc an older lerd wrote the whole guide into, which every
// client loaded at startup whether lerd was needed or not.
func oldGuide(project, global string, format ctxFormat) ctxFile {
	return ctxFile{Project: project, Global: global, Format: format}
}

// pluginSkillsFile records every plugin lerd has written a skill for. A
// plugin's skill outlives the plugin in each project it was written to, and
// only this record can name it once the plugin is gone.
func pluginSkillsFile() string { return filepath.Join(config.DataDir(), "plugin-skills.json") }

func writtenPluginSkills() []string {
	var names []string
	if data, err := os.ReadFile(pluginSkillsFile()); err == nil {
		_ = json.Unmarshal(data, &names)
	}
	return names
}

func recordPluginSkill(name string) error {
	names := writtenPluginSkills()
	for _, n := range names {
		if n == name {
			return nil
		}
	}
	data, err := json.Marshal(append(names, name))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(pluginSkillsFile()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(pluginSkillsFile(), data, 0o644)
}

// Skills folders, relative to a project root and to $HOME alike.
var (
	claudeSkills = filepath.Join(".claude", "skills")
	cursorSkills = filepath.Join(".cursor", "skills")
	junieSkills  = filepath.Join(".junie", "skills")
	agentsSkills = filepath.Join(".agents", "skills") // Codex, Gemini, VS Code, Antigravity, OpenCode
)

// aiClients is the single source of truth for every assistant lerd integrates
// with. Adding a client is a table entry, not new write/remove code. Claude
// global MCP is the one file-write exception: ~/.claude.json holds all Claude
// user state with an undocumented schema, so we register via the idempotent
// `claude mcp add` CLI rather than risk corrupting it.
var aiClients = []aiClient{
	{
		Name:       "claude",
		ProjectMCP: ".mcp.json",
		// Global registration is handled via the Claude CLI, not a file.
		MCPFormat:    fmtJSONMcpServers,
		ServerKey:    "mcpServers",
		GlobalViaCLI: true,
		SkillsDir:    claudeSkills,
		WindowsDir:   ".claude",
		Contexts:     lerdSkill(claudeSkills, claudeSkills),
	},
	{
		Name:       "cursor",
		ProjectMCP: filepath.Join(".cursor", "mcp.json"),
		GlobalMCP:  filepath.Join(".cursor", "mcp.json"),
		MCPFormat:  fmtJSONMcpServers,
		ServerKey:  "mcpServers",
		SkillsDir:  cursorSkills,
		WindowsDir: ".cursor",
		Contexts:   lerdSkill(cursorSkills, cursorSkills),
		Replaces: []ctxFile{oldGuide(
			filepath.Join(".cursor", "rules", "lerd.mdc"),
			filepath.Join(".cursor", "rules", "lerd.mdc"), ctxOverwrite)},
	},
	{
		Name:       "junie",
		ProjectMCP: filepath.Join(".junie", "mcp", "mcp.json"),
		GlobalMCP:  filepath.Join(".junie", "mcp", "mcp.json"),
		MCPFormat:  fmtJSONMcpServers,
		ServerKey:  "mcpServers",
		SkillsDir:  junieSkills,
		WindowsDir: ".junie",
		Contexts:   lerdSkill(junieSkills, junieSkills),
		Replaces: []ctxFile{oldGuide(
			filepath.Join(".junie", "guidelines.md"),
			filepath.Join(".junie", "guidelines.md"), ctxSentinel)},
	},
	{
		Name: "windsurf",
		// Windsurf reads a single user-level config and has no project-scoped MCP
		// file, so register globally only. The old .ai/mcp/mcp.json path was never
		// Windsurf's — that directory belongs to Laravel Boost — so lerd no longer
		// writes it; legacySharedAIMCP sweeps up any entry an older lerd left there.
		GlobalMCP:  filepath.Join(".codeium", "windsurf", "mcp_config.json"),
		MCPFormat:  fmtJSONMcpServers,
		ServerKey:  "mcpServers",
		WindowsDir: filepath.Join(".codeium", "windsurf"),
	},
	{
		Name: "codex",
		// Codex has no project-scope MCP config; only ~/.codex/config.toml.
		GlobalMCP:  filepath.Join(".codex", "config.toml"),
		MCPFormat:  fmtTOMLCodex,
		SkillsDir:  agentsSkills,
		WindowsDir: ".codex",
		Contexts:   lerdSkill(agentsSkills, agentsSkills),
		Replaces: []ctxFile{oldGuide(
			"AGENTS.md", filepath.Join(".codex", "AGENTS.md"), ctxSentinel)},
	},
	{
		Name:       "gemini",
		ProjectMCP: filepath.Join(".gemini", "settings.json"),
		GlobalMCP:  filepath.Join(".gemini", "settings.json"),
		MCPFormat:  fmtJSONMcpServers,
		ServerKey:  "mcpServers",
		// Gemini reads .agents/skills too, so it shares Codex's copy rather
		// than listing the same skill twice from .gemini/skills.
		SkillsDir:  agentsSkills,
		WindowsDir: ".gemini",
		Contexts:   lerdSkill(agentsSkills, agentsSkills),
		Replaces: []ctxFile{oldGuide(
			"GEMINI.md", filepath.Join(".gemini", "GEMINI.md"), ctxSentinel)},
	},
	{
		Name:       "copilot",
		ProjectMCP: filepath.Join(".vscode", "mcp.json"),
		GlobalMCP:  filepath.Join(".config", "Code", "User", "mcp.json"),
		MCPFormat:  fmtJSONServers,
		ServerKey:  "servers",
		NeedsType:  true,
		WindowsDir: filepath.Join("AppData", "Roaming", "Code"),
		WindowsMCP: filepath.Join("AppData", "Roaming", "Code", "User", "mcp.json"),
		// VS Code finds skills in .agents/skills; lerd sets it up per project only.
		Contexts: lerdSkill(agentsSkills, ""),
		Replaces: []ctxFile{oldGuide(
			filepath.Join(".github", "copilot-instructions.md"), "", ctxSentinel)},
	},
	{
		Name: "antigravity",
		// Antigravity reads only the HOME-level MCP config; its project scope is
		// a known no-op, so register globally only. Its project skills are the
		// .agents/skills copy Codex and Gemini write; its user ones live apart.
		GlobalMCP:  filepath.Join(".gemini", "config", "mcp_config.json"),
		MCPFormat:  fmtJSONMcpServers,
		ServerKey:  "mcpServers",
		WindowsDir: filepath.Join(".gemini", "config"),
		Contexts:   lerdSkill("", filepath.Join(".gemini", "config", "skills")),
		// It read the guide from Gemini's file, so it moves along with Gemini.
		Replaces: []ctxFile{oldGuide("", filepath.Join(".gemini", "GEMINI.md"), ctxSentinel)},
	},
	{
		Name:       "opencode",
		ProjectMCP: "opencode.json",
		GlobalMCP:  filepath.Join(".config", "opencode", "opencode.json"),
		MCPFormat:  fmtJSONOpenCode,
		ServerKey:  "mcp",
		WindowsDir: filepath.Join(".config", "opencode"),
		// OpenCode reads project skills from .agents/skills, which the codex
		// entry already writes; only its own user folder is unclaimed.
		Contexts: lerdSkill("", filepath.Join(".config", "opencode", "skills")),
		Replaces: []ctxFile{oldGuide(
			"", filepath.Join(".config", "opencode", "AGENTS.md"), ctxSentinel)},
	},
}

// resolveClientConfigPath answers where a client's config actually lives. Only
// OpenCode needs the indirection: it reads opencode.json and opencode.jsonc
// alike, and its own docs say to keep one format per directory, so writing a
// sibling .json next to an existing .jsonc leaves two configs where the entry
// may never be read while the command reports success.
func resolveClientConfigPath(path string) string {
	if filepath.Base(path) != "opencode.json" {
		return path
	}
	jsonc := path + "c"
	if _, err := os.Stat(jsonc); err == nil {
		return jsonc
	}
	return path
}

// stripJSONComments removes // and /* */ comments so a .jsonc config parses.
// Strings are tracked so a // inside a value survives. The rewrite emits plain
// JSON, so a comment in the file is not preserved.
func stripJSONComments(data []byte) []byte {
	out := make([]byte, 0, len(data))
	inString, escaped := false, false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			out = append(out, c)
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i < len(data) && data[i] != '\n' {
				i++
			}
			if i < len(data) {
				out = append(out, '\n')
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			i += 2
			for i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/') {
				i++
			}
			i++
		default:
			out = append(out, c)
		}
	}
	return out
}

// lerdJSONEntry builds the JSON MCP server entry. The entry is identical at
// every scope and carries no machine-specific data: the server resolves the
// site from the directory the assistant is opened in (cwd) at runtime. Project
// entries deliberately omit LERD_SITE_PATH so a committed .mcp.json / .ai config
// stays portable across every teammate's checkout.
func lerdJSONEntry(c aiClient, command string) map[string]any {
	// OpenCode folds the whole invocation into one array, names the transport
	// "local" rather than "stdio", and wants the entry enabled explicitly.
	if c.MCPFormat == fmtJSONOpenCode {
		return map[string]any{
			"type":    "local",
			"command": []string{command, "mcp"},
			"enabled": true,
		}
	}
	entry := map[string]any{"command": command, "args": []string{"mcp"}}
	if c.NeedsType {
		entry["type"] = "stdio"
	}
	return entry
}

// writeClientMCP writes/merges the lerd MCP entry into a client's config file,
// creating parent directories as needed.
func writeClientMCP(path string, c aiClient) error {
	return writeClientMCPCommand(path, c, "lerd")
}

// writeClientMCPCommand is writeClientMCP for an entry that runs command, which
// a Windows client needs to be lerd.exe.
func writeClientMCPCommand(path string, c aiClient, command string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
	}
	if c.MCPFormat == fmtTOMLCodex {
		return mergeCodexTOMLCommand(path, command)
	}
	return mergeServerJSON(resolveClientConfigPath(path), c.ServerKey, lerdJSONEntry(c, command))
}

// writeClientContext writes a skill file.
func writeClientContext(path string, cx ctxFile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
	}
	if cx.Plugin != "" {
		if err := recordPluginSkill(cx.Plugin); err != nil {
			return fmt.Errorf("recording the %s skill: %w", cx.Plugin, err)
		}
	}
	return writeIfChanged(path, []byte(cx.Content()))
}

// mcpConfigHasLerd reports whether a client's JSON MCP config already registers
// lerd. Used by the refresh path to update only configs the user opted into,
// rather than expanding their footprint with new client files on every update.
func mcpConfigHasLerd(path string, c aiClient) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	cfg := map[string]any{}
	if json.Unmarshal(data, &cfg) != nil {
		return false
	}
	servers, _ := cfg[c.ServerKey].(map[string]any)
	_, ok := servers["lerd"]
	return ok
}

// contextAlreadyPresent reports whether a client's context doc already carries
// lerd content: an overwrite-owned file simply exists; a sentinel-shared file
// (guidelines.md, AGENTS.md, …) must contain the lerd block, so a user's own
// unrelated AGENTS.md is not adopted on refresh.
func contextAlreadyPresent(path string, cx ctxFile) bool {
	if cx.Format == ctxSentinel {
		data, err := os.ReadFile(path)
		return err == nil && strings.Contains(string(data), "<!-- lerd:begin -->")
	}
	_, err := os.Stat(path)
	return err == nil
}

// legacySharedAIMCP is the .ai/mcp/mcp.json path (relative to a project root or
// $HOME) that an older lerd wrote as "Windsurf" config. Windsurf never read it
// and it collides with Laravel Boost's .ai/ directory, so lerd no longer writes
// it and sweeps up any stray lerd entry left behind.
var legacySharedAIMCP = filepath.Join(".ai", "mcp", "mcp.json")

// sweepLegacySharedAIMCP strips the lerd entry from dir/.ai/mcp/mcp.json,
// preserving any other MCP servers (e.g. laravel-boost) and removing the file
// plus its now-empty parents when lerd was the only entry. Missing file is a
// no-op. Returns whether anything changed.
func sweepLegacySharedAIMCP(dir string) bool {
	path := filepath.Join(dir, legacySharedAIMCP)
	changed, err := removeServerJSON(path, "mcpServers", "lerd")
	if err != nil || !changed {
		return false
	}
	// removeServerJSON deletes the file when lerd was the only server; clear the
	// empty .ai/mcp and .ai directories too so nothing dangles in the repo.
	if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
		_ = os.Remove(filepath.Dir(path))
		_ = os.Remove(filepath.Dir(filepath.Dir(path)))
	}
	return true
}

// removeClientMCP drops the lerd entry from a client's MCP config file.
func removeClientMCP(path string, c aiClient) (bool, error) {
	if c.MCPFormat == fmtTOMLCodex {
		return removeCodexTOML(path)
	}
	return removeServerJSON(resolveClientConfigPath(path), c.ServerKey, "lerd")
}

// removeClientContext removes the lerd context doc: sentinel files keep user
// content, overwrite files are deleted outright (with empty-parent cleanup).
func removeClientContext(path string, cx ctxFile) (bool, error) {
	if cx.Format == ctxSentinel {
		return stripSentinelSection(path)
	}
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	_ = os.Remove(filepath.Dir(path))
	return true, nil
}

// mergeServerJSON reads an existing JSON config (if present), upserts the "lerd"
// key under serverKey, and writes it back indented. Unrelated servers and any
// other top-level keys are preserved.
func mergeServerJSON(path, serverKey string, entry map[string]any) error {
	cfg := map[string]any{}
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		if err := json.Unmarshal(stripJSONComments(data), &cfg); err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}
	}
	servers, _ := cfg[serverKey].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	// Leave a file that already carries an equivalent lerd entry untouched, so a
	// committed, hand-formatted config isn't reindented on every install/update.
	if existing, ok := servers["lerd"]; ok && jsonEqual(existing, entry) {
		return nil
	}
	servers["lerd"] = entry
	cfg[serverKey] = servers

	data, err := json.MarshalIndent(cfg, "", "    ")
	if err != nil {
		return fmt.Errorf("marshalling %s: %w", path, err)
	}
	return os.WriteFile(path, append(data, '\n'), 0644)
}

// removeServerJSON drops the named server from serverKey in a shared JSON config.
// Returns (changed, err). Missing file/entry is a no-op; an emptied file is
// deleted entirely.
func removeServerJSON(path, serverKey, name string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	cfg := map[string]any{}
	if len(data) > 0 {
		if err := json.Unmarshal(stripJSONComments(data), &cfg); err != nil {
			return false, fmt.Errorf("parsing %s: %w", path, err)
		}
	}
	servers, _ := cfg[serverKey].(map[string]any)
	if _, exists := servers[name]; !exists {
		return false, nil
	}
	delete(servers, name)
	if len(servers) == 0 {
		delete(cfg, serverKey)
	} else {
		cfg[serverKey] = servers
	}
	if len(cfg) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return true, err
		}
		return true, nil
	}
	out, err := json.MarshalIndent(cfg, "", "    ")
	if err != nil {
		return false, err
	}
	return true, os.WriteFile(path, append(out, '\n'), 0644)
}

// codexLerdHeader is the TOML table header for lerd's Codex MCP entry.
const codexLerdHeader = "[mcp_servers.lerd]"

// mergeCodexTOML appends the [mcp_servers.lerd] table to ~/.codex/config.toml if
// it isn't already present. It edits the file textually rather than round-tripping
// through a TOML decoder/encoder, because go-toml strips comments, reorders
// tables, and rewrites quote styles — destructive for a hand-maintained file lerd
// does not own. lerd's entry never changes, so once present it is left untouched.
func mergeCodexTOML(path string) error {
	return mergeCodexTOMLCommand(path, "lerd")
}

func mergeCodexTOMLCommand(path, command string) error {
	// strconv.Quote escapes as a TOML basic string does, so a Windows path survives.
	block := codexLerdHeader + "\ncommand = " + strconv.Quote(command) + "\nargs = [\"mcp\"]\n"

	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	existing := string(data)
	if strings.Contains(existing, codexLerdHeader) {
		return nil
	}

	out := block
	if strings.TrimSpace(existing) != "" {
		out = strings.TrimRight(existing, "\n") + "\n\n" + block
	}
	return writeIfChanged(path, []byte(out))
}

// removeCodexTOML strips the [mcp_servers.lerd] table (header through the line
// before the next table, or EOF) from config.toml, leaving every other table and
// any comments intact. Returns (changed, err). Missing file/entry is a no-op; an
// emptied file is deleted.
func removeCodexTOML(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	s := string(data)
	idx := strings.Index(s, codexLerdHeader)
	if idx == -1 {
		return false, nil
	}
	// Block ends at the next table header ("\n[") or EOF.
	rest := s[idx+len(codexLerdHeader):]
	end := len(s)
	if j := strings.Index(rest, "\n["); j != -1 {
		end = idx + len(codexLerdHeader) + j + 1 // position of the next '['
	}
	out := strings.TrimSpace(s[:idx] + s[end:])
	if out == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return true, err
		}
		return true, nil
	}
	return true, os.WriteFile(path, []byte(out+"\n"), 0644)
}

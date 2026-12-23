package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The always-loaded docs every client but Claude used to get the whole guide in.
var oldGuideDocs = []string{
	filepath.Join(".cursor", "rules", "lerd.mdc"),
	filepath.Join(".junie", "guidelines.md"),
	filepath.Join(".codex", "AGENTS.md"),
	filepath.Join(".gemini", "GEMINI.md"),
	filepath.Join(".config", "opencode", "AGENTS.md"),
}

const userNotes = "# my notes\n\nkeep me\n"
const oldLerdBlock = "<!-- lerd:begin -->\nold lerd guide\n<!-- lerd:end -->\n"

func seed(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertSkill(t *testing.T, dir string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, "lerd", "SKILL.md"))
	if err != nil {
		t.Errorf("no lerd skill in %s: %v", dir, err)
		return
	}
	if string(got) != renderSkill() {
		t.Errorf("%s/lerd/SKILL.md is not the lerd skill", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "lerd", "plugins.md")); err != nil {
		t.Errorf("no plugins.md beside the skill in %s: %v", dir, err)
	}
}

func TestWriteGlobalAISkills_installsASkillNotAStartupDoc(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home := t.TempDir()
	if err := WriteGlobalAISkills(home, false); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{
		filepath.Join(".claude", "skills"),
		filepath.Join(".cursor", "skills"),
		filepath.Join(".junie", "skills"),
		filepath.Join(".agents", "skills"),
		filepath.Join(".config", "opencode", "skills"),
		filepath.Join(".gemini", "config", "skills"),
	} {
		assertSkill(t, filepath.Join(home, dir))
	}
	for _, rel := range oldGuideDocs {
		if _, err := os.Stat(filepath.Join(home, rel)); !os.IsNotExist(err) {
			t.Errorf("%s was written; the guide belongs in a skill (err=%v)", rel, err)
		}
	}
}

func TestRefreshGlobalAISkills_movesTheOldGuideIntoASkill(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home := t.TempDir()
	agents := filepath.Join(home, ".codex", "AGENTS.md")
	seed(t, agents, userNotes+"\n"+oldLerdBlock)
	seed(t, filepath.Join(home, ".cursor", "rules", "lerd.mdc"), "old rule")

	if err := RefreshGlobalAISkills(home, false); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(agents)
	if err != nil {
		t.Fatalf("the user's own AGENTS.md went with the lerd block: %v", err)
	}
	if strings.Contains(string(got), "lerd:begin") || !strings.Contains(string(got), "keep me") {
		t.Errorf("AGENTS.md should keep only the user's text, got:\n%s", got)
	}
	assertSkill(t, filepath.Join(home, ".agents", "skills"))
	if _, err := os.Stat(filepath.Join(home, ".cursor", "rules", "lerd.mdc")); !os.IsNotExist(err) {
		t.Errorf("old Cursor rule still there (err=%v)", err)
	}
	assertSkill(t, filepath.Join(home, ".cursor", "skills"))
	// Refresh only follows what the user already had: Junie never had lerd.
	if _, err := os.Stat(filepath.Join(home, ".junie")); !os.IsNotExist(err) {
		t.Errorf("refresh set up Junie, which never had lerd (err=%v)", err)
	}
}

func TestRefreshGlobalAISkills_deletesADocThatHeldOnlyTheGuide(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home := t.TempDir()
	gemini := filepath.Join(home, ".gemini", "GEMINI.md")
	seed(t, gemini, oldLerdBlock)

	if err := RefreshGlobalAISkills(home, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(gemini); !os.IsNotExist(err) {
		t.Errorf("GEMINI.md held only lerd's block and should be gone (err=%v)", err)
	}
	assertSkill(t, filepath.Join(home, ".agents", "skills"))
}

func TestRefreshProjectAISkills_movesTheOldGuideIntoASkill(t *testing.T) {
	dir := t.TempDir()
	seed(t, filepath.Join(dir, "AGENTS.md"), userNotes+"\n"+oldLerdBlock)
	seed(t, filepath.Join(dir, ".github", "copilot-instructions.md"), oldLerdBlock)

	if err := RefreshProjectAISkills(dir, false); err != nil {
		t.Fatal(err)
	}

	got, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if strings.Contains(string(got), "lerd:begin") || !strings.Contains(string(got), "keep me") {
		t.Errorf("AGENTS.md should keep only the user's text, got:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".github", "copilot-instructions.md")); !os.IsNotExist(err) {
		t.Errorf("copilot-instructions.md held only lerd's block and should be gone (err=%v)", err)
	}
	assertSkill(t, filepath.Join(dir, ".agents", "skills"))
}

func TestRemoveProjectAISkills_removesAnOldGuideNeverMoved(t *testing.T) {
	dir := t.TempDir()
	seed(t, filepath.Join(dir, "GEMINI.md"), userNotes+"\n"+oldLerdBlock)

	if err := RemoveProjectAISkills(dir, false); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "GEMINI.md"))
	if strings.Contains(string(got), "lerd:begin") || !strings.Contains(string(got), "keep me") {
		t.Errorf("eject should strip lerd's old block and keep the rest, got:\n%s", got)
	}
}

func TestLerdOptInMarkers_seeTheNewSkills(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	for _, rel := range []string{
		filepath.Join(".cursor", "skills", "lerd", "SKILL.md"),
		filepath.Join(".junie", "skills", "lerd", "SKILL.md"),
		filepath.Join(".agents", "skills", "lerd", "SKILL.md"),
	} {
		dir := t.TempDir()
		seed(t, filepath.Join(dir, rel), "x")
		if !ProjectHasLerdSkills(dir) {
			t.Errorf("ProjectHasLerdSkills misses %s", rel)
		}
		if !MCPGlobalConfigured(dir) {
			t.Errorf("MCPGlobalConfigured misses %s", rel)
		}
	}
}

// A project left with only one of the old docs must still be found on update.
func TestProjectHasLerdSkills_seesEveryOldGuideDoc(t *testing.T) {
	for _, rel := range []string{
		"AGENTS.md",
		"GEMINI.md",
		filepath.Join(".github", "copilot-instructions.md"),
		filepath.Join(".junie", "guidelines.md"),
	} {
		dir := t.TempDir()
		seed(t, filepath.Join(dir, rel), userNotes)
		if ProjectHasLerdSkills(dir) {
			t.Errorf("%s holds only the user's text and is not an opt-in", rel)
		}
		seed(t, filepath.Join(dir, rel), userNotes+"\n"+oldLerdBlock)
		if !ProjectHasLerdSkills(dir) {
			t.Errorf("ProjectHasLerdSkills misses lerd's block in %s", rel)
		}
	}
}

// Antigravity read the guide from Gemini's GEMINI.md, so it moves with that file.
func TestRefreshGlobalAISkills_givesAntigravityItsSkill(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home := t.TempDir()
	seed(t, filepath.Join(home, ".gemini", "GEMINI.md"), oldLerdBlock)

	if err := RefreshGlobalAISkills(home, false); err != nil {
		t.Fatal(err)
	}
	assertSkill(t, filepath.Join(home, ".gemini", "config", "skills"))
}

// A file lerd cannot clean still loads the whole guide, so the user must hear of
// it, and one bad file must not stop the others from moving.
func TestRefreshAISkills_reportsAnOldGuideItCannotRemove(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes read-only files")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	for name, tc := range map[string]struct {
		refresh           func(string, bool) error
		readOnly, movable string
	}{
		"global":  {RefreshGlobalAISkills, filepath.Join(".codex", "AGENTS.md"), filepath.Join(".gemini", "GEMINI.md")},
		"project": {RefreshProjectAISkills, "AGENTS.md", "GEMINI.md"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			locked := filepath.Join(dir, tc.readOnly)
			seed(t, locked, userNotes+"\n"+oldLerdBlock)
			seed(t, filepath.Join(dir, tc.movable), oldLerdBlock)
			if err := os.Chmod(locked, 0o444); err != nil {
				t.Fatal(err)
			}

			err := tc.refresh(dir, false)
			if err == nil || !strings.Contains(err.Error(), locked) {
				t.Errorf("want an error naming %s, got %v", locked, err)
			}
			if _, err := os.Stat(filepath.Join(dir, tc.movable)); !os.IsNotExist(err) {
				t.Errorf("%s should still have been moved (err=%v)", tc.movable, err)
			}
			assertSkill(t, filepath.Join(dir, agentsSkills))
		})
	}
}

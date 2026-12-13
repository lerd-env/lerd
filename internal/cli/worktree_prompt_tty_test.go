package cli

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Without a terminal these prompts used to hand the reader a raw bubbletea
// error, "could not open TTY: open /dev/tty: device not configured", from a
// script, a CI run or an editor terminal. The answer has to be a stated default
// instead, and it has to be the one that destroys nothing.
func TestWorktreePromptFallbackWithoutATTY(t *testing.T) {
	msg, prompt := worktreeDBPromptPlan(false, "demo_feat_x", "mysql")
	if prompt {
		t.Error("no terminal means no prompt")
	}
	if !strings.Contains(msg, "demo_feat_x") {
		t.Errorf("the message should name the database, got %q", msg)
	}
	// There is no db:drop command; the hint once sent readers to one.
	if !strings.Contains(msg, "lerd db:shell") || strings.Contains(msg, "db:drop") {
		t.Errorf("the message should point at a command that exists, got %q", msg)
	}
	if strings.Contains(strings.ToLower(msg), "tty") || strings.Contains(msg, "bubbletea") {
		t.Errorf("the message must not leak the library failure, got %q", msg)
	}

	if _, prompt := worktreeDBPromptPlan(true, "demo_feat_x", "mysql"); !prompt {
		t.Error("a terminal must still get the prompt")
	}
}

// A removed instance's databases follow the worktree's: kept without a
// terminal, with the commands that drop them, its worktrees' copies too.
func TestInstancePromptFallbackWithoutATTY(t *testing.T) {
	msg, prompt := instanceDBPromptPlan(false, "eu", []config.DatabaseOwner{{Service: "mysql", Database: "acme_eu"}, {Service: "mysql", Database: "acme_eu_feat"}})
	if prompt || !strings.Contains(msg, `keeping instance eu's databases "acme_eu", "acme_eu_feat"`) || !strings.Contains(msg, "DROP DATABASE acme_eu; DROP DATABASE acme_eu_feat in 'lerd db:shell'") {
		t.Errorf("no terminal: %q, %v; want the databases kept and the drop commands named", msg, prompt)
	}
	if _, prompt := instanceDBPromptPlan(true, "eu", []config.DatabaseOwner{{Service: "mysql", Database: "acme_eu"}}); !prompt {
		t.Error("a terminal must still get the prompt")
	}
}

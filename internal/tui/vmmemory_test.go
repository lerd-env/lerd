package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func vmMemoryModel() *Model {
	m := dashModel()
	m.snap.Sites[1].QueueFailing = false
	m.Update(vmMemoryMsg{summary: "ran out of memory 3 times since it booted (mysqld, php-fpm)", fix: "lerd machine memory 8"})
	return m
}

// The VM's out-of-memory kills are a card of their own, naming what was killed
// and the command that gives the VM more memory.
func TestDashWarnsWhenTheVMRanOutOfMemory(t *testing.T) {
	m := vmMemoryModel()
	alerts := m.dashAlerts()
	if len(alerts) != 1 || alerts[0].advice != "lerd machine memory 8" {
		t.Fatalf("want one card carrying the fix, got %+v", alerts)
	}
	out := ansi.Strip(m.renderDashboard(120, 40))
	for _, want := range []string{"Podman Machine", "ran out of memory 3 times since it booted (mysqld, php-fpm)", "lerd machine memory 8"} {
		if !strings.Contains(out, want) {
			t.Errorf("dashboard is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Everything is running") {
		t.Error("the dashboard still says everything is running")
	}
}

// Giving the VM more memory restarts every container, so the TUI only says how:
// r on the card does nothing and the palette offers no fix for it.
func TestDashLeavesTheVMResizeToTheUser(t *testing.T) {
	m := vmMemoryModel()
	m.focusMain()
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"}); cmd != nil {
		t.Error("r on the VM memory card returned a command")
	}
	for _, a := range m.quickActions() {
		if strings.Contains(a.detail, "Podman Machine") || a.label == "Start lerd" {
			t.Errorf("the palette offers %q for the VM memory card", a.label)
		}
	}
	if strings.Contains(ansi.Strip(m.renderDashboard(120, 40)), "start lerd") {
		t.Error("the VM memory card offers r to start lerd")
	}
}

// A VM that restarts starts its count over, and the card goes with it.
func TestDashDropsTheVMCardOnceTheKillsAreGone(t *testing.T) {
	m := vmMemoryModel()
	m.Update(vmMemoryMsg{})
	if a := m.dashAlerts(); len(a) != 0 {
		t.Fatalf("want no cards after the VM restarted, got %+v", a)
	}
}

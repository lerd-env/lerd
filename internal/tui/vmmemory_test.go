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

// At the narrowest width the TUI runs at, the card wraps its lines rather than
// cutting the fix off.
func TestDashWrapsTheVMCardInANarrowPane(t *testing.T) {
	m := dashModel()
	m.width, m.height = 60, 40
	m.snap.Sites[1].QueueFailing = false
	advice := "this Mac has no more memory to give it; stop sites or workers you are not using"
	m.Update(vmMemoryMsg{summary: "ran out of memory 5 times since it booted (mysqld, php-fpm, node, redis-server)", fix: advice})
	out := m.renderDashboard(56, 40)
	for i, l := range strings.Split(out, "\n") {
		if w := ansi.StringWidth(l); w != 56 {
			t.Fatalf("line %d is %d wide, want 56", i, w)
		}
	}
	flat := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(out), "▌", "")), " ")
	for _, want := range []string{advice, "(mysqld, php-fpm, node, redis-server)"} {
		if !strings.Contains(flat, want) {
			t.Errorf("the card lost part of %q:\n%s", want, ansi.Strip(out))
		}
	}
}

func TestWrapSegsKeepsEachWordsStyle(t *testing.T) {
	got := wrapSegs([]seg{sp("fix  ", colDim), sp("lerd machine memory 14", nil)}, 12)
	var lines []string
	for _, l := range got {
		var b strings.Builder
		for _, g := range l {
			b.WriteString(g.t)
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
		if w := ansi.StringWidth(lines[len(lines)-1]); w > 12 {
			t.Errorf("line %q is %d wide, want at most 12", lines[len(lines)-1], w)
		}
	}
	if want := []string{"fix  lerd", "machine", "memory 14"}; strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", lines, want)
	}
	if got[0][0].fg != colDim || got[1][0].fg != nil {
		t.Error("a word lost its colour across the wrap")
	}
	if long := wrapSegs([]seg{sp("abcdefghij", nil)}, 4); len(long) != 3 {
		t.Errorf("a word wider than the line split into %d lines, want 3", len(long))
	}
}

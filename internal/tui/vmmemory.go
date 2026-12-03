package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
)

// VMMemory reports what the Podman VM killed for lack of memory since it booted
// and the fix, both empty when nothing was. The CLI wires in the real check.
var VMMemory = func() (summary, fix string) { return "", "" }

// vmMemoryPollInterval matches the web banner: the check reads a log on the
// host, so a minute's poll costs the VM nothing.
const vmMemoryPollInterval = time.Minute

type vmMemoryMsg struct{ summary, fix string }

func runVMMemoryPoller(ctx context.Context, p *tea.Program) {
	ticker := time.NewTicker(vmMemoryPollInterval)
	defer ticker.Stop()
	for {
		summary, fix := VMMemory()
		p.Send(vmMemoryMsg{summary: summary, fix: fix})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

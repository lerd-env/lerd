package ui

import "github.com/geodro/lerd/internal/config"

// idleFreedFor is what owner freed while idle-suspend holds it asleep, or nil,
// so a record left from before it woke never reads as memory freed now.
func idleFreedFor(asleep bool, all map[string]config.IdleFreedTotal, owner string) *config.IdleFreedTotal {
	t, ok := all[owner]
	if !asleep || !ok || t.Bytes <= 0 {
		return nil
	}
	return &t
}

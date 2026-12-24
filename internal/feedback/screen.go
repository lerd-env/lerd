package feedback

import "sync/atomic"

// Screen is a full-screen view that owns the terminal while a command runs. It
// steps aside for a password or a question and comes back when work goes on.
type Screen interface {
	Yield()
	Resume()
	// NeedsPassword is false while sudo would not ask, so there is no reason to step aside.
	NeedsPassword() bool
}

type screenBox struct{ s Screen }

var screen atomic.Pointer[screenBox]

// SetScreen puts s in charge of the terminal, or nobody when it is nil. Spinners
// stay off meanwhile, since the screen draws its own.
func SetScreen(s Screen) {
	if s == nil {
		screen.Store(nil)
		return
	}
	screen.Store(&screenBox{s})
}

// yield asks the screen for the terminal, ahead of anything that reads it.
func yield() {
	if b := screen.Load(); b != nil {
		b.s.Yield()
	}
}

// yieldForPassword is yield ahead of a root step.
func yieldForPassword() {
	if b := screen.Load(); b != nil && b.s.NeedsPassword() {
		b.s.Yield()
	}
}

// Resume tells the screen the terminal is free again. Start and Header do it
// themselves; a command printing its own steps calls it before each.
func Resume() {
	if b := screen.Load(); b != nil {
		b.s.Resume()
	}
}

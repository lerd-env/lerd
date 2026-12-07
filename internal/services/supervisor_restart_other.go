//go:build !darwin

package services

// RestartSupervisor restarts lerd-supervisor; only macOS runs one.
func RestartSupervisor() error { return Mgr.Restart(SupervisorUnit) }

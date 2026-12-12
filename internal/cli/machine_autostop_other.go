//go:build !darwin

package cli

// parkMachine has no VM to stop off macOS, where auto-stop is refused anyway.
func parkMachine() {}

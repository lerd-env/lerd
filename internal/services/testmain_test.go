package services

import (
	"os"
	"testing"
)

// The suite runs against a throwaway home, so no test reads the units, the
// runtime choice or the containers of whoever runs it.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "lerd-services-test-*")
	if err != nil {
		panic(err)
	}
	// Only HOME: lerd's paths derive from it, so a test that sets its own HOME
	// still gets paths of its own.
	os.Setenv("HOME", home)
	os.Unsetenv("XDG_CONFIG_HOME")
	os.Unsetenv("XDG_DATA_HOME")
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

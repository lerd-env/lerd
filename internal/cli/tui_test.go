package cli

import (
	"errors"
	"testing"
)

func TestVMMemoryForTUI(t *testing.T) {
	cases := []struct {
		name              string
		st                MachineMemory
		err               error
		wantSummary, want string
	}{
		{"kills", MachineMemory{Kills: []string{"mysqld", "mysqld", "php-fpm"}, CurrentMiB: 4096, SuggestedMiB: 8192},
			nil, "ran out of memory 3 times since it booted (mysqld, php-fpm)", "lerd machine memory 8"},
		{"no kills", MachineMemory{}, nil, "", ""},
		{"check failed", MachineMemory{Kills: []string{"mysqld"}}, errors.New("no log"), "", ""},
	}
	for _, c := range cases {
		summary, fix := vmMemoryForTUI(func() (MachineMemory, error) { return c.st, c.err })()
		if summary != c.wantSummary || fix != c.want {
			t.Errorf("%s: got %q, %q, want %q, %q", c.name, summary, fix, c.wantSummary, c.want)
		}
	}
}

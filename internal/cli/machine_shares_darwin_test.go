//go:build darwin

package cli

import "testing"

// A link is followed inside the VM, so it and its target both have to be shared.
func TestPathUnderAll(t *testing.T) {
	roots := []string{"/Users", "/private"}
	for _, tc := range []struct {
		written, resolved string
		want              bool
	}{
		{"/Users/me/.composer", "/Users/me/.composer", true},
		{"/Users/me/.composer", "/opt/dotfiles/composer", false},
		{"/tmp/composer", "/private/tmp/composer", false},
		{"/Usersx/composer", "/Usersx/composer", false},
	} {
		if got := pathUnderAll(roots, tc.written, tc.resolved); got != tc.want {
			t.Errorf("%s -> %s: shared = %v, want %v", tc.written, tc.resolved, got, tc.want)
		}
	}
}

package cli

import (
	"strings"
	"testing"
)

func TestTrustedOriginFinding(t *testing.T) {
	cases := []struct{ entry, fail, warn string }{
		{"https://lerd.example.com", "", ""},
		{"https://*.example.com", "not an origin", ""},
		{"http://lerd.example.com", "", "plain http"},
	}
	for _, tc := range cases {
		fail, warn := trustedOriginFinding(tc.entry)
		if (tc.fail == "") != (fail == "") || !strings.Contains(fail, tc.fail) {
			t.Errorf("%q: fail = %q, want it to contain %q", tc.entry, fail, tc.fail)
		}
		if (tc.warn == "") != (warn == "") || !strings.Contains(warn, tc.warn) {
			t.Errorf("%q: warn = %q, want it to contain %q", tc.entry, warn, tc.warn)
		}
	}
}

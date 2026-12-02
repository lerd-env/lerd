package cli

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/sitedoctor"
)

// A snippet in a doctor finding keeps the finding's indent on every line.
func TestPrintSiteDoctor_indentsEveryLineOfADetail(t *testing.T) {
	out := captureStdout(t, func() {
		printSiteDoctor(sitedoctor.Response{Checks: []sitedoctor.Check{{Name: "build_tool_mold", Label: "mold", Status: sitedoctor.StatusWarn, Detail: "Add to .cargo/config.toml:\n[build]\nrustflags = []"}}}, "rs.test")
	})
	for _, line := range []string{"[build]", "rustflags = []"} {
		if !strings.Contains(out, "      "+line) {
			t.Fatalf("%q lost its indent:\n%s", line, out)
		}
	}
}

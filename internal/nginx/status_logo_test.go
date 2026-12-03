package nginx

import (
	"os"
	"strings"
	"testing"
)

// The pages nginx serves on a site's own domain carry the Lerd mark inline:
// they cannot load the dashboard's icon from another origin.
func TestStatusPages_carryTheLerdMarkNotTheOldL(t *testing.T) {
	if !strings.Contains(StatusPageLogo, "<svg") || strings.Contains(StatusPageLogo, ">L<") {
		t.Fatalf("logo = %q", StatusPageLogo)
	}
	if !strings.Contains(errorPageHTML, "<svg") || strings.Contains(errorPageHTML, `<div class="logo">L</div>`) {
		t.Fatal("the Site Not Found page still draws the old L")
	}
}

// One mark: the inline copy is the dashboard's dark-surface icon.
func TestStatusPageLogo_isTheDashboardsIcon(t *testing.T) {
	want, err := os.ReadFile("../ui/icons/icon-dark.svg")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(want)) != strings.TrimSpace(statusLogoSVG) {
		t.Fatal("internal/nginx/status-logo.svg drifted from internal/ui/icons/icon-dark.svg; copy it again")
	}
}

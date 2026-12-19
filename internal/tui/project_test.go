package tui

import (
	"testing"

	"github.com/geodro/lerd/internal/siteinfo"
)

// A project's apps say which project sets their group, since the group
// commands point there instead of editing it.
func TestSiteGroupLine_namesTheProject(t *testing.T) {
	m := NewModel("test")
	main := siteinfo.EnrichedSite{Name: "acme-edge", Domains: []string{"acme.test"}, Group: "acme-edge", Project: "acme"}
	sec := siteinfo.EnrichedSite{Name: "acme-web", Domains: []string{"web.acme.test"}, Group: "acme-edge", GroupSubdomain: "web", Project: "acme"}
	other := siteinfo.EnrichedSite{Name: "blog", Domains: []string{"blog.test"}, Group: "blog"}
	m.snap = Snapshot{Sites: []siteinfo.EnrichedSite{main, sec, other}}

	cases := map[string]struct {
		site *siteinfo.EnrichedSite
		want string
	}{
		"entry":       {&main, "group: main · 1 secondary · project acme"},
		"app":         {&sec, "group: secondary of acme.test · project acme"},
		"plain group": {&other, "group: main · 0 secondaries"},
	}
	for name, c := range cases {
		if got := siteGroupLine(m, c.site); got != c.want {
			t.Errorf("%s: siteGroupLine = %q, want %q", name, got, c.want)
		}
	}
}

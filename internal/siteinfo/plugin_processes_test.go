package siteinfo

import (
	"slices"
	"sync/atomic"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A site lists every declared site process, running or failed from its unit,
// asleep from the idle-suspended list, and none of another site's, even one
// whose name ends like it.
func TestSitePluginProcesses(t *testing.T) {
	prev := allUnitStatesFn
	allUnitStatesFn = func() map[string]string {
		return map[string]string{
			"lerd-plugin-relay-tunnel_shop":    "active",
			"lerd-plugin-relay-two-hub_shop":   "failed",
			"lerd-plugin-relay-tunnel_my_shop": "active",
			"lerd-plugin-relay-server":         "active",
			"lerd-queue-shop":                  "active",
		}
	}
	t.Cleanup(func() { allUnitStatesFn = prev })
	got := sitePluginProcesses("shop", []string{"queue", "plugin-relay-sync"}, []string{"plugin-relay-tunnel", "plugin-relay-watch"})
	want := []WorkerInfo{
		{Name: "plugin-relay-sync", Label: "relay/sync"},
		{Name: "plugin-relay-tunnel", Label: "relay/tunnel", Running: true},
		{Name: "plugin-relay-two-hub", Label: "relay-two/hub", Failing: true},
		{Name: "plugin-relay-watch", Label: "relay/watch"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("sitePluginProcesses = %+v\nwant %+v", got, want)
	}
}

// Building the site list reads the plugins' manifests once, not once per site.
func TestLoadAll_ReadsTheDeclaredSiteProcessesOnce(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, n := range []string{"shop", "blog", "docs"} {
		if err := config.AddSite(config.Site{Name: n, Path: t.TempDir(), Domains: []string{n + ".test"}}); err != nil {
			t.Fatal(err)
		}
	}
	prev := allUnitStatesFn
	allUnitStatesFn = func() map[string]string { return map[string]string{} }
	t.Cleanup(func() { allUnitStatesFn = prev })
	var calls atomic.Int32
	prevDeclared := declaredSiteProcesses
	declaredSiteProcesses = func() []string { calls.Add(1); return []string{"plugin-relay-tunnel"} }
	t.Cleanup(func() { declaredSiteProcesses = prevDeclared })

	sites, err := LoadAll(EnrichWorkers)
	if err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("read the declared site processes %d times for %d sites, want once", n, len(sites))
	}
	for _, s := range sites {
		if len(s.PluginProcesses) != 1 {
			t.Errorf("%s lists %v, want the declared process", s.Name, s.PluginProcesses)
		}
	}
}

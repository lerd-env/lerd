package siteinfo

import (
	"slices"
	"testing"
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
	prevDeclared := declaredSiteProcesses
	declaredSiteProcesses = func() []string { return []string{"plugin-relay-tunnel", "plugin-relay-watch"} }
	t.Cleanup(func() { declaredSiteProcesses = prevDeclared })

	got := sitePluginProcesses("shop", []string{"queue", "plugin-relay-sync"})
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

package stats

import "testing"

func TestWithoutSitesDropsASitesContainers(t *testing.T) {
	snap := Snapshot{Containers: []ContainerStat{
		{Name: "lerd-mysql"}, {Name: "lerd-vite-secret"}, {Name: "lerd-vite-secret-feat-x"}, {Name: "lerd-vite-open"},
	}}
	out := WithoutSites(snap, map[string]bool{"secret": true})
	if len(out.Containers) != 2 || out.Containers[0].Name != "lerd-mysql" || out.Containers[1].Name != "lerd-vite-open" {
		t.Fatalf("got %+v, want lerd-mysql and lerd-vite-open only", out.Containers)
	}
}

// Rows carry their site, so hiding "app" leaves "my-app" alone, and a row the
// classifier could not place still goes by its name rather than showing.
func TestWithoutSitesGoesBySite(t *testing.T) {
	snap := Snapshot{Containers: []ContainerStat{
		{Name: "lerd-queue-app", Site: "app"}, {Name: "lerd-queue-my-app", Site: "my-app"}, {Name: "lerd-vite-app"},
	}}
	out := WithoutSites(snap, map[string]bool{"app": true})
	if len(out.Containers) != 1 || out.Containers[0].Name != "lerd-queue-my-app" {
		t.Fatalf("got %+v, want my-app's row only", out.Containers)
	}
}

package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// lerd-ui and the watcher outlive a store refresh, so a default service has to
// follow its cached definition the way an add-on does.
func TestDefaultPresetMeta_FollowsAStoreRewrite(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	body := func(image string) string {
		return "name: redis\ndefault: true\nimage: " + image + "\ndescription: Redis\n"
	}
	writeStorePreset(t, "redis", body("example/redis:1"))
	if svc, err := DefaultPresetMeta("redis"); err != nil || svc.Image != "example/redis:1" {
		t.Fatalf("first read = %+v, %v", svc, err)
	}

	writeStorePreset(t, "redis", body("example/redis:2"))
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(StorePresetsDir(), "redis.yaml"), later, later); err != nil {
		t.Fatal(err)
	}
	if svc, err := DefaultPresetMeta("redis"); err != nil || svc.Image != "example/redis:2" {
		t.Errorf("after the rewrite = %+v, %v, want example/redis:2", svc, err)
	}
}

// Which services are defaults is the store's to say, so one it adds counts in a
// process that had already read the list.
func TestIsDefaultPreset_SeesADefaultTheStoreAdds(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if IsDefaultPreset("queuebox") {
		t.Fatal("queuebox is a default before the store published it")
	}
	writeStorePreset(t, "queuebox", "name: queuebox\ndefault: true\nimage: example/queuebox:1\ndescription: Queue\n")
	if !IsDefaultPreset("queuebox") {
		t.Error("a default the store added is not seen")
	}
}

// Until the definitions are cached, a service lerd installed earlier is known by
// its unit. A custom service has its own YAML, and a site's unit is no service.
func TestDefaultPresetNames_KnowsInstalledServicesWithoutDefinitions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	layer := extraPresetsFS
	SetExtraPresetsForTest(nil)
	t.Cleanup(func() { SetExtraPresetsForTest(layer) })
	if err := os.MkdirAll(QuadletDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"mysql": ManagedServiceMarker, "homemade": ManagedServiceMarker, "nginx": ""} {
		if err := os.WriteFile(filepath.Join(QuadletDir(), "lerd-"+name+".container"), []byte(body+"\n[Container]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := SaveCustomService(&CustomService{Name: "homemade", Image: "example/homemade:1"}); err != nil {
		t.Fatal(err)
	}
	if got := DefaultPresetNames(); !slices.Equal(got, []string{"mysql"}) {
		t.Errorf("known services = %v, want mysql alone", got)
	}
	if err := MarkDefaultPresetsCached(); err != nil {
		t.Fatal(err)
	}
	if got := DefaultPresetNames(); len(got) != 0 {
		t.Errorf("with the set cached, %v still counts as a default for its unit alone", got)
	}
}

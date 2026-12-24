package config

import (
	"os"
	"path/filepath"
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

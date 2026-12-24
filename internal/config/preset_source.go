package config

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// presetStaleAfter is how long a cached store preset is served before EnsurePreset
// opportunistically refreshes it from the store, mirroring the framework store's
// 24h window.
const presetStaleAfter = 24 * time.Hour

// PresetFetchFunc downloads a preset from the external service store and saves it
// into the store-cache dir. The store package registers it at startup to avoid a
// circular import (config must not import store).
type PresetFetchFunc func(name string) error

var presetFetchHook PresetFetchFunc

// RegisterPresetFetchHook sets the callback used to auto-fetch missing service
// presets from the store.
func RegisterPresetFetchHook(fn PresetFetchFunc) { presetFetchHook = fn }

// EnsurePreset returns the preset for name, fetching it from the external store
// when no local copy exists and opportunistically refreshing a cached store
// preset older than presetStaleAfter. This is the deliberate, network-touching
// entry point used by install and the service CLI. The plain LoadPreset /
// PresetExists paths stay purely local so hot loops and the many "is this name a
// preset?" checks never reach out to the network.
func EnsurePreset(name string) (*Preset, error) {
	if !validPresetName(name) {
		return nil, fmt.Errorf("invalid preset name %q", name)
	}
	switch {
	case storePresetStale(name):
		// Best-effort refresh: the cached copy still serves if the store is down.
		if presetFetchHook != nil {
			_ = presetFetchHook(name)
		}
	case !presetSourceExists(name):
		if presetFetchHook == nil {
			return nil, fmt.Errorf("unknown preset %q", name)
		}
		if err := presetFetchHook(name); err != nil {
			return nil, fmt.Errorf("unknown preset %q: not bundled and fetching it from the store failed: %w", name, err)
		}
	}
	return LoadPreset(name)
}

// storePresetStale reports whether name has a cached store preset older than the
// staleness window.
func storePresetStale(name string) bool {
	info, err := os.Stat(filepath.Join(StorePresetsDir(), name+".yaml"))
	if err != nil {
		return false
	}
	return time.Since(info.ModTime()) > presetStaleAfter
}

// ManagedServiceMarker is the line lerd writes into the unit of every service it
// manages, so one is told apart from a site's or a worker's by content.
const ManagedServiceMarker = "# lerd-managed-service"

// ManagedServiceNames lists the services with a unit lerd manages.
func ManagedServiceNames() []string {
	units, _ := filepath.Glob(filepath.Join(QuadletDir(), "lerd-*.container"))
	var names []string
	for _, unit := range units {
		data, err := os.ReadFile(unit)
		if err == nil && strings.Contains(string(data), ManagedServiceMarker) {
			names = append(names, strings.TrimSuffix(strings.TrimPrefix(filepath.Base(unit), "lerd-"), ".container"))
		}
	}
	return names
}

// defaultPresetsMarker records that every default service's definition is in the
// store cache.
func defaultPresetsMarker() string { return filepath.Join(StorePresetsDir(), ".defaults-cached") }

// MarkDefaultPresetsCached records that the whole default set has been cached,
// and which services it is made of.
func MarkDefaultPresetsCached(names ...string) error {
	if err := os.MkdirAll(StorePresetsDir(), 0o755); err != nil {
		return err
	}
	return publishStoreFile(defaultPresetsMarker(), []byte(strings.Join(names, "\n")), 0o644)
}

// recordedDefaultPresets lists the defaults as the store last named them, also
// one whose definition was refused, damaged or deleted.
func recordedDefaultPresets() []string {
	data, _ := os.ReadFile(defaultPresetsMarker())
	return strings.Fields(string(data))
}

// DefaultPresetsCached reports whether lerd holds the whole default set. Until
// it does, a name missing from it may still be a default service, so nothing may
// be removed for being unknown. A test layer always carries the set.
func DefaultPresetsCached() bool {
	if extraPresetsFS != nil {
		return true
	}
	_, err := os.Stat(defaultPresetsMarker())
	return err == nil
}

// StorePresetFresh reports whether name has a cached store copy young enough to
// serve without asking the store again.
func StorePresetFresh(name string) bool {
	info, err := os.Stat(filepath.Join(StorePresetsDir(), name+".yaml"))
	return err == nil && time.Since(info.ModTime()) <= presetStaleAfter
}

// preset_source.go is the single seam every service preset is read through. Nothing
// ships in the binary: presets come from the store and resolve offline from the
// cache that install, update and the watcher fill.

// extraPresetsFS is an optional preset source layered under the store cache. It
// is nil in production; tests set it (via SetExtraPresetsForTest) to a copy of
// the store's presets, so they resolve without a network fetch.
var extraPresetsFS fs.FS

// SetExtraPresetsForTest installs (or clears, with nil) the test-only extra
// preset layer. Production never calls this, so the shipped binary serves only
// what the store fetched into the cache.
func SetExtraPresetsForTest(fsys fs.FS) {
	extraPresetsFS = fsys
	resetPresetCaches()
}

// readPresetBytes returns the raw YAML for a preset name and whether it was
// found. The store-cache dir comes first, ignoring a file that fails validation,
// then the test-only extra layer, then what plugins add.
func readPresetBytes(name string) ([]byte, bool) {
	if data, ok := readOwnPresetBytes(name); ok {
		return data, true
	}
	if !validPresetName(name) {
		return nil, false
	}
	if path := pluginDefinitionPath(PluginServices, name); path != "" {
		if data, err := os.ReadFile(path); err == nil && ValidatePresetYAML(data, name) == nil {
			return data, true
		}
	}
	return nil, false
}

// PresetPlugin names the plugin a preset comes from, "" when lerd's own layers
// serve it, since those win over a plugin's of the same name.
func PresetPlugin(name string) string {
	if _, ok := readOwnPresetBytes(name); ok {
		return ""
	}
	path := pluginDefinitionPath(PluginServices, name)
	if path == "" {
		return ""
	}
	return filepath.Base(filepath.Dir(filepath.Dir(path)))
}

// readOwnPresetBytes reads a preset from the store cache, leaving out what
// plugins add.
func readOwnPresetBytes(name string) ([]byte, bool) {
	if !validPresetName(name) {
		return nil, false
	}
	if data, err := os.ReadFile(filepath.Join(StorePresetsDir(), name+".yaml")); err == nil {
		if ValidatePresetYAML(data, name) == nil {
			return data, true
		}
	}
	if extraPresetsFS != nil {
		if data, err := fs.ReadFile(extraPresetsFS, name+".yaml"); err == nil {
			return data, true
		}
	}
	return nil, false
}

// validPresetName rejects names that could escape the preset directories via
// path separators or traversal, since names index straight into file paths.
func validPresetName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "/\\") && name != "." && name != ".."
}

// SaveStorePreset validates raw preset YAML from the store and caches it verbatim,
// which keeps any field this binary's Preset struct does not know yet. The name is
// the argument, so it always matches the file the seam looks up.
func SaveStorePreset(name string, data []byte) error {
	if !validPresetName(name) {
		return fmt.Errorf("invalid preset name %q", name)
	}
	if err := ValidatePresetYAML(data, name); err != nil {
		return err
	}
	dir := StorePresetsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	guardRealWrite(filepath.Join(dir, name+".yaml"))
	if err := publishStoreFile(filepath.Join(dir, name+".yaml"), data, 0o644); err != nil {
		return err
	}
	presetCache.Delete(name)
	return nil
}

// RemoveStorePreset deletes a preset's cached copy from the store-cache dir, if
// present, and drops it from the parse cache. Called when the last service using a store preset is removed, so the definition reverts from "local" to
// "store" and a future install re-fetches it fresh.
func RemoveStorePreset(name string) error {
	if !validPresetName(name) {
		return nil
	}
	err := os.Remove(filepath.Join(StorePresetsDir(), name+".yaml"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := removeStorePresetIcon(name); err != nil {
		return err
	}
	presetCache.Delete(name)
	return nil
}

// storePresetStat returns the mtime and size of the store cache file for name,
// zero values when none exists. LoadPreset keys its memoised entry on this pair
// so another process creating, rewriting or removing the file is picked up.
func storePresetStat(name string) (time.Time, int64) {
	info, err := os.Stat(filepath.Join(StorePresetsDir(), name+".yaml"))
	if err != nil {
		// A plugin's preset is keyed on its own file, so updating or removing
		// the plugin is picked up the same way.
		path := pluginDefinitionPath(PluginServices, name)
		if path == "" {
			return time.Time{}, 0
		}
		if info, err = os.Stat(path); err != nil {
			return time.Time{}, 0
		}
	}
	return info.ModTime(), info.Size()
}

// presetSourceExists reports whether any layer can serve a preset by this name.
func presetSourceExists(name string) bool {
	_, ok := readPresetBytes(name)
	return ok
}

// presetNames returns the sorted, de-duplicated set of every preset name the
// source can serve across all layers. The union means a store-only preset is
// treated as a first-class preset by the default-preset and family indexes.
func presetNames() []string {
	seen := map[string]bool{}
	var out []string
	add := func(names []string) {
		for _, name := range names {
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	add(storePresetNames())
	add(extraPresetNames())
	add(pluginDefinitionNames(PluginServices))
	sort.Strings(out)
	return out
}

// extraPresetNames lists names in the test-only extra preset layer (nil in prod).
func extraPresetNames() []string {
	if extraPresetsFS == nil {
		return nil
	}
	entries, err := fs.ReadDir(extraPresetsFS, ".")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		out = append(out, strings.TrimSuffix(e.Name(), ".yaml"))
	}
	return out
}

// storePresetNames lists preset names present in the store-cache dir. Only
// syntactically valid names are returned; content validation happens lazily in
// readPresetBytes so an enumerated name that later fails to parse is dropped.
func storePresetNames() []string {
	entries, err := os.ReadDir(StorePresetsDir())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".yaml")
		if validPresetName(name) {
			out = append(out, name)
		}
	}
	return out
}

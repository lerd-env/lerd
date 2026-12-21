package config

import (
	"io"
	"os"
	"strings"
)

// The service store's half of the mark handling; the sanitiser and the cache
// read and write it sits on are in store_icon.go, shared with the framework
// store.

// SaveStorePresetIcon caches an icon fetched from the service store beside the
// preset's YAML.
func SaveStorePresetIcon(name string, data []byte) error {
	return saveStoreIcon(StorePresetsDir(), name, data)
}

// PresetIcon returns a preset's own mark, if it has one. It layers the same way
// the YAML seam does: the store cache first, so a published mark supersedes the
// shipped one, then the embedded bundle. The embed matters for the default
// stack, which is never fetched from the store and so would otherwise have no
// way to carry a mark at all. A preset with none falls back to the built-in
// glyph its YAML names.
func PresetIcon(name string) (string, bool) {
	if svg, ok := readStoreIcon(StorePresetsDir(), name); ok {
		return svg, true
	}
	if !validPresetName(name) {
		return "", false
	}
	data, err := presetFS.ReadFile("presets/" + name + ".svg")
	if err != nil {
		return pluginPresetIcon(name)
	}
	return string(data), true
}

// pluginPresetIcon reads the mark beside the plugin YAML that serves name, only
// when lerd's own layers do not serve it. A plugin's file is not fetched
// through the store, so it is sanitised here.
func pluginPresetIcon(name string) (string, bool) {
	if PresetPlugin(name) == "" {
		return "", false
	}
	path := pluginDefinitionPath(PluginServices, name)
	f, err := os.Open(strings.TrimSuffix(path, ".yaml") + ".svg")
	if err != nil {
		return "", false
	}
	defer f.Close()
	// One byte over the cap is enough for the sanitiser to refuse it.
	data, err := io.ReadAll(io.LimitReader(f, maxIconBytes+1))
	if err != nil {
		return "", false
	}
	clean, err := SanitizeStoreIcon(data)
	if err != nil {
		return "", false
	}
	return string(clean), true
}

// PresetIcons returns every mark either layer can serve, keyed by preset name,
// so lerd-ui can hand the dashboard the whole set in one response and the
// browser never reaches the store origin itself.
func PresetIcons() map[string]string {
	out := make(map[string]string)
	for _, name := range iconNames(presetFS, "presets") {
		if svg, ok := PresetIcon(name); ok {
			out[name] = svg
		}
	}
	for _, name := range iconNames(os.DirFS(StorePresetsDir()), ".") {
		if svg, ok := PresetIcon(name); ok {
			out[name] = svg
		}
	}
	for _, name := range pluginDefinitionNames(PluginServices) {
		if _, seen := out[name]; seen {
			continue
		}
		if svg, ok := PresetIcon(name); ok {
			out[name] = svg
		}
	}
	return out
}

// removeStorePresetIcon drops a preset's cached icon, called wherever the cached
// YAML goes so the two never outlive each other.
func removeStorePresetIcon(name string) error {
	return removeStoreIcon(StorePresetsDir(), name)
}

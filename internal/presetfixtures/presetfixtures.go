// Package presetfixtures embeds a copy of the store's service presets for tests to
// resolve through config.SetExtraPresetsForTest without a network fetch. Only
// _test.go files may import it, so nothing here reaches the binary.
package presetfixtures

import (
	"embed"
	"io/fs"
	"strings"
	"testing/fstest"
)

//go:embed testdata/*.yaml testdata/*.svg
var embedded embed.FS

// FS returns the presets as a flat filesystem of <name>.yaml files.
func FS() fs.FS {
	sub, err := fs.Sub(embedded, "testdata")
	if err != nil {
		panic(err)
	}
	return sub
}

// Defaults returns only the default stack, for a test where an add-on's port
// would count as taken.
func Defaults() fs.FS {
	out := fstest.MapFS{}
	paths, _ := fs.Glob(FS(), "*.yaml")
	for _, path := range paths {
		data, err := fs.ReadFile(FS(), path)
		if err != nil {
			panic(err)
		}
		if strings.Contains(string(data), "\ndefault: true\n") {
			out[path] = &fstest.MapFile{Data: data}
		}
	}
	return out
}

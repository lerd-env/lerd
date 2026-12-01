package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/siteops"
)

// isolate on a directory that is not yet a site writes the pin and nothing else,
// so pinning a version this machine has never installed reported success and the
// next command in that directory failed with "PHP 8.4 is not installed". The pin
// is still correct; what was missing is saying the version has nowhere to run
// yet, and how to get it.
func TestPHPVersionNotInstalledNote_namesTheMissingVersion(t *testing.T) {
	isolateUnitDir(t)

	note := phpVersionNotInstalledNote("8.4")
	if note == "" {
		t.Fatal("pinning an uninstalled version reported nothing")
	}
	if !strings.Contains(note, "8.4") {
		t.Errorf("note %q does not name the version it is about", note)
	}
	if !strings.Contains(note, "php:rebuild 8.4") {
		t.Errorf("note %q does not name a command that installs the version", note)
	}
}

// A version that is installed needs no note; the pin is all there is to say.
func TestPHPVersionNotInstalledNote_silentForAnInstalledVersion(t *testing.T) {
	isolateUnitDir(t)
	stageFPMQuadlet(t, "8.4")

	if note := phpVersionNotInstalledNote("8.4"); note != "" {
		t.Errorf("note for an installed version: %q", note)
	}
}

// Under the native runtime a version is a host build, which php:rebuild refuses
// to touch. link is what fetches it for a directory that is not a site yet.
func TestPHPVersionNotInstalledNote_nativeRuntimeNamesTheHostBuild(t *testing.T) {
	isolateUnitDir(t)
	orig := isolateNativeFn
	isolateNativeFn = func() bool { return true }
	t.Cleanup(func() { isolateNativeFn = orig })

	note := phpVersionNotInstalledNote("8.4")
	if !strings.Contains(note, "native build") || !strings.Contains(note, "lerd link") || strings.Contains(note, "php:rebuild") {
		t.Errorf("note %q should name the missing host build and how link fetches it", note)
	}
	stageNativeBuildFor(t, "8.4")
	if note := phpVersionNotInstalledNote("8.4"); note != "" {
		t.Errorf("note for a version with a host build: %q", note)
	}
}

// isolate fetches a missing host build before switching, so one still missing
// afterwards means the fetch failed, and running it again is the retry.
func TestReportImageGap_nativeBuildMissingSaysToFetchIt(t *testing.T) {
	out := captureStdout(t, func() {
		reportImageGap(siteops.PHPVersionResult{Version: "8.4", NotInstalled: true, Native: true})
	})
	if !strings.Contains(out, "native build") || !strings.Contains(out, "lerd isolate 8.4") || strings.Contains(out, "php:rebuild") {
		t.Errorf("output %q should say the host build is missing and how to fetch it", out)
	}
}

func stageNativeBuildFor(t *testing.T, version string) {
	t.Helper()
	if err := os.MkdirAll(config.BinDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"php-native-" + version, "php-native-fpm-" + version} {
		if err := os.WriteFile(filepath.Join(config.BinDir(), name), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

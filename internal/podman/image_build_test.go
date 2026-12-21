package podman

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

const eioBuild = "Error: mounting new container: creating overlay mount to /x/merged: input/output error\n"

// fakeStoreDisk fakes podman over a disk that lost a write: a build fails until
// the store is flushed, unless broken keeps it failing. It counts the builds.
func fakeStoreDisk(t *testing.T, pending, broken bool, buildErr string) *int {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prevDigest := refreshManifestDigestFn
	t.Cleanup(func() { refreshManifestDigestFn = prevDigest })
	refreshManifestDigestFn = func(string) (string, error) { return "", nil }
	builds := 0
	prev := execCommand
	t.Cleanup(func() { execCommand = prev })
	execCommand = func(name string, args ...string) *exec.Cmd {
		line := strings.Join(args, " ")
		switch {
		case strings.Contains(line, "sync -f"):
			out := ""
			if pending {
				out = lostWriteMarker + "\n"
			}
			pending = broken
			return fakeExec(out, "", 0)(name, args...)
		case args[0] == "info":
			return fakeExec("/store\n", "", 0)(name, args...)
		case args[0] == "machine":
			return fakeExec("podman-machine-default*\n", "", 0)(name, args...)
		case args[0] == "build":
			builds++
			if pending || buildErr != eioBuild {
				return fakeExec("", buildErr, 125)(name, args...)
			}
		}
		return fakeExec("", "", 0)(name, args...)
	}
	return &builds
}

// Issue 3151: after one failed disk write every image build died with an I/O
// error, although the image was fine and flushing the store clears it.
func TestImageBuilds_RecoverFromALostDiskWrite(t *testing.T) {
	builders := map[string]func(*testing.T, *bytes.Buffer) error{
		"fpm": func(_ *testing.T, w *bytes.Buffer) error {
			_, err := buildFPMImage("8.5", true, false, nil, nil, nil, w)
			return err
		},
		"frankenphp": func(_ *testing.T, w *bytes.Buffer) error {
			return buildFrankenPHPImage("8.5", true, nil, nil, w)
		},
		"custom": func(t *testing.T, w *bytes.Buffer) error {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "Containerfile.lerd"), []byte("FROM busybox\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return BuildCustomImageTo("app", dir, &config.ContainerConfig{}, w)
		},
	}
	for name, build := range builders {
		t.Run(name, func(t *testing.T) {
			builds := fakeStoreDisk(t, true, false, eioBuild)
			var out bytes.Buffer
			if err := build(t, &out); err != nil {
				t.Fatalf("build did not recover: %v\n%s", err, out.String())
			}
			if *builds != 2 {
				t.Errorf("builds = %d, want the failed one and one retry", *builds)
			}
		})
	}
}

func TestRunImageBuild_StillFailingSaysWhatToDo(t *testing.T) {
	builds := fakeStoreDisk(t, true, true, eioBuild)
	err := runImageBuild([]string{"build", "."}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "disk space") {
		t.Fatalf("err = %v, want it to point at disk space", err)
	}
	if *builds != 2 {
		t.Errorf("builds = %d, want exactly one retry", *builds)
	}
}

func TestRunImageBuild_OrdinaryFailureIsNotRetried(t *testing.T) {
	builds := fakeStoreDisk(t, false, false, "Error: no such package\n")
	err := runImageBuild([]string{"build", "."}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || strings.Contains(err.Error(), "disk") {
		t.Fatalf("err = %v, want the plain build failure", err)
	}
	if *builds != 1 {
		t.Errorf("builds = %d, want no retry", *builds)
	}
}

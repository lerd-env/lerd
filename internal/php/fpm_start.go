package php

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
)

// ErrFPMNotInstalled is returned (wrapped) by StartFPM when the requested
// version's FPM container does not exist yet, so the caller knows the fix is to
// install it rather than just start it. Test with errors.Is.
var ErrFPMNotInstalled = errors.New("FPM container is not installed")

// FPMInstalled reports whether the FPM container already exists (so it only
// needs starting) rather than needing a fresh build. It checks both the shared
// per-version units and the specific container's unit, so a custom-FPM container
// (lerd-cfpm-<site>, whose version isn't in the shared list) is recognised too.
func FPMInstalled(version, container string) bool {
	return IsInstalled(version) || services.Mgr.ContainerUnitInstalled(container)
}

// StartFPM brings up a stopped-but-installed FPM container and waits for it to
// report running, so an exec right after doesn't race the boot. It is a no-op
// when the container is already running and returns ErrFPMNotInstalled (wrapped
// with the version) when the container doesn't exist yet. It produces no output;
// callers add any user-facing progress. Shared by the CLI php/artisan/shell
// commands and the MCP exec handlers so both auto-start the same way.
func StartFPM(version, container string) error {
	// Gate on a bounded machine probe so a post-sleep stall surfaces (and self-
	// heals) fast instead of hanging the caller on the untimed inspect below.
	// Once this passes the VM is responsive, so the exec that follows won't hang.
	if err := podman.EnsureMachineResponsive(); err != nil {
		return err
	}
	if running, _ := podman.ContainerRunning(container); running {
		return nil
	}
	if !FPMInstalled(version, container) {
		return fmt.Errorf("PHP %s: %w", version, ErrFPMNotInstalled)
	}
	if err := ensureFPMImage(version, container); err != nil {
		return err
	}
	if err := podman.StartUnit(container); err != nil {
		return fmt.Errorf("starting PHP %s FPM: %w", version, err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if running, _ := podman.ContainerRunning(container); running {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %s to start", container)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// Seams for the image check, so a test needs no podman.
var (
	fpmImageExists = func(version string) bool { return podman.ImageExists(podman.FPMImageName(version)) }
	buildFPMImage  = func(version string) error {
		var out bytes.Buffer
		if _, err := podman.BuildFPMImageTo(version, false, &out); err != nil {
			return fmt.Errorf("%w\n%s", err, lastLines(out.String(), 10))
		}
		return nil
	}
)

// lastLines keeps the end of a build's output, where its error is.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// ensureFPMImage builds a version's image when its unit outlived it (install
// writes the unit before a build that can fail, and podman rmi leaves it), so
// the start does not die on a missing image. A custom-FPM one has its own.
func ensureFPMImage(version, container string) error {
	if container != podman.SharedFPMContainerName(version) || fpmImageExists(version) {
		return nil
	}
	if err := buildFPMImage(version); err != nil {
		return fmt.Errorf("building the PHP %s image: %w", version, err)
	}
	return nil
}

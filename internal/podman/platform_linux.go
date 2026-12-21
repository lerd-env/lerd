//go:build linux

package podman

import "os/exec"

// PlatformPodmanArgs is a no-op on Linux. linux/amd64 pulls the upstream
// postgis manifest natively; linux/arm64 hits the same gap as macOS but
// lerd has not historically shipped there. Add a runtime.GOARCH guard then.
func PlatformPodmanArgs(_, _ string) string {
	return ""
}

// PlatformPullArgs is a no-op on Linux (see PlatformPodmanArgs).
func PlatformPullArgs(_ string) []string {
	return nil
}

// PlatformImage is a no-op on Linux. linux/amd64 runs postgis natively;
// linux/arm64 would hit the same gap as Apple Silicon, so add the
// rewriteArm64Image swap behind a runtime.GOARCH guard then.
func PlatformImage(image string) string {
	return image
}

// UnitRunLogArgs is the log flag for a `podman run` a systemd unit attaches to:
// the unit already logs its output, so journald would log each line twice, and
// passthrough's lines land outside the unit where `journalctl -u` misses them.
func UnitRunLogArgs() string {
	return "--log-driver none "
}

const lostWriteAdvice = "free up disk space and restart the computer"

// imageStoreShell runs the script built for podman's storage directory, or
// returns nil when podman cannot say where that is.
func imageStoreShell(script func(dir string) string) *exec.Cmd {
	root, err := Run("info", "--format", "{{.Store.GraphRoot}}")
	if err != nil || root == "" {
		return nil
	}
	return execCommand("sh", "-c", script(root))
}

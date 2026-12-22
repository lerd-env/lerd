package podman

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/imagepull"
	"github.com/geodro/lerd/internal/imgledger"
)

// execCommand and execCommandContext are the single seam every podman
// invocation in this package is built on. Tests override them to fake the
// shell-out; the no-direct-exec guard keeps callers outside from bypassing it.
var (
	execCommand        = exec.Command
	execCommandContext = exec.CommandContext
)

// ShellQuote single-quotes s so it is safe as one argument inside an
// `sh -c` command string. Embedded single quotes are closed, escaped, reopened.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// PodmanBin returns the full path to the podman binary. On macOS it searches
// well-known Homebrew locations when PATH is restricted (e.g. launchd services).
// Resolved fresh each call: tests override PATH per-case to force a fake binary.
func PodmanBin() string {
	if p, err := exec.LookPath("podman"); err == nil {
		return p
	}
	for _, candidate := range []string{
		"/opt/homebrew/bin/podman",
		"/usr/local/bin/podman",
	} {
		if _, err := exec.Command(candidate, "--version").Output(); err == nil {
			return candidate
		}
	}
	return "podman"
}

// Cmd returns an exec.Cmd for podman with the given arguments, using PodmanBin()
// so the binary is found even under launchd's restricted PATH.
func Cmd(args ...string) *exec.Cmd {
	bin, args := engineFor(args)
	return execCommand(bin, args...)
}

// CmdContext is Cmd bound to a context, for callers that stream output or need
// cancellation (log tailing, nginx -t with a timeout, container migration).
func CmdContext(ctx context.Context, args ...string) *exec.Cmd {
	bin, args := engineFor(args)
	return execCommandContext(ctx, bin, args...)
}

// Run executes podman with the given arguments and returns stdout.
func Run(args ...string) (string, error) {
	bin, args := engineFor(args)
	cmd := execCommand(bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("podman %s: %w\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(stdout.String()), nil
}

// RunSilent executes podman with the given arguments, discarding output.
func RunSilent(args ...string) error {
	_, err := Run(args...)
	return err
}

// ImageExists returns true if the named image is present in the local store. It
// applies the same host rewrite as the pull path (postgis/postgis ->
// imresamu/postgis on Apple Silicon), so the check tests the name actually
// stored and doesn't force a needless re-pull. PlatformImage is identity for
// every other image and platform.
func ImageExists(image string) bool {
	if appleContainersFn() {
		return AppleCmd("image", "inspect", PlatformImage(image)).Run() == nil
	}
	return RunSilent("image", "exists", PlatformImage(image)) == nil
}

// LocalImageDigest returns every known digest for the locally-stored image,
// in priority order: the platform-specific manifest digest first, then any
// repo digests recorded at pull time (which include the upstream manifest
// list digest used by Docker Hub for multi-arch images). Returns nil when
// the image isn't present locally.
func LocalImageDigest(image string) []string {
	if appleContainersFn() {
		return appleImageDigest(image)
	}
	out, err := Run("image", "inspect", image, "--format", "{{.Digest}}|{{range .RepoDigests}}{{.}} {{end}}")
	if err != nil {
		return nil
	}
	parts := strings.SplitN(strings.TrimSpace(out), "|", 2)
	digests := []string{}
	if len(parts) > 0 && parts[0] != "" {
		digests = append(digests, parts[0])
	}
	if len(parts) > 1 {
		for _, repo := range strings.Fields(parts[1]) {
			if at := strings.Index(repo, "@"); at >= 0 {
				digests = append(digests, repo[at+1:])
			}
		}
	}
	return digests
}

// pullArgs builds the `podman pull` argv for image, first applying the
// host-specific image rewrite (postgis/postgis -> imresamu/postgis on Apple
// Silicon) and then splicing in any platform flags (e.g. --platform=linux/amd64
// for mysql:5.7). Keeping every pull path on this helper means pull and run
// never disagree on the image or its platform.
func pullArgs(image string) []string {
	image = PlatformImage(image)
	args := append([]string{"pull"}, PlatformPullArgs(image)...)
	return append(args, image)
}

// OfflineKeeps reports whether offline mode leaves image as it is instead of
// pulling or rebuilding it. Only an image that is missing outright is worth the
// bytes on a metered connection, so whatever already works is kept.
func OfflineKeeps(image string) bool {
	return imagepull.Offline() && ImageExists(image)
}

// runPull builds and runs `podman pull image`, sending podman's stdout and
// stderr to the given writers so the three entry points share one error-wrap
// and one platform-aware argv (pullArgs).
func runPull(image string, stdout, stderr io.Writer) error {
	if OfflineKeeps(image) {
		fmt.Fprintf(stdout, "Offline: keeping the local %s\n", PlatformImage(image))
		return nil
	}
	cmd := Cmd(pullArgs(image)...)
	if appleContainersFn() {
		cmd = AppleCmd(applePullArgs(image)...)
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pulling %s: %w", image, err)
	}
	// Record the ref lerd pulled (platform-resolved, matching the stored image)
	// so cleanup can tell its own catalog leftovers from images the user pulled.
	imgledger.Record(PlatformImage(image))
	return nil
}

// PullImageTo pulls the named image, writing progress output to w.
func PullImageTo(image string, w io.Writer) error {
	return runPull(image, w, w)
}

// PullImageWithProgress pulls the named image and invokes onLine for each
// complete line of podman's output so callers can forward live progress.
func PullImageWithProgress(image string, onLine func(string)) error {
	if onLine == nil {
		return PullImageIfMissing(image)
	}
	w := &lineWriter{onLine: onLine}
	if err := runPull(image, w, w); err != nil {
		return err
	}
	w.flush()
	return nil
}

// lineWriter invokes onLine per full line. Both \n and \r terminate, so
// podman's TTY progress-bar rewrites still surface as discrete events.
type lineWriter struct {
	buf    []byte
	onLine func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexAny(w.buf, "\r\n")
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf[:i]), "\r\n")
		w.buf = w.buf[i+1:]
		if line != "" {
			w.onLine(line)
		}
	}
	return len(p), nil
}

func (w *lineWriter) flush() {
	line := strings.TrimRight(string(w.buf), "\r\n")
	w.buf = w.buf[:0]
	if line != "" {
		w.onLine(line)
	}
}

// PullImageIfMissing pulls the named image when it is not already in the
// local store. No-op when the image exists.
func PullImageIfMissing(image string) error {
	if ImageExists(image) {
		return nil
	}
	return runPull(image, os.Stdout, os.Stderr)
}

// ServiceImage returns the OCI image name embedded in a named quadlet template.
// Returns "" if the quadlet or Image line is not found.
func ServiceImage(quadletName string) string {
	content, err := GetQuadletTemplate(quadletName + ".container")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "Image=") {
			return strings.TrimPrefix(line, "Image=")
		}
	}
	return ""
}

// ServiceVersion extracts the major version from a built-in service's image tag.
// For example: mysql:8.0 → "8.0", postgis/postgis:16-3.5-alpine → "16",
// redis:7-alpine → "7", meilisearch:v1.7 → "1.7".
// Returns "" if the version cannot be determined.
func ServiceVersion(quadletName string) string {
	image := ServiceImage(quadletName)
	if image == "" {
		return ""
	}
	// Extract tag after the last colon.
	idx := strings.LastIndex(image, ":")
	if idx < 0 {
		return ""
	}
	tag := image[idx+1:]
	// Strip leading "v" prefix.
	tag = strings.TrimPrefix(tag, "v")
	// Take only the version part (before any dash-separated suffix like "-alpine").
	if dash := strings.Index(tag, "-"); dash > 0 {
		// Keep if it looks like a version (e.g. "8.0"), drop suffix like "-alpine".
		candidate := tag[:dash]
		if len(candidate) > 0 && candidate[0] >= '0' && candidate[0] <= '9' {
			return candidate
		}
	}
	// Return as-is if it starts with a digit.
	if len(tag) > 0 && tag[0] >= '0' && tag[0] <= '9' {
		return tag
	}
	return ""
}

// InstalledImage returns the Image= from the installed quadlet on disk,
// or falls back to the embedded template's Image=. Returns "" when neither
// exists. The installed file reflects user image overrides (global config,
// platform overrides) so display surfaces use this instead of ServiceImage.
func InstalledImage(unit string) string {
	path := filepath.Join(config.QuadletDir(), unit+".container")
	if data, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if after, ok := strings.CutPrefix(line, "Image="); ok {
				return strings.TrimSpace(after)
			}
		}
	}
	return ServiceImage(unit)
}

// ServiceVersionLabel returns a human-readable version label from an OCI
// image reference. Rolling tags like "latest" pass through unchanged; numeric
// tags are prefixed with "v" and stripped of distro/variant suffixes
// (mysql:8.0 → v8.0, redis:7-alpine → v7, postgis:16-3.5 → v16).
func ServiceVersionLabel(image string) string {
	if image == "" {
		return ""
	}
	idx := strings.LastIndex(image, ":")
	if idx < 0 {
		return ""
	}
	tag := image[idx+1:]
	switch tag {
	case "latest", "main", "master", "edge", "stable", "nightly":
		return tag
	}
	core := strings.TrimPrefix(tag, "v")
	if dash := strings.Index(core, "-"); dash > 0 {
		core = core[:dash]
	}
	if core == "" || core[0] < '0' || core[0] > '9' {
		return tag
	}
	return "v" + core
}

// ContainerRunning returns true if the named container is running.
func ContainerRunning(name string) (bool, error) {
	if AppleUnitFn(name) {
		return AppleStateFn(name) == "active", nil
	}
	if _, running, listed := memoRunID(name); running || listed {
		return running, nil
	}
	out, err := Run("inspect", "--format={{.State.Running}}", name)
	if err != nil {
		// container doesn't exist
		return false, nil
	}
	return strings.TrimSpace(out) == "true", nil
}

// ContainerImageID returns the ID of the image the named container runs, or ""
// when the container does not exist.
func ContainerImageID(name string) string {
	out, err := Run("inspect", "--format={{.Image}}", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// ContainerRunningKnown is ContainerRunning that tells a missing container
// apart from a podman that could not be asked: known is false when inspect
// failed for any reason other than the container not existing.
func ContainerRunningKnown(name string) (running, known bool) {
	if AppleUnitFn(name) {
		return AppleStateFn(name) == "active", true
	}
	out, err := Run("inspect", "--format={{.State.Running}}", name)
	if err != nil {
		return false, strings.Contains(err.Error(), "no such")
	}
	return strings.TrimSpace(out) == "true", true
}

// ContainerStartedAt returns the running container's last start time and whether
// it is currently running. A stopped or missing container reports (zero, false).
// Used to tell whether a bind-mounted config file has been rewritten since the
// container booted, i.e. whether it is running stale config.
func ContainerStartedAt(name string) (time.Time, bool) {
	if AppleUnitFn(name) {
		return AppleStartedAtFn(name)
	}
	// Render StartedAt via its .Format method: the bare {{.State.StartedAt}} emits
	// Go's time.String() ("2006-01-02 15:04:05 -0700 MST"), not RFC3339, which does
	// not round-trip through time.Parse.
	out, err := Run("inspect", `--format={{.State.Running}}|{{.State.StartedAt.Format "2006-01-02T15:04:05.999999999Z07:00"}}`, name)
	if err != nil {
		return time.Time{}, false
	}
	parts := strings.SplitN(strings.TrimSpace(out), "|", 2)
	if len(parts) != 2 || parts[0] != "true" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, parts[1])
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// ContainerExists returns true if the named container exists (running or not).
func ContainerExists(name string) (bool, error) {
	if AppleUnitFn(name) {
		return AppleStateFn(name) != "inactive", nil
	}
	_, err := Run("inspect", "--format={{.Name}}", name)
	if err != nil {
		return false, nil
	}
	return true, nil
}

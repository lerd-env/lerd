package podman

import (
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// appleContainersFn is config.AppleContainers behind a seam, so the suite never
// follows the developer's own choice of runtime.
var appleContainersFn = config.AppleContainers

// AppleBin returns the path to Apple's `container` CLI, searching Homebrew's
// locations when launchd's restricted PATH hides it, as PodmanBin does.
func AppleBin() string {
	if p, err := exec.LookPath("container"); err == nil {
		return p
	}
	for _, candidate := range []string{"/opt/homebrew/bin/container", "/usr/local/bin/container"} {
		if _, err := exec.LookPath(candidate); err == nil {
			return candidate
		}
	}
	return "container"
}

// AppleCmd returns an exec.Cmd for Apple's container CLI.
func AppleCmd(args ...string) *exec.Cmd {
	return execCommand(AppleBin(), args...)
}

// AppleCmdContext is AppleCmd bound to a context.
func AppleCmdContext(ctx context.Context, args ...string) *exec.Cmd {
	return execCommandContext(ctx, AppleBin(), args...)
}

// AppleUnitFn reports whether a unit runs on Apple's runtime. The macOS service
// manager sets it; elsewhere every unit is podman's.
var AppleUnitFn = func(string) bool { return false }

// AppleStateFn reports an Apple unit's container as active, failed (exists but
// stopped) or inactive (none); set alongside AppleUnitFn.
var AppleStateFn = func(string) string { return "inactive" }

// UnitCmd runs a container engine command against a unit, on whichever runtime
// holds it. args are the verb and its arguments, unit name included, in the
// syntax both CLIs share (exec, logs).
func UnitCmd(unit string, args ...string) *exec.Cmd {
	if AppleUnitFn(unit) {
		return AppleCmd(appleArgs(args)...)
	}
	return Cmd(args...)
}

// UnitCmdContext is UnitCmd bound to a context, for streamed logs and execs.
func UnitCmdContext(ctx context.Context, unit string, args ...string) *exec.Cmd {
	if AppleUnitFn(unit) {
		return execCommandContext(ctx, AppleBin(), appleArgs(args)...)
	}
	return CmdContext(ctx, args...)
}

// appleArgs spells podman's logs flags the way Apple's CLI takes them. Apple
// has no timestamps or time window, so those filters are dropped and a log
// view shows the plain tail instead of failing.
func appleArgs(args []string) []string {
	if len(args) == 0 || args[0] != "logs" {
		return args
	}
	out := []string{"logs"}
	for i := 1; i < len(args); i++ {
		switch a := args[i]; a {
		case "--tail":
			out = append(out, "-n")
		case "--timestamps":
		case "--since", "--until":
			i++
		default:
			out = append(out, a)
		}
	}
	return out
}

// AppleStartedAtFn reports when an Apple unit's running container started,
// false when it is not running; set alongside AppleUnitFn.
var AppleStartedAtFn = func(string) (time.Time, bool) { return time.Time{}, false }

// AppleServiceHostsFn, set on macOS, returns the gateway to the host and each
// running Apple container's IP by name, or the error that stopped the listing.
var AppleServiceHostsFn = func() (gateway string, ips map[string]string, err error) { return "", nil, nil }

// appleImageDigest is LocalImageDigest for Apple's image store: the digest the
// image was pulled by, which is what a registry reports for its tag.
func appleImageDigest(image string) []string {
	out, err := AppleCmd("image", "inspect", PlatformImage(image)).Output()
	if err != nil {
		return nil
	}
	return parseAppleImageDigest(out)
}

func parseAppleImageDigest(out []byte) []string {
	var images []struct {
		Configuration struct {
			Descriptor struct {
				Digest string `json:"digest"`
			} `json:"descriptor"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal(out, &images); err != nil || len(images) == 0 || images[0].Configuration.Descriptor.Digest == "" {
		return nil
	}
	return []string{images[0].Configuration.Descriptor.Digest}
}

// applePullArgs pulls only the platform the image will run on. Without one,
// Apple's pull unpacks every platform a multi-arch image ships (s390x too).
func applePullArgs(image string) []string {
	platform := "linux/arm64"
	for _, a := range PlatformPullArgs(image) {
		if p, ok := strings.CutPrefix(a, "--platform="); ok {
			platform = p
		}
	}
	return []string{"image", "pull", "--platform", platform, PlatformImage(image)}
}

// appleImageLabel reads one label of an image in Apple's store, "" when unset.
func appleImageLabel(image, key string) string {
	out, err := AppleCmd("image", "inspect", image).Output()
	if err != nil {
		return ""
	}
	return parseAppleImageLabel(out, key)
}

func parseAppleImageLabel(out []byte, key string) string {
	var images []struct {
		Variants []struct {
			Config struct {
				Config struct {
					Labels map[string]string `json:"Labels"`
				} `json:"config"`
			} `json:"config"`
		} `json:"variants"`
	}
	if json.Unmarshal(out, &images) != nil || len(images) == 0 || len(images[0].Variants) == 0 {
		return ""
	}
	return images[0].Variants[0].Config.Config.Labels[key]
}

// appleBuilderMemory sizes Apple's build VM. Its default of 2 CPUs and 2 GB
// stalls for minutes on every compiler install a PHP extension build makes.
const appleBuilderMemory = "8G"

// appleBuildArgs gives the build VM every CPU and appleBuilderMemory.
func appleBuildArgs(args []string) []string {
	if len(args) == 0 || args[0] != "build" {
		return args
	}
	sized := []string{"build", "--cpus", strconv.Itoa(runtime.NumCPU()), "--memory", appleBuilderMemory}
	return append(sized, args[1:]...)
}

// runAppleBuild builds through Apple's runtime, then stops its build VM so the
// memory it was given goes back to macOS, the point of running on Apple.
func runAppleBuild(args []string, stdout, stderr io.Writer) error {
	cmd := AppleCmd(appleBuildArgs(args)...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	AppleCmd("builder", "stop").Run() //nolint:errcheck
	return err
}

// engineFor sends an exec or logs aimed at a container on Apple's runtime to
// Apple's CLI, which takes the same verbs; everything else stays podman's.
func engineFor(args []string) (string, []string) {
	if len(args) > 0 && (args[0] == "exec" || args[0] == "logs") && AppleUnitFn(targetContainer(args)) {
		return AppleBin(), appleArgs(args)
	}
	return PodmanBin(), args
}

// execValueFlags are the exec/logs flags that take a separate value, so the
// container name is the first argument that is neither a flag nor one of these.
var execValueFlags = map[string]bool{"-w": true, "--workdir": true, "-e": true, "--env": true, "-u": true, "--user": true, "--tail": true, "-n": true, "--since": true, "--until": true, "--detach-keys": true}

func targetContainer(args []string) string {
	for i := 1; i < len(args); i++ {
		a := args[i]
		if execValueFlags[a] {
			i++
			continue
		}
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

// ExecBin is the CLI a script runs `exec` into container with.
func ExecBin(container string) string {
	if AppleUnitFn(container) {
		return AppleBin()
	}
	return PodmanBin()
}

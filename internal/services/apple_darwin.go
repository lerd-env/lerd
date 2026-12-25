package services

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// A service unit on Apple's runtime is the same stored argv as a podman one,
// with Apple's `container` binary first. Each container is its own small VM,
// so stopping one hands its memory back to macOS.

// appleRunsUnit reports whether a freshly written unit belongs on Apple's
// runtime while it is chosen: a lerd service or a FrankenPHP site, which host
// nginx reaches on its loopback port. Custom site containers stay on podman.
func appleRunsUnit(name, content string) bool {
	if !config.AppleContainers() {
		return false
	}
	return strings.Contains(content, podman.CustomServiceQuadletMarker) || podman.IsFrankenPHPUnit(name)
}

// isAppleUnit reports whether the stored unit runs through Apple's runtime.
func isAppleUnit(name string) bool {
	args, err := containerArgs(name)
	return err == nil && filepath.Base(args[0]) == "container"
}

// containerToAppleArgs builds an Apple `container run` argv from a parsed
// [Container] section. A podman flag with no Apple meaning is refused by name
// rather than dropped, so a preset never silently loses behaviour.
func containerToAppleArgs(c map[string][]string) ([]string, error) {
	names := c["ContainerName"]
	if len(names) == 0 {
		return nil, fmt.Errorf("no ContainerName= found in [Container] section")
	}
	// Apple's run has no graceful-stop window, so the unit carries it for stop.
	args := []string{podman.AppleBin(), "run", "-d", "--name", names[0],
		"--label", fmt.Sprintf("%s=%d", appleStopLabel, quadletStopTimeout(c))}
	for _, port := range c["PublishPort"] {
		args = append(args, "-p", port)
	}
	mountsData := false
	vols := make([]string, 0, len(c["Volume"]))
	for _, vol := range c["Volume"] {
		vols = append(vols, appleVolume(expandSpecifiers(vol)))
	}
	vols, err := separateFileMounts(names[0], vols)
	if err != nil {
		return nil, err
	}
	for _, v := range vols {
		mountsData = mountsData || strings.HasPrefix(v, serviceDataRoot())
		args = append(args, "-v", v)
	}
	// Apple's virtiofs refuses the chown an image entrypoint runs on its data
	// dir, so the service runs as the host user who already owns every file.
	if mountsData {
		args = append(args, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()))
	}
	for _, env := range c["Environment"] {
		args = append(args, "-e", unquoteSystemdValue(env))
	}
	if dirs := c["WorkingDir"]; len(dirs) > 0 {
		args = append(args, "--workdir", expandSpecifiers(dirs[0]))
	}
	for _, extra := range c["PodmanArgs"] {
		for _, field := range strings.Fields(expandSpecifiers(extra)) {
			switch {
			case field == "--init":
				args = append(args, field)
			case field == "--security-opt=label=disable":
				// SELinux relabelling has no meaning in Apple's VMs.
			case strings.HasPrefix(field, "--workdir="):
				args = append(args, "--workdir", strings.TrimPrefix(field, "--workdir="))
			case strings.HasPrefix(field, "--platform="):
				args = append(args, "--platform", strings.TrimPrefix(field, "--platform="))
			case strings.HasPrefix(field, stopTimeoutFlag+"="):
			default:
				return nil, fmt.Errorf("podman option %q has no Apple container equivalent", field)
			}
		}
	}
	images := c["Image"]
	if len(images) == 0 {
		return nil, fmt.Errorf("no Image= found in [Container] section")
	}
	args = append(args, images[0])
	for _, cmd := range c["Exec"] {
		args = append(args, splitSystemdExec(cmd)...)
	}
	return args, nil
}

func serviceDataRoot() string {
	return filepath.Join(config.DataDir(), "data") + string(filepath.Separator)
}

// appleVolume keeps src:dst and a read-only flag. Relabel (z, Z) and chown (U)
// options are podman's own; the --user mapping above replaces U.
func appleVolume(vol string) string {
	parts := strings.SplitN(vol, ":", 3)
	if len(parts) < 3 {
		return vol
	}
	for _, o := range strings.Split(parts[2], ",") {
		if o == "ro" {
			return parts[0] + ":" + parts[1] + ":ro"
		}
	}
	return parts[0] + ":" + parts[1]
}

// appleContainer is the part of `container ls -a --format json` lerd reads.
type appleContainer struct {
	Configuration struct {
		ID string `json:"id"`
	} `json:"configuration"`
	Status struct {
		State       string         `json:"state"`
		StartedDate string         `json:"startedDate"`
		Networks    []appleNetwork `json:"networks"`
	} `json:"status"`
}

type appleNetwork struct {
	IPv4Address string `json:"ipv4Address"`
	IPv4Gateway string `json:"ipv4Gateway"`
}

// appleListFn is a seam for tests.
var appleListFn = func() ([]appleContainer, error) {
	// Bounded: a stuck apiserver must not hold every status read behind it.
	ctx, cancel := context.WithTimeout(context.Background(), appleListTimeout)
	defer cancel()
	out, err := podman.AppleCmdContext(ctx, "ls", "-a", "--format", "json").Output()
	if err != nil {
		return nil, fmt.Errorf("container ls: %w", err)
	}
	return parseAppleList(out)
}

// AppleContainerNames names every container on Apple's runtime, lerd's or not.
func AppleContainerNames() ([]string, error) {
	list, err := appleListFn()
	names := make([]string, 0, len(list))
	for _, c := range list {
		names = append(names, c.Configuration.ID)
	}
	return names, err
}

func parseAppleList(out []byte) ([]appleContainer, error) {
	var list []appleContainer
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("container ls: %w", err)
	}
	return list, nil
}

// A status sweep asks after every unit at once, so one listing serves them
// all for a moment; a start or stop drops it.
var (
	appleListMu  sync.Mutex
	appleListAt  time.Time
	appleListVal []appleContainer
	appleListOK  bool
)

const appleListTTL = time.Second

const appleListTimeout = 5 * time.Second

// appleList holds its lock only around the cache, never across the CLI call.
func appleList() ([]appleContainer, error) {
	appleListMu.Lock()
	if appleListOK && time.Since(appleListAt) < appleListTTL {
		list := appleListVal
		appleListMu.Unlock()
		return list, nil
	}
	appleListMu.Unlock()
	list, err := appleListFn()
	if err != nil {
		return nil, err
	}
	appleListMu.Lock()
	appleListVal, appleListAt, appleListOK = list, time.Now(), true
	appleListMu.Unlock()
	return list, nil
}

func forgetAppleList() {
	appleListMu.Lock()
	appleListOK = false
	appleListMu.Unlock()
}

// appleUnitState reads Apple's runtime the way containerUnitState reads podman.
func appleUnitState(name string) string {
	list, _ := appleList()
	for _, c := range list {
		if c.Configuration.ID != name {
			continue
		}
		if c.Status.State == "running" {
			return "active"
		}
		return "failed"
	}
	return "inactive"
}

// appleServiceHosts gives the host gateway and each running service's IP by
// container name. Apple has no name service between containers and hands out a
// new IP on every start, so lerd writes these into the mounted hosts file.
func appleServiceHosts() (gateway string, ips map[string]string, err error) {
	list, err := appleList()
	if err != nil {
		return "", nil, err
	}
	ips = map[string]string{}
	for _, c := range list {
		if c.Status.State != "running" || len(c.Status.Networks) == 0 {
			continue
		}
		n := c.Status.Networks[0]
		ips[c.Configuration.ID] = strings.SplitN(n.IPv4Address, "/", 2)[0]
		gateway = n.IPv4Gateway
	}
	return gateway, ips, nil
}

// appleRunFn runs one Apple CLI command; a seam for tests.
var appleRunFn = func(args ...string) error { return podman.AppleCmd(args...).Run() }

func startAppleUnit(name string, args []string) error {
	// After a reboot Apple's runtime is down until something starts it.
	if appleRunFn("system", "status") != nil {
		if err := appleRunFn("system", "start"); err != nil {
			return fmt.Errorf("starting Apple's container runtime: %w", err)
		}
	}
	appleRunFn("rm", "-f", name) //nolint:errcheck
	defer forgetAppleList()
	if err := runPodmanFn(args); err != nil {
		return fmt.Errorf("container run %s: %w", name, err)
	}
	// A list read while it started lacks its new IP, and the hosts file is built from it.
	forgetAppleList()
	// The new IP has to reach every container's hosts file before a dependent
	// looks the service up.
	return podman.WriteContainerHosts()
}

const appleStopLabel = "lerd.stop-timeout"

func stopAppleUnit(name string) {
	defer forgetAppleList()
	appleRunFn("stop", "--time", appleStopTimeout(name), name) //nolint:errcheck
	appleRunFn("rm", "-f", name)                               //nolint:errcheck
}

func appleStopTimeout(name string) string {
	args, _ := containerArgs(name)
	for i, a := range args {
		if a == "--label" && i+1 < len(args) {
			if v, ok := strings.CutPrefix(args[i+1], appleStopLabel+"="); ok {
				return v
			}
		}
	}
	return strconv.Itoa(config.DefaultStopTimeout)
}

// separateFileMounts works around Apple dropping a mounted directory when a file
// inside it is mounted too: such a file is mounted from a hard link of its own,
// which a write in place keeps current.
func separateFileMounts(container string, vols []string) ([]string, error) {
	dirs := map[string]bool{}
	for _, v := range vols {
		src := strings.SplitN(v, ":", 2)[0]
		if info, err := os.Stat(src); err == nil && info.IsDir() {
			dirs[filepath.Clean(src)] = true
		}
	}
	out := make([]string, 0, len(vols))
	for i, v := range vols {
		parts := strings.SplitN(v, ":", 2)
		if len(parts) < 2 || !dirs[filepath.Dir(filepath.Clean(parts[0]))] {
			out = append(out, v)
			continue
		}
		link := filepath.Join(config.DataDir(), "apple-mounts", container, strconv.Itoa(i), filepath.Base(parts[0]))
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return nil, err
		}
		os.Remove(link) //nolint:errcheck
		if err := os.Link(parts[0], link); err != nil {
			return nil, fmt.Errorf("linking %s for Apple's runtime: %w", parts[0], err)
		}
		out = append(out, link+":"+parts[1])
	}
	return out, nil
}

// appleStartedAt reads a running Apple container's start time, which tells a
// config rewritten since apart from one it already runs on.
func appleStartedAt(name string) (time.Time, bool) {
	list, _ := appleList()
	for _, c := range list {
		if c.Configuration.ID != name || c.Status.State != "running" {
			continue
		}
		t, err := time.Parse(time.RFC3339, c.Status.StartedDate)
		return t, err == nil
	}
	return time.Time{}, false
}

// Apple has no restart policy, so lerd restarts a service whose container died,
// a stop by lerd removing it instead. Capped, so a crash loop does not spin.
const (
	appleHealMax    = 3
	appleHealWindow = 10 * time.Minute
)

var (
	appleHealMu     sync.Mutex
	appleHealTries  = map[string][]time.Time{}
	appleRestartFn  = podman.StartUnit
	appleHealLockFn = podman.TryLockLifecycle
)

// HealAppleUnits restarts each Apple unit whose container exists but stopped,
// and returns the ones it restarted.
func HealAppleUnits(now time.Time) []string {
	if !config.AppleContainers() || config.IsStopped() {
		return nil
	}
	// A start or stop in flight owns the containers; this tick leaves them to it.
	release, ok, err := appleHealLockFn()
	if err != nil || !ok {
		return nil
	}
	defer release()
	// One fresh listing serves the sweep; only a unit that reads as died is
	// checked again, so a stalled apiserver costs one timeout, not one per unit.
	forgetAppleList()
	var healed []string
	for _, name := range containerUnitNames("lerd-*") {
		if !isAppleUnit(name) || appleUnitState(name) != "failed" || !appleDied(name) || !appleHealAllowed(name, now) {
			continue
		}
		if appleRestartFn(name) == nil {
			healed = append(healed, name)
		}
	}
	return healed
}

// appleDied reads Apple afresh, so a container a stop removed a moment ago is
// not taken from a cached listing as one that crashed.
func appleDied(name string) bool {
	forgetAppleList()
	return appleUnitState(name) == "failed"
}

func appleHealAllowed(name string, now time.Time) bool {
	appleHealMu.Lock()
	defer appleHealMu.Unlock()
	recent := appleHealTries[name][:0]
	for _, t := range appleHealTries[name] {
		if now.Sub(t) < appleHealWindow {
			recent = append(recent, t)
		}
	}
	if len(recent) >= appleHealMax {
		appleHealTries[name] = recent
		return false
	}
	appleHealTries[name] = append(recent, now)
	return true
}

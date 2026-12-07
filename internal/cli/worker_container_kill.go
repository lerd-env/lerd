package cli

import (
	"strings"

	"github.com/geodro/lerd/internal/config"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
)

// A host worker whose command re-enters the container through lerd's shims
// leaves the real process behind when its unit stops: systemd kills the exec
// client on the host while the tool it started keeps running inside, holding
// whatever port it bound. The next start then fails outright for a worker on a
// pinned port, and drifts onto another port for one without, which is worse,
// since the vhost still proxies to the first.

// containerKillFn runs the sweep, a seam so the script can be tested without a
// container.
var containerKillFn = func(container, script string) {
	_ = podman.RunSilent("exec", container, "sh", "-c", script)
}

// unquoted strips the quoting a shell has already consumed by the time a
// command is a process. The unit runs `php -r 'work()'`; /proc/<pid>/cmdline
// holds `php -r work()`, so the two only compare after both lose their quotes.
func unquoted(v string) string {
	return strings.NewReplacer("'", "", `"`, "").Replace(v)
}

// killWorkerInContainer clears a stopped worker's leftovers from the site's
// runtime. Quiet by design: the worker is being stopped, and a container that
// is not running has nothing to clear.
func killWorkerInContainer(siteName, sitePath, workerName string) {
	if sitePath == "" || workerName == "" {
		return
	}
	site, err := config.FindSite(siteName)
	if err != nil || site == nil {
		return
	}
	fw, ok := config.GetFrameworkForDir(site.Framework, sitePath)
	if !ok || fw == nil {
		return
	}
	w, ok := fw.Workers[workerName]
	if !ok || !w.Host {
		return
	}
	command := resolveWorkerCommand(sitePath, workerName, w)
	if command == "" {
		return
	}
	version, err := phpDet.VersionForDir(sitePath)
	if err != nil {
		return
	}
	container := phpDet.FPMContainerForDir(sitePath, version)
	if container == "" || !podman.ContainerRunningQuiet(container) {
		return
	}
	unitName, _ := workerNames(siteName, sitePath, workerName)
	containerKillFn(container, inContainerReapSnippet(unitName, command, sitePath))
}

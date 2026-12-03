package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/atomicfile"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/linker"
	nodeDet "github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/podman"
	"github.com/spf13/cobra"
)

// Seams so a test installs through a fake mise.
var (
	ensureRuntimeMise = ensureMiseBinary
	runtimeMiseBin    = nodeDet.MiseBinary
)

// declaredRuntime is a runtime some installed definition needs, with the
// frameworks that need it.
type declaredRuntime struct {
	spec       *config.DevServerRuntime
	frameworks []string
}

// declaredRuntimes collects the runtimes the installed definitions declare, by
// mise tool (name@version), so two versions of one runtime stay apart. A
// definition whose runtime does not validate contributes none.
func declaredRuntimes() map[string]*declaredRuntime {
	out := map[string]*declaredRuntime{}
	for _, info := range config.ListFrameworksDetailed() {
		if info.DevServer == nil {
			continue
		}
		rt, err := info.DevServer.RuntimeSpec()
		if err != nil || rt == nil {
			continue
		}
		d, ok := out[rt.Tool()]
		if !ok {
			d = &declaredRuntime{spec: rt}
			out[rt.Tool()] = d
		}
		if !slices.Contains(d.frameworks, info.Label) {
			d.frameworks = append(d.frameworks, info.Label)
		}
	}
	return out
}

// runtimeInstalled reports whether any of the runtime's binaries is on the host.
func runtimeInstalled(rt *config.DevServerRuntime) bool {
	for _, b := range rt.Binary {
		if hostToolInstalled(b) {
			return true
		}
	}
	return false
}

// neededRuntime is the runtime to install when what a framework lacks on this
// host is one of its runtime's binaries; nil when nothing is missing or the
// missing program is something the runtime would not bring.
func neededRuntime(fw *config.Framework) *config.DevServerRuntime {
	if fw == nil || fw.DevServer == nil {
		return nil
	}
	rt, err := fw.DevServer.RuntimeSpec()
	if err != nil || rt == nil || runtimeInstalled(rt) {
		return nil
	}
	if missing := missingHostTool(fw); missing == "" || !slices.Contains(rt.Binary, missing) {
		return nil
	}
	return rt
}

// installRuntime installs a runtime an installed definition declares, globally
// through lerd's mise, then checks its binary resolves.
func installRuntime(name string, w io.Writer) error {
	d, err := resolveDeclaredRuntime(name)
	if err != nil {
		return err
	}
	if err := ensureRuntimeMise(w); err != nil {
		return err
	}
	mise := runtimeMiseBin()
	if mise == "" {
		return fmt.Errorf("mise is not installed, so %s cannot be installed", d.spec.DisplayName())
	}
	cmd := exec.Command(mise, "use", "-g", d.spec.Tool())
	cmd.Env = append(os.Environ(), "MISE_YES=1")
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mise use -g %s: %w", d.spec.Tool(), err)
	}
	if !runtimeInstalled(d.spec) {
		return fmt.Errorf("mise installed %s but %s is still not found", d.spec.Tool(), strings.Join(d.spec.Binary, " or "))
	}
	restartRuntimeSites(d.spec.Name)
	return nil
}

// resolveDeclaredRuntime finds the declared runtime a tool (rust@1.80) or a
// bare name (rust) means; a bare name declared at several versions must say which.
func resolveDeclaredRuntime(arg string) (*declaredRuntime, error) {
	all := declaredRuntimes()
	if d, ok := all[arg]; ok {
		return d, nil
	}
	var tools []string
	for tool, d := range all {
		if d.spec.Name == arg {
			tools = append(tools, tool)
		}
	}
	switch len(tools) {
	case 0:
		return nil, fmt.Errorf("no framework lerd knows declares a runtime named %q", arg)
	case 1:
		return all[tools[0]], nil
	}
	sort.Strings(tools)
	return nil, fmt.Errorf("%s is declared at more than one version, name one: %s", arg, strings.Join(tools, ", "))
}

// restartRuntimeSites starts again the dev servers that were failing for want
// of the runtime just installed, rewriting each unit first: its PATH only names
// toolchain dirs that existed when it was written, such as mise's shims.
var restartRuntimeSites = func(name string) {
	reg, err := config.LoadSites()
	if err != nil {
		return
	}
	for _, s := range reg.Sites {
		if !s.IsHostProxy() || s.Paused {
			continue
		}
		fw, ok := config.GetFrameworkForDirLocal(s.Framework, s.Path)
		if !ok || fw.DevServer == nil {
			continue
		}
		if rt, _ := fw.DevServer.RuntimeSpec(); rt == nil || rt.Name != name {
			continue
		}
		unit := config.HostProxyWorkerUnit(s.Name)
		if st, _ := podman.UnitStatus(unit); st != "activating" && st != "failed" {
			continue
		}
		proj, _ := config.LoadProjectConfig(s.Path)
		if proxy := config.ProjectProxy(s.Path, proj); proxy != nil {
			startHostProxyWorker(s, proxy)
		}
	}
}

// NewRuntimeInstallCmd returns the runtime:install command.
func NewRuntimeInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "runtime:install <name|name@version>",
		Short: "Install a language runtime a framework needs, through mise",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return installRuntime(args[0], cmd.OutOrStdout())
		},
	}
}

// NewRuntimeListCmd returns the runtime:list command.
func NewRuntimeListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "runtime:list",
		Short: "List the language runtimes the frameworks need, and which are installed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, r := range ListRuntimes() {
				state := "not installed"
				if r.Installed {
					state = "installed"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%-16s %-14s %s\n", r.Tool, state, strings.Join(r.Frameworks, ", "))
			}
			return nil
		},
	}
}

// RuntimeDeclared reports whether an installed definition declares the runtime.
func RuntimeDeclared(name string) bool {
	_, err := resolveDeclaredRuntime(name)
	return err == nil
}

// missingRuntime is the runtime a framework declares when none of its binaries
// is on the host, nil otherwise.
func missingRuntime(fw *config.Framework) *config.DevServerRuntime {
	if fw == nil || fw.DevServer == nil {
		return nil
	}
	rt, err := fw.DevServer.RuntimeSpec()
	if err != nil || rt == nil || runtimeInstalled(rt) {
		return nil
	}
	return rt
}

// MissingRuntime is missingRuntime for the framework a checkout runs.
func MissingRuntime(framework, path string) *config.DevServerRuntime {
	fw, ok := config.GetFrameworkForDirLocal(framework, path)
	if !ok {
		return nil
	}
	return missingRuntime(fw)
}

// ensureSiteRuntime is the link's EnsureRuntime: it asks to install a missing
// runtime where there is a terminal, and otherwise says what to run.
func ensureSiteRuntime(site config.Site, prompt linker.Prompter, r linker.Reporter) {
	fw, ok := config.GetFrameworkForDirLocal(site.Framework, site.Path)
	rt := missingRuntime(fw)
	if !ok || rt == nil {
		return
	}
	name := rt.DisplayName()
	if prompt == nil || !prompt.Confirm(fmt.Sprintf("%s needs %s, which is not installed. Install it with mise now?", fw.Label, name), true) {
		r.Warn("%s is not installed, so the dev server cannot start: run `lerd runtime:install %s`", name, rt.Tool())
		return
	}
	step := r.Step("installing " + name)
	var out bytes.Buffer
	if err := installRuntime(rt.Tool(), &out); err != nil {
		step.Fail(fmt.Errorf("%w\n%s", err, lastLines(out.String(), 10)))
		return
	}
	step.OK("")
}

// lastLines keeps the tail of a command's output for an error message.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// RuntimeInfo is a declared runtime as the dashboard lists it.
type RuntimeInfo struct {
	Tool       string   `json:"tool"`
	Name       string   `json:"name"`
	Label      string   `json:"label"`
	Installed  bool     `json:"installed"`
	Frameworks []string `json:"frameworks"`
	// Version is what lerd's mise installed; empty when the runtime came
	// some other way, which lerd then leaves the user to update.
	Version         string `json:"version"`
	Latest          string `json:"latest"`
	UpdateAvailable bool   `json:"update_available"`
}

// runtimeMiseQuery runs a read-only mise command; a seam so tests answer it.
var runtimeMiseQuery = func(args ...string) ([]byte, error) {
	mise := runtimeMiseBin()
	if mise == "" {
		return nil, fmt.Errorf("mise is not installed")
	}
	// latest asks the network, and a dashboard page waits on this.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, mise, args...).Output()
}

// miseInstalledVersion is the newest version lerd's mise holds within what the
// definition pins, "" when it holds none. A pin of 1.80 only counts 1.80.x, so
// a newer line installed for another definition is not read as this one's.
func miseInstalledVersion(rt *config.DevServerRuntime) string {
	out, err := runtimeMiseQuery("ls", "--installed", "--json", rt.Name)
	if err != nil {
		return ""
	}
	var rows []struct {
		Version   string `json:"version"`
		Installed bool   `json:"installed"`
	}
	if json.Unmarshal(out, &rows) != nil {
		return ""
	}
	v := ""
	// mise lists oldest first.
	pin := rt.Version
	if pin == "latest" {
		pin = ""
	}
	for _, r := range rows {
		if r.Installed && (pin == "" || r.Version == pin || strings.HasPrefix(r.Version, pin+".")) {
			v = r.Version
		}
	}
	return v
}

// miseLatestVersion is the newest release mise would install for the runtime
// as the definition pins it.
func miseLatestVersion(rt *config.DevServerRuntime) (string, error) {
	query := rt.Name
	if rt.Version != "" && rt.Version != "latest" {
		query = rt.Tool()
	}
	out, err := runtimeMiseQuery("latest", query)
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", fmt.Errorf("no release found")
	}
	return v, nil
}

// ListRuntimes returns the runtimes the installed definitions declare, by tool.
func ListRuntimes() []RuntimeInfo {
	_ = refreshRuntimeLatest(false)
	latest := readRuntimeReleases().Latest
	all := declaredRuntimes()
	out := make([]RuntimeInfo, 0, len(all))
	for tool, d := range all {
		info := RuntimeInfo{
			Tool:       tool,
			Name:       d.spec.Name,
			Label:      d.spec.DisplayName(),
			Installed:  runtimeInstalled(d.spec),
			Frameworks: d.frameworks,
			Version:    miseInstalledVersion(d.spec),
		}
		if info.Version != "" {
			info.Latest = latest[tool]
			info.UpdateAvailable = info.Latest != "" && nodeDet.VersionLess(info.Version, info.Latest)
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tool < out[j].Tool })
	return out
}

// CheckRuntimes asks mise for the newest release of each runtime past the
// saved answer. A failure leaves the last answer in place and is the caller's
// to report.
func CheckRuntimes() ([]RuntimeInfo, error) {
	if err := refreshRuntimeLatest(true); err != nil {
		return nil, err
	}
	return ListRuntimes(), nil
}

// The newest releases mise reports are kept for a day, as Node's are, and a
// failed lookup is held back an hour so an offline host does not wait on it.
const (
	runtimeReleaseTTL        = 24 * time.Hour
	runtimeReleaseRetryAfter = time.Hour
)

var runtimeReleaseMu sync.Mutex

type runtimeReleaseCache struct {
	CheckedAt time.Time         `json:"checked_at"`
	Latest    map[string]string `json:"latest"`
}

func runtimeReleaseFile() string {
	return filepath.Join(config.CacheDir(), "runtime-releases.json")
}

func readRuntimeReleases() runtimeReleaseCache {
	var c runtimeReleaseCache
	if data, err := os.ReadFile(runtimeReleaseFile()); err == nil {
		_ = json.Unmarshal(data, &c)
	}
	return c
}

func writeRuntimeReleases(c runtimeReleaseCache) {
	data, err := json.Marshal(c)
	if err != nil {
		return
	}
	path := runtimeReleaseFile()
	config.GuardRealWrite(path)
	if os.MkdirAll(filepath.Dir(path), 0o755) == nil {
		_, _ = atomicfile.WriteIfChanged(path, data, 0o644)
	}
}

// refreshRuntimeLatest asks mise for every runtime lerd's mise installed, when
// the saved answer is older than a day or force is set.
func refreshRuntimeLatest(force bool) error {
	runtimeReleaseMu.Lock()
	defer runtimeReleaseMu.Unlock()
	cache := readRuntimeReleases()
	if !force && time.Since(cache.CheckedAt) < runtimeReleaseTTL {
		return nil
	}
	latest := map[string]string{}
	var failed error
	for tool, d := range declaredRuntimes() {
		if miseInstalledVersion(d.spec) == "" {
			continue
		}
		v, err := miseLatestVersion(d.spec)
		if err != nil {
			failed = fmt.Errorf("mise latest %s: %w", tool, err)
			break
		}
		latest[tool] = v
	}
	if failed != nil {
		if !force {
			cache.CheckedAt = time.Now().Add(runtimeReleaseRetryAfter - runtimeReleaseTTL)
			writeRuntimeReleases(cache)
		}
		return failed
	}
	writeRuntimeReleases(runtimeReleaseCache{CheckedAt: time.Now(), Latest: latest})
	return nil
}

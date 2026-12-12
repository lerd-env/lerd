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
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/geodro/lerd/internal/atomicfile"
	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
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
	// binaries joins every declaring definition's programs, which may differ.
	binaries []string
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
		for _, b := range rt.Binary {
			if !slices.Contains(d.binaries, b) {
				d.binaries = append(d.binaries, b)
			}
		}
	}
	return out
}

// runtimeProgram is the first declared program found on the host and where,
// or the first declared one with no path when none is.
func runtimeProgram(d *declaredRuntime) (binary, path string) {
	for _, b := range d.binaries {
		if p, ok := hostToolPath(b); ok {
			return b, p
		}
	}
	if len(d.binaries) > 0 {
		return d.binaries[0], ""
	}
	return "", ""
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
	unlock, err := lockRuntimes()
	if err != nil {
		return err
	}
	defer unlock()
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
	forgetRuntimeReleases()
	return nil
}

// removeRuntime drops a runtime lerd's mise installed from mise's global
// config, which prunes it unless another config still asks for it. It refuses
// while a linked site runs on it, or when it came some other way.
func removeRuntime(name string, w io.Writer) error {
	d, err := resolveDeclaredRuntime(name)
	if err != nil {
		return err
	}
	unlock, err := lockRuntimes()
	if err != nil {
		return err
	}
	defer unlock()
	if err := refuseWhileSitesRun(d, ""); err != nil {
		return err
	}
	if miseInstalledVersion(d.spec) == "" {
		return fmt.Errorf("%s was installed outside lerd, so lerd leaves it alone", d.spec.DisplayName())
	}
	mise := runtimeMiseBin()
	if mise == "" {
		return fmt.Errorf("mise is not installed, so %s cannot be removed", d.spec.DisplayName())
	}
	// By name, since the default may be a version picked on the page; mise then
	// prunes every version of it no other config asks for.
	for _, args := range [][]string{{"unuse", "-g", d.spec.Name}, {"reshim"}} {
		cmd := exec.Command(mise, args...)
		cmd.Env = append(os.Environ(), "MISE_YES=1")
		cmd.Stdout, cmd.Stderr = w, w
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("mise %s: %w", strings.Join(args, " "), err)
		}
	}
	if v := miseInstalledVersion(d.spec); v != "" {
		return fmt.Errorf("mise's global config still asks for %s %s", d.spec.DisplayName(), v)
	}
	return nil
}

// setRuntimeDefault makes a version mise already holds the global default,
// the one a project without its own pin runs.
func setRuntimeDefault(name, version string) error {
	d, err := resolveDeclaredRuntime(name)
	if err != nil {
		return err
	}
	unlock, err := lockRuntimes()
	if err != nil {
		return err
	}
	defer unlock()
	if !slices.Contains(miseOtherVersions(d.spec, ""), version) {
		return fmt.Errorf("mise holds no %s %s", d.spec.DisplayName(), version)
	}
	// Outside the definition's pin the page could not show it as lerd's default.
	if pin := d.spec.Version; pin != "" && pin != "latest" && version != pin && !strings.HasPrefix(version, pin+".") {
		return fmt.Errorf("%s is pinned to %s, so %s cannot be its default", d.spec.DisplayName(), pin, version)
	}
	mise := runtimeMiseBin()
	if mise == "" {
		return fmt.Errorf("mise is not installed")
	}
	out, err := exec.Command(mise, "use", "-g", d.spec.Name+"@"+version).CombinedOutput()
	if err != nil {
		return fmt.Errorf("mise use -g %s@%s: %w\n%s", d.spec.Name, version, err, lastLines(string(out), 5))
	}
	return nil
}

// refuseWhileSitesRun errs while a linked site runs on the runtime, or only on
// version when one is given, or when the sites cannot be read to tell.
func refuseWhileSitesRun(d *declaredRuntime, version string) error {
	all, err := runtimeSites(declaredRuntimes())
	if err != nil {
		return fmt.Errorf("cannot tell which sites run %s, so it stays: %w", d.spec.DisplayName(), err)
	}
	using := siteDomains(all[d.spec.Tool()])
	if version != "" {
		u := runtimeUsage(d, all[d.spec.Tool()], miseInstalledVersion(d.spec), miseOtherVersions(d.spec, ""))
		using = append(u.sites[version], u.worktrees[version]...)
	}
	if len(using) > 0 {
		return fmt.Errorf("cannot remove %s, linked sites run on it: %s", strings.TrimSpace(d.spec.DisplayName()+" "+version), strings.Join(using, ", "))
	}
	return nil
}

// dropNotActivatedWarning passes mise's output through line by line, minus its
// "installed but not activated" warning and the mise use advice under it,
// which would undo installing beside the default.
func dropNotActivatedWarning(w io.Writer) io.Writer { return &notActivatedFilter{w: w} }

type notActivatedFilter struct {
	w        io.Writer
	partial  []byte
	dropping bool
}

func (f *notActivatedFilter) Write(p []byte) (int, error) {
	f.partial = append(f.partial, p...)
	for {
		i := bytes.IndexByte(f.partial, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := string(f.partial[:i+1])
		f.partial = f.partial[i+1:]
		switch {
		case strings.Contains(line, "but not activated"):
			f.dropping = true
			continue
		case f.dropping && (strings.HasPrefix(line, "To install and activate") || strings.HasPrefix(strings.TrimSpace(line), "mise use ")):
			continue
		}
		f.dropping = false
		if _, err := io.WriteString(f.w, line); err != nil {
			return len(p), err
		}
	}
}

// runtimeVersionPattern is what a version typed on the page may be: 3.3,
// 1.82.0, 3.4.0-preview1. It always starts with a digit, so never a flag.
var runtimeVersionPattern = regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]*$`)

// installRuntimeVersion installs a version through mise beside the others,
// leaving the default as it is; 3.3 means the newest 3.3.x.
func installRuntimeVersion(name, version string, w io.Writer) error {
	d, err := resolveDeclaredRuntime(name)
	if err != nil {
		return err
	}
	if !runtimeVersionPattern.MatchString(version) || strings.Contains(version, "..") {
		return fmt.Errorf("%q is not a version", version)
	}
	unlock, err := lockRuntimes()
	if err != nil {
		return err
	}
	defer unlock()
	if err := ensureRuntimeMise(w); err != nil {
		return err
	}
	mise := runtimeMiseBin()
	if mise == "" {
		return fmt.Errorf("mise is not installed, so %s cannot be installed", d.spec.DisplayName())
	}
	cmd := exec.Command(mise, "install", d.spec.Name+"@"+version)
	cmd.Env = append(os.Environ(), "MISE_YES=1")
	cmd.Stdout = dropNotActivatedWarning(w)
	cmd.Stderr = cmd.Stdout
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mise install %s@%s: %w", d.spec.Name, version, err)
	}
	for _, v := range miseOtherVersions(d.spec, "") {
		if v == version || strings.HasPrefix(v, version+".") {
			// mise warns that no config selects it yet, which is the point here.
			forgetRuntimeReleases()
			fmt.Fprintf(w, "\n%s %s is installed beside the default. Pick it as the default on the runtime's page, or with lerd runtime:use %s %s, or pin it in a project's .tool-versions.\n", d.spec.DisplayName(), v, d.spec.Name, v)
			return nil
		}
	}
	return fmt.Errorf("mise installed nothing for %s %s", d.spec.DisplayName(), version)
}

// removeRuntimeVersion uninstalls one version mise holds besides lerd's
// default, such as one a project pinned; the default goes through removeRuntime.
func removeRuntimeVersion(name, version string, w io.Writer) error {
	d, err := resolveDeclaredRuntime(name)
	if err != nil {
		return err
	}
	unlock, err := lockRuntimes()
	if err != nil {
		return err
	}
	defer unlock()
	if version == miseInstalledVersion(d.spec) {
		return fmt.Errorf("%s %s is the default, remove the runtime instead", d.spec.DisplayName(), version)
	}
	if !slices.Contains(miseOtherVersions(d.spec, ""), version) {
		return fmt.Errorf("mise holds no %s %s", d.spec.DisplayName(), version)
	}
	if err := refuseWhileSitesRun(d, version); err != nil {
		return err
	}
	mise := runtimeMiseBin()
	if mise == "" {
		return fmt.Errorf("mise is not installed")
	}
	for _, args := range [][]string{{"uninstall", d.spec.Name + "@" + version}, {"reshim"}} {
		cmd := exec.Command(mise, args...)
		cmd.Env = append(os.Environ(), "MISE_YES=1")
		cmd.Stdout, cmd.Stderr = w, w
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("mise %s: %w", strings.Join(args, " "), err)
		}
	}
	if slices.Contains(miseOtherVersions(d.spec, ""), version) {
		return fmt.Errorf("mise still holds %s %s", d.spec.DisplayName(), version)
	}
	return nil
}

// restartSiteDevServer restarts a running dev server so it starts on the
// version its folder now resolves; a seam so tests skip systemd.
var restartSiteDevServer = func(s config.Site) {
	if !s.IsHostProxy() || s.Paused {
		return
	}
	unit := config.HostProxyWorkerUnit(s.Name)
	if st, _ := podman.UnitStatus(unit); st == "active" || st == "activating" {
		_ = podman.RestartUnit(unit)
	}
}

// setSiteRuntimeVersion pins a version mise holds in the site's .tool-versions,
// or with version "" drops the pin so the site runs the default again.
func setSiteRuntimeVersion(domain, name, version string) error {
	d, err := resolveDeclaredRuntime(name)
	if err != nil {
		return err
	}
	unlock, err := lockRuntimes()
	if err != nil {
		return err
	}
	defer unlock()
	all, err := runtimeSites(declaredRuntimes())
	if err != nil {
		return err
	}
	ref, err := config.FindSiteByRef(domain)
	if err != nil {
		return fmt.Errorf("no site named %s is linked", domain)
	}
	i := slices.IndexFunc(all[d.spec.Tool()], func(s config.Site) bool { return s.Name == ref.Name })
	if i < 0 {
		return fmt.Errorf("%s does not run on %s", domain, d.spec.DisplayName())
	}
	site := all[d.spec.Tool()][i]
	if version != "" && !slices.Contains(miseOtherVersions(d.spec, ""), version) {
		return fmt.Errorf("mise holds no %s %s", d.spec.DisplayName(), version)
	}
	mise := runtimeMiseBin()
	if mise == "" {
		return fmt.Errorf("mise is not installed")
	}
	file := filepath.Join(site.Path, ".tool-versions")
	// --no-prune: a version leaving one site may still be the default or another's.
	args := []string{"unuse", "--no-prune", "--path", file, d.spec.Name}
	if version != "" {
		args = []string{"use", "--path", file, d.spec.Name + "@" + version}
	}
	if version != "" || fileExists(file) {
		if out, err := exec.Command(mise, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("mise %s: %w\n%s", strings.Join(args, " "), err, lastLines(string(out), 5))
		}
	}
	if data, err := os.ReadFile(file); err == nil && strings.TrimSpace(string(data)) == "" {
		_ = os.Remove(file)
	}
	restartSiteDevServer(site)
	return nil
}

// lockRuntimes serialises runtime installs and removals across the CLI, the
// dashboard and link, which all edit mise's global config.
func lockRuntimes() (unlock func(), err error) {
	if err := os.MkdirAll(config.RunDir(), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(config.RunDir(), "runtimes.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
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
		Use:   "runtime:install <name|name@version> [version]",
		Short: "Install a language runtime a framework needs through mise, or another version of it",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 2 {
				return installRuntimeVersion(args[0], args[1], cmd.OutOrStdout())
			}
			return installRuntime(args[0], cmd.OutOrStdout())
		},
	}
}

// NewRuntimeRemoveCmd returns the runtime:remove command.
func NewRuntimeRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "runtime:remove <name|name@version> [installed-version]",
		Short: "Remove a language runtime lerd installed through mise, or one other version of it, when no site runs on it",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 2 {
				return removeRuntimeVersion(args[0], args[1], cmd.OutOrStdout())
			}
			return removeRuntime(args[0], cmd.OutOrStdout())
		},
	}
}

// NewRuntimeUseCmd returns the runtime:use command.
func NewRuntimeUseCmd() *cobra.Command {
	var site string
	cmd := &cobra.Command{
		Use:   "runtime:use <name> <version|default>",
		Short: "Make an installed version of a language runtime the global default, or one site's with --site",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if site != "" {
				v := args[1]
				if v == "default" {
					v = ""
				}
				return setSiteRuntimeVersion(site, args[0], v)
			}
			return setRuntimeDefault(args[0], args[1])
		},
	}
	cmd.Flags().StringVar(&site, "site", "", "pin the version in this site's .tool-versions instead, by name or domain (default drops the pin)")
	return cmd
}

// SetRuntimeDefault is setRuntimeDefault for the dashboard.
func SetRuntimeDefault(name, version string) error { return setRuntimeDefault(name, version) }

// SetSiteRuntimeVersion is setSiteRuntimeVersion for the dashboard.
func SetSiteRuntimeVersion(domain, name, version string) error {
	return setSiteRuntimeVersion(domain, name, version)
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
	// Sites are the domains of the linked sites whose framework runs on it.
	Sites []string `json:"sites"`
	// Version is what lerd's mise installed; empty when the runtime came
	// some other way, which lerd then leaves the user to update.
	Version         string `json:"version"`
	Latest          string `json:"latest"`
	UpdateAvailable bool   `json:"update_available"`
	// OtherVersions are what mise holds for projects' own configs.
	OtherVersions []string `json:"other_versions"`
	// Binary is the program the runtime is known by, Path where it was found.
	Binary string `json:"binary"`
	Path   string `json:"path"`
	// SitesByVersion files each site under the version mise resolves in its folder.
	SitesByVersion map[string][]string `json:"sites_by_version"`
	// Lines are the release lines mise offers, newest first, for the install dropdown.
	Lines []string `json:"lines"`
	// SitePins is each site domain that pins a version itself.
	SitePins map[string]string `json:"site_pins"`
	// WorktreesByVersion is the worktrees pinning a version, which hold its removal back.
	WorktreesByVersion map[string][]string `json:"worktrees_by_version"`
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

// miseInstalledVersion is the newest version mise's global config, the one
// install writes, holds within the definition's pin; a project's own pin is
// not lerd's. A pin of 1.80 only counts 1.80.x.
func miseInstalledVersion(rt *config.DevServerRuntime) string {
	out, err := runtimeMiseQuery("ls", "--global", "--installed", "--json", rt.Name)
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

// miseOtherVersions is every version mise holds of the runtime besides own,
// the ones projects' own mise configs keep, oldest first as mise lists them.
func miseOtherVersions(rt *config.DevServerRuntime, own string) []string {
	out, err := runtimeMiseQuery("ls", "--installed", "--json", rt.Name)
	if err != nil {
		return nil
	}
	var rows []struct {
		Version   string `json:"version"`
		Installed bool   `json:"installed"`
	}
	if json.Unmarshal(out, &rows) != nil {
		return nil
	}
	var vs []string
	for _, r := range rows {
		if r.Installed && r.Version != own && !slices.Contains(vs, r.Version) {
			vs = append(vs, r.Version)
		}
	}
	return vs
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

// runtimeSites maps each runtime tool to the linked sites that run on it,
// paused ones included since unpausing needs it. An error means a site could
// not be read, so the map may miss one.
func runtimeSites(all map[string]*declaredRuntime) (map[string][]config.Site, error) {
	out := map[string][]config.Site{}
	reg, err := config.LoadSites()
	if err != nil {
		return out, err
	}
	var readErr error
	for _, s := range reg.Sites {
		if s.Ignored {
			continue
		}
		tools, err := siteRuntimes(s, all)
		if err != nil {
			readErr = fmt.Errorf("reading %s: %w", s.PrimaryDomain(), err)
		}
		for _, tool := range tools {
			out[tool] = append(out[tool], s)
		}
	}
	return out, readErr
}

// runtimeMiseCurrent is the version mise resolves for the runtime in a
// checkout and the config that sets it; a seam so tests answer it.
var runtimeMiseCurrent = func(dir, name string) (version, source string) {
	mise := runtimeMiseBin()
	if mise == "" {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, mise, "ls", "--current", "--json", name)
	cmd.Dir = dir
	out, _ := cmd.Output()
	var rows []struct {
		Version string `json:"version"`
		Source  struct {
			Path string `json:"path"`
		} `json:"source"`
	}
	if json.Unmarshal(out, &rows) != nil || len(rows) == 0 {
		return "", ""
	}
	return rows[0].Version, rows[0].Source.Path
}

// runtimeUse is where each site and its served worktrees run a runtime.
type runtimeUse struct {
	sites     map[string][]string // version -> site domains, a pin or the default
	worktrees map[string][]string // version -> worktree domains pinning it
	pins      map[string]string   // site domain -> the version it pins itself
}

// runtimeUsage files each site under the version it runs, as Node's lists do:
// its own pin when mise holds it, otherwise the default. A worktree counts
// only when it pins a version itself, since otherwise it runs what its site does.
func runtimeUsage(d *declaredRuntime, sites []config.Site, def string, held []string) runtimeUse {
	u := runtimeUse{sites: map[string][]string{}, worktrees: map[string][]string{}, pins: map[string]string{}}
	pinnedIn := func(dir string) (string, bool) {
		v, src := runtimeMiseCurrent(dir, d.spec.Name)
		return v, src != "" && strings.HasPrefix(src, dir+string(os.PathSeparator))
	}
	for _, s := range sites {
		v, pinned := pinnedIn(s.Path)
		if pinned {
			u.pins[s.PrimaryDomain()] = v
		}
		if !slices.Contains(held, v) {
			v = def
		}
		u.sites[v] = append(u.sites[v], s.PrimaryDomain())
		wts, _ := gitpkg.ServableWorktrees(s.Path, s.PrimaryDomain())
		for _, wt := range wts {
			if v, pinned := pinnedIn(wt.Path); pinned {
				u.worktrees[v] = append(u.worktrees[v], wt.Domain)
			}
		}
	}
	return u
}

func siteDomains(sites []config.Site) []string {
	out := make([]string, 0, len(sites))
	for _, s := range sites {
		out = append(out, s.PrimaryDomain())
	}
	return out
}

// siteRuntimes is the runtimes a site runs on: the one its framework declares,
// and any whose programs its dev server or worker commands call, so a project
// that only names `cargo run` in .lerd.yaml still counts toward Rust.
func siteRuntimes(s config.Site, all map[string]*declaredRuntime) ([]string, error) {
	tools := map[string]bool{}
	cmds := []string{s.HostCommand}
	proj, projErr := config.LoadProjectConfig(s.Path)
	if fw, ok := config.GetFrameworkForDirLocal(s.Framework, s.Path); ok {
		if fw.DevServer != nil {
			if rt, _ := fw.DevServer.RuntimeSpec(); rt != nil {
				tools[rt.Tool()] = true
			}
		}
		for _, w := range fw.Workers {
			cmds = append(cmds, w.Command)
		}
	}
	if proj != nil {
		for _, w := range proj.CustomWorkers {
			cmds = append(cmds, w.Command)
		}
		if proxy := config.ProjectProxy(s.Path, proj); proxy != nil {
			cmds = append(cmds, proxy.Command)
		}
	}
	called := commandPrograms(cmds)
	for tool, d := range all {
		for _, b := range d.binaries {
			if called[b] {
				tools[tool] = true
			}
		}
	}
	out := make([]string, 0, len(tools))
	for tool := range tools {
		out = append(out, tool)
	}
	sort.Strings(out)
	return out, projErr
}

// commandPrograms is the base name of every word in the commands. No shell
// parsing, so no wrapper or path hides a program; a stray match, such as an
// argument named like one, only holds a removal back.
func commandPrograms(cmds []string) map[string]bool {
	out := map[string]bool{}
	for _, c := range cmds {
		words := strings.FieldsFunc(c, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._+-/", r)
		})
		for _, w := range words {
			out[filepath.Base(w)] = true
		}
	}
	return out
}

// ListRuntimes returns the runtimes the installed definitions declare, by tool.
func ListRuntimes() []RuntimeInfo {
	_ = refreshRuntimeLatest(false)
	releases := readRuntimeReleases()
	latest := releases.Latest
	all := declaredRuntimes()
	// The page shows what it could read; removal is what refuses on an error.
	sites, _ := runtimeSites(all)
	out := make([]RuntimeInfo, 0, len(all))
	for tool, d := range all {
		info := RuntimeInfo{
			Tool:       tool,
			Name:       d.spec.Name,
			Label:      d.spec.DisplayName(),
			Installed:  runtimeInstalled(d.spec),
			Frameworks: d.frameworks,
			Sites:      siteDomains(sites[tool]),
			Version:    miseInstalledVersion(d.spec),
		}
		info.OtherVersions = miseOtherVersions(d.spec, info.Version)
		info.Binary, info.Path = runtimeProgram(d)
		info.Lines = releases.Lines[tool]
		u := runtimeUsage(d, sites[tool], info.Version, append([]string{info.Version}, info.OtherVersions...))
		info.SitesByVersion, info.WorktreesByVersion, info.SitePins = u.sites, u.worktrees, u.pins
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
	CheckedAt time.Time           `json:"checked_at"`
	Latest    map[string]string   `json:"latest"`
	Lines     map[string][]string `json:"lines"`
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
	// A cache from before lines were kept is refreshed at once, not a day later.
	if !force && time.Since(cache.CheckedAt) < runtimeReleaseTTL && cache.Lines != nil {
		return nil
	}
	latest := map[string]string{}
	lines := map[string][]string{}
	var failed error
	listed := true
	for tool, d := range declaredRuntimes() {
		if out, err := runtimeMiseQuery("ls-remote", d.spec.Name); err == nil {
			lines[tool] = releaseLines(strings.Fields(string(out)))
		} else {
			listed = false
		}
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
		// The lines still came in; only the latest waits for the retry.
		cache.Lines = lines
		if !force {
			cache.CheckedAt = time.Now().Add(runtimeReleaseRetryAfter - runtimeReleaseTTL)
		}
		writeRuntimeReleases(cache)
		return failed
	}
	checked := time.Now()
	// A list mise could not give, offline or before mise is set up, is asked
	// for again within the hour rather than kept empty for a day.
	if !listed {
		checked = checked.Add(runtimeReleaseRetryAfter - runtimeReleaseTTL)
	}
	writeRuntimeReleases(runtimeReleaseCache{CheckedAt: checked, Latest: latest, Lines: lines})
	return nil
}

// forgetRuntimeReleases drops the saved release lists after an install, which
// may have just set mise up, so the next look asks it afresh.
func forgetRuntimeReleases() {
	runtimeReleaseMu.Lock()
	defer runtimeReleaseMu.Unlock()
	_ = os.Remove(runtimeReleaseFile())
}

// stableVersionPattern is a plain release: digits and dots, no rc, dev or build.
var stableVersionPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+$`)

// releaseLines groups releases into the lines the install dropdown offers,
// newest first. A runtime whose majors reach 10 moves by majors, as Node's do;
// one still on a low major moves by minors (Go 1.27, Python 3.14, Ruby 4.0).
func releaseLines(versions []string) []string {
	var stable []string
	for _, v := range versions {
		if stableVersionPattern.MatchString(v) {
			stable = append(stable, v)
		}
	}
	if len(stable) == 0 {
		return nil
	}
	sort.Slice(stable, func(i, j int) bool { return nodeDet.VersionLess(stable[j], stable[i]) })
	parts := 2
	if major, _ := strconv.Atoi(strings.SplitN(stable[0], ".", 2)[0]); major >= 10 {
		parts = 1
	}
	var lines []string
	for _, v := range stable {
		line := strings.Join(strings.SplitN(v, ".", 3)[:parts], ".")
		if !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
		if len(lines) == 8 {
			break
		}
	}
	return lines
}

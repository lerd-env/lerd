package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/download"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/origin"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/store"
	lerdUpdate "github.com/geodro/lerd/internal/update"
	"github.com/spf13/cobra"
)

// githubDownloadBases returns release-asset download bases in priority order,
// read live. Overridden in tests to point at an httptest server.
var githubDownloadBases = origin.ReleaseDownloadBases

// NewUpdateCmd returns the update command.
func NewUpdateCmd(currentVersion string) *cobra.Command {
	var beta, rollback bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update Lerd to the latest release",
		RunE: func(_ *cobra.Command, _ []string) error {
			if rollback {
				if err := rollbackSupported(); err != nil {
					return err
				}
				return runRollback()
			}
			return runUpdate(currentVersion, beta)
		},
	}
	cmd.Flags().BoolVar(&beta, "beta", false, "Update to the latest pre-release build")
	cmd.Flags().BoolVar(&rollback, "rollback", false, "Revert to the previously installed version")
	cmd.MarkFlagsMutuallyExclusive("beta", "rollback")
	return cmd
}

func runUpdate(currentVersion string, beta bool) error {
	feedback.Begin()
	feedback.Line("checking for updates")

	var latest string
	var err error
	if beta {
		latest, err = lerdUpdate.FetchLatestPrerelease()
		if err != nil {
			return fmt.Errorf("could not fetch latest pre-release: %w", err)
		}
	} else {
		// Not --beta, but an install already on a beta keeps following the beta
		// line here too, so `lerd update` is the same command for both.
		latest, err = lerdUpdate.LatestFor(currentVersion)
		if err != nil {
			return fmt.Errorf("could not fetch latest version: %w", err)
		}
	}

	// Strip "v" prefix and any git-describe suffix (e.g. "-dirty", "-5-gabcdef")
	// so local dev builds compare cleanly against release tags. Preserve semver
	// pre-release suffixes like "-beta.1".
	cur := lerdUpdate.StripGitDescribe(lerdUpdate.StripV(currentVersion))
	lat := lerdUpdate.StripV(latest)

	if !lerdUpdate.VersionGreaterThan(lat, cur) {
		feedback.Done("already on latest v" + cur)
		if self, err := selfPath(); err == nil {
			if err := restoreLerdExe(self, latest); err != nil {
				feedback.Warn("%v", err)
			}
		}
		return nil
	}

	feedback.Note("current v" + cur + " · latest " + feedback.Val("v"+lat))

	// Show what's new between the current and latest version.
	feedback.Line("what's new")
	changelog, _ := lerdUpdate.FetchChangelog(cur, lat)
	summary := lerdUpdate.SummarizeChangelog(changelog)
	if summary != "" {
		for _, line := range strings.Split(summary, "\n") {
			fmt.Println("  " + line)
		}
	} else {
		fmt.Printf("  %s/tag/v%s\n", origin.ReleaseBaseURLs()[0], lat)
	}

	// A Homebrew-managed binary lives under a Cellar prefix; self-replacing it
	// would fight `brew`, so defer to it. Curl-installed binaries (the default
	// on macOS now) live in ~/.local/bin and self-update like Linux does below.
	// The formula ships Linux bottles, so Linuxbrew counts the same way, which
	// is also how uninstall already treats it.
	if self, err := selfPath(); err == nil && isHomebrewManaged(self) {
		fmt.Printf("\nThis is a Homebrew install. To update, run:\n\n  brew upgrade lerd\n\n")
		return nil
	}

	// A deb/rpm install lives under /usr and is owned by the package manager;
	// self-replacing it would fight apt/dnf, so defer to them.
	if self, err := selfPath(); err == nil && isSystemPackageManaged(self) {
		fmt.Printf("\nThis lerd is managed by your system package manager (%s).\nUpdate it with:\n\n  %s\n\n", self, packageManagerUpdateHint(self))
		return nil
	}

	// Ask for confirmation.
	if !feedback.Confirm("Update to v"+lat+"?", true) {
		feedback.Line("update cancelled")
		return nil
	}

	self, err := selfPath()
	if err != nil {
		return err
	}

	// Back up current binary for rollback.
	backupBinary(self, currentVersion)

	dl := feedback.Start("downloading lerd v" + lat)
	extracted, cleanup, err := downloadUpdate(latest)
	if err != nil {
		dl.Fail(err)
		return err
	}
	defer cleanup()
	dl.OK("")

	// Atomically replace lerd.
	tmp := self + ".tmp"
	if err := copyFile(filepath.Join(extracted, "lerd"), tmp, 0755); err != nil {
		return fmt.Errorf("writing update: %w", err)
	}
	if err := os.Rename(tmp, self); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("replacing binary: %w", err)
	}

	// Also replace the binaries shipped beside lerd that this release includes.
	for _, name := range companionBinaries() {
		if err := replaceCompanion(filepath.Join(extracted, name), filepath.Join(filepath.Dir(self), name)); err != nil {
			feedback.Warn("updating %s: %v", name, err)
		}
	}
	if releaseLacksLerdExe(extracted) {
		feedback.Warn("v%s came without lerd.exe, so lerd wsl:setup cannot set up the Windows side", lat)
	}

	// Update the cache so lerd status / doctor stop showing a stale notice.
	lerdUpdate.WriteUpdateCache(lat)

	feedback.Done("lerd updated to v" + lat)
	feedback.Line("applying infrastructure changes")
	fmt.Println()

	// Re-exec the new binary with `install` to reapply quadlet files,
	// DNS config, sysctl, etc. lerd install is idempotent. Pass
	// --from-update so the install pass honours the saved DNS choice
	// silently instead of re-prompting the user.
	installCmd := exec.Command(self, "install", "--from-update")
	installCmd.Stdout = os.Stdout
	installCmd.Stderr = os.Stderr
	installCmd.Stdin = os.Stdin
	if err := installCmd.Run(); err != nil {
		return err
	}

	// The install pass above already refreshed the global and per-project AI
	// skills, so calling them again here only wrote every file a second time.

	// Offer MinIO → RustFS migration if legacy data directory exists and the
	// minio container is still running (skip if already migrated to RustFS).
	minioRunning, _ := podman.ContainerRunning("lerd-minio")
	if _, err := os.Stat(config.DataSubDir("minio")); err == nil && minioRunning {
		if feedback.Confirm("MinIO detected — migrate to RustFS?", false) {
			if err := runMinioMigrate(nil, nil); err != nil {
				feedback.Warn("migration failed: %v", err)
			}
		}
	}

	// FPM rebuild, container starts and the lerd-ui / lerd-watcher / tray
	// restarts onto the swapped binary all happen inside `lerd install`, so we
	// don't repeat them here.

	if feedback.Interactive() {
		fmt.Printf("\nWhat's new in v%s (you had v%s):\n\n", lat, cur)
		if summary != "" {
			for _, line := range strings.Split(summary, "\n") {
				fmt.Println(line)
			}
		} else {
			fmt.Printf("  %s/tag/v%s\n", origin.ReleaseBaseURLs()[0], lat)
		}
	}

	return nil
}

// storeFrameworkTarget is one definition to fetch: a framework name and the
// major version of its yaml, empty for a legacy unversioned file.
type storeFrameworkTarget struct{ name, version string }

// installedStoreFrameworkTargets lists the definitions already cached on disk.
func installedStoreFrameworkTargets() []storeFrameworkTarget {
	entries, err := os.ReadDir(config.StoreFrameworksDir())
	if err != nil {
		return nil
	}
	var targets []storeFrameworkTarget
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".yaml")
		var t storeFrameworkTarget
		if at := strings.Index(base, "@"); at != -1 {
			t.name = base[:at]
			t.version = base[at+1:]
		} else {
			t.name = base
		}
		targets = append(targets, t)
	}
	return targets
}

// publishedStoreFrameworkTargets lists every definition the store's cached index
// publishes. A fresh machine has nothing on disk to refresh, so without this the
// whole catalogue only arrives one definition at a time, as projects that need
// each one turn up.
func publishedStoreFrameworkTargets(idx *store.Index) []storeFrameworkTarget {
	idx = resolveStoreIndex(idx)
	if idx == nil {
		return nil
	}
	var targets []storeFrameworkTarget
	for _, e := range idx.Frameworks {
		for _, v := range e.Versions {
			targets = append(targets, storeFrameworkTarget{name: e.Name, version: v})
		}
	}
	return targets
}

// refreshStoreFrameworks fetches every definition the store publishes, plus any
// already cached here that it no longer does, so users pick up schema additions
// (per_worktree, etc.) without waiting for the 24h staleness check in
// GetFrameworkForDir to expire, and a just-installed machine holds the same
// catalogue an established one does rather than only the built-ins. idx is the
// index the caller has already fetched; nil reads the cached copy.
func refreshStoreFrameworks(idx *store.Index) {
	idx = resolveStoreIndex(idx)
	targets := append(frameworkRefreshTargets(idx), packageRefreshTargets(idx)...)
	if len(targets) == 0 {
		return
	}
	// One line for the whole catalogue: a machine holding every framework the
	// store publishes plus the package layer is dozens of fetches, and a line
	// each buries the rest of the install in a wall nobody reads.
	bar := feedback.StartProgress(fmt.Sprintf("refreshing %d store definition%s", len(targets), pluralS(len(targets))), len(targets))
	runStoreRefresh(store.NewClient(), targets, bar)
	bar.Done(storeRefreshTally(bar.Completed(), bar.Failures()))
}

// runStoreRefresh pulls every target, a bounded number at a time, reporting each
// outcome on the progress line. A definition fetch is nearly all round trip, so
// a whole catalogue done one at a time is minutes of waiting for nothing.
func runStoreRefresh(client *store.Client, targets []storeRefreshTarget, bar *feedback.Progress) {
	slot := make(chan struct{}, store.FetchConcurrency)
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		slot <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slot }()
			if err := t.fetch(client); err != nil {
				bar.Failed(t.label, err.Error())
				return
			}
			bar.Step(t.label)
		}()
	}
	wg.Wait()
}

// storeRefreshTarget is one file to pull from the store, named for the progress
// line and carrying the fetch that gets it.
type storeRefreshTarget struct {
	label string
	fetch func(*store.Client) error
}

func storeRefreshTally(refreshed, failed int) string {
	out := fmt.Sprintf("%d refreshed", refreshed)
	if failed > 0 {
		out += fmt.Sprintf(", %d failed", failed)
	}
	return out
}

// resolveStoreIndex returns the index the caller already fetched, or the cached
// copy, or a fresh one. Nil only when nothing on disk and nothing upstream can
// say what the store publishes.
func resolveStoreIndex(idx *store.Index) *store.Index {
	if idx != nil {
		return idx
	}
	// No cache to read: this is the fresh machine the seeding is for, or a run
	// whose earlier index fetch failed. Ask the store, so a network that has come
	// back since still fills the catalogue on this run.
	cached, err := store.CachedIndex()
	if err == nil {
		return cached
	}
	fetched, err := store.NewClient().RefreshIndex()
	if err != nil {
		return nil
	}
	return fetched
}

// packageRefreshTargets lists the package layer the store publishes, so a
// machine that has just installed resolves a package's workers and commands
// offline the same way it resolves a framework's.
func packageRefreshTargets(idx *store.Index) []storeRefreshTarget {
	if idx == nil {
		return nil
	}
	var targets []storeRefreshTarget
	for _, entry := range idx.Packages {
		for _, version := range store.PackageVersions(entry) {
			name, version := entry.Name, version
			targets = append(targets, storeRefreshTarget{
				label: store.PackageLabel(name, version),
				fetch: func(c *store.Client) error {
					_, err := c.FetchPackage(name, version)
					return err
				},
			})
		}
	}
	return targets
}

// frameworkRefreshTargets lists every definition the store publishes plus any
// already cached here that it no longer does.
func frameworkRefreshTargets(idx *store.Index) []storeRefreshTarget {
	seen := map[storeFrameworkTarget]bool{}
	var defs []storeFrameworkTarget
	for _, t := range append(publishedStoreFrameworkTargets(idx), installedStoreFrameworkTargets()...) {
		if seen[t] {
			continue
		}
		seen[t] = true
		defs = append(defs, t)
	}
	sort.Slice(defs, func(i, j int) bool {
		if defs[i].name != defs[j].name {
			return defs[i].name < defs[j].name
		}
		return frameworkVersionOrder(defs[i].version) < frameworkVersionOrder(defs[j].version)
	})
	targets := make([]storeRefreshTarget, 0, len(defs))
	for _, d := range defs {
		d := d
		label := d.name
		if d.version != "" {
			label = d.name + "@" + d.version
		}
		targets = append(targets, storeRefreshTarget{
			label: label,
			fetch: func(c *store.Client) error {
				fw, err := c.FetchFramework(d.name, d.version)
				if err != nil {
					return err
				}
				return config.SaveStoreFramework(fw)
			},
		})
	}
	return targets
}

// frameworkVersionOrder sorts a definition's major version numerically, so the
// listing reads laravel@10 before laravel@13 rather than in string order. An
// unversioned file has no number and sorts first, ahead of every major.
func frameworkVersionOrder(version string) int {
	if version == "" {
		return -1
	}
	n, err := strconv.Atoi(version)
	if err != nil {
		return 0
	}
	return n
}

// Seams for the refresh/reconcile pair, swapped in tests so the order between
// them can be asserted without a network fetch or a systemd reload.
var (
	refreshPresetsFn    = refreshStorePresets
	reconcileServicesFn = reconcileCustomServices
)

// refreshPresetsThenReconcile pulls the current store preset for every installed
// service and then re-renders the services those presets describe. The order is
// the point: the reconcile is what carries a store change into a running
// container, and running it against presets that have not been refreshed yet
// leaves the container a release behind while every surface that reads the
// preset directly has already moved on.
func refreshPresetsThenReconcile() {
	refreshPresetsFn()
	reconcileServicesFn()
}

// refreshStorePresets re-fetches the store preset backing every installed
// service so its definition and file mounts keep resolving offline after an
// upgrade, mirroring refreshStoreFrameworks. Best-effort: a failed fetch leaves
// the existing cached (or still-embedded) copy in place.
func refreshStorePresets() {
	customs, err := config.ListCustomServices()
	if err != nil {
		return
	}
	seen := map[string]bool{}
	var names []string
	for _, svc := range customs {
		if svc.Preset == "" || seen[svc.Preset] {
			continue
		}
		seen[svc.Preset] = true
		names = append(names, svc.Preset)
	}
	if len(names) == 0 {
		return
	}
	client := store.NewServiceClient()
	names = publishedByStore(client, names)
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	targets := make([]storeRefreshTarget, 0, len(names))
	for _, name := range names {
		targets = append(targets, storeRefreshTarget{
			label: name,
			fetch: func(c *store.Client) error {
				_, err := c.FetchServicePreset(name)
				return err
			},
		})
	}
	bar := feedback.StartProgress(fmt.Sprintf("refreshing %d service preset%s", len(names), pluralS(len(names))), len(names))
	runStoreRefresh(client, targets, bar)
	bar.Done(storeRefreshTally(bar.Completed(), bar.Failures()))
}

// publishedByStore narrows names to the presets the service store actually
// carries. The built-in presets ship embedded and were never pushed to the
// store, so fetching one is a guaranteed 404 that reads as a broken update. An
// index the store cannot serve leaves nothing to refresh: the cached and
// embedded copies keep serving either way.
func publishedByStore(client *store.Client, names []string) []string {
	idx, err := client.FetchServiceIndex()
	if err != nil {
		return nil
	}
	published := make(map[string]bool, len(idx.Services))
	for _, e := range idx.Services {
		published[e.Name] = true
	}
	var out []string
	for _, name := range names {
		if published[name] {
			out = append(out, name)
		}
	}
	return out
}

// refreshGlobalMCPSkills re-writes the user-scope skill, rules, and guidelines
// files when lerd MCP is registered globally, so the AI's description of
// available tools stays aligned with the newly installed binary. Also heals
// the Claude Code MCP registration: an install after an uninstall (or a
// Claude config migration) can lose the `claude mcp add` entry while the
// marker files remain; re-run the idempotent add so lerd shows up again.
func refreshGlobalMCPSkills() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	if !mcpEnabledGlobally(home) {
		return
	}
	feedback.Header("Refreshing global AI skills")
	if err := RefreshGlobalAISkills(home, true); err != nil {
		feedback.Warn("could not refresh global AI skills: %v", err)
	}
	if sweepLegacySharedAIMCP(home) {
		feedback.Note("cleaned ~/" + legacySharedAIMCP + " (no longer written)")
	}
	if !IsMCPGloballyRegistered() {
		feedback.Note("re-registering lerd with Claude Code (was missing)")
		ensureClaudeMCPRegistered()
	}
	refreshWindowsAIClients(true)
}

// refreshProjectMCPSkills re-writes per-project AI artefacts for every opted-in
// project (registered site or park subdir with a lerd marker). Projects whose
// content already matches stay untouched.
func refreshProjectMCPSkills() {
	paths := gatherProjectPaths()
	if len(paths) == 0 {
		return
	}

	opted := make([]string, 0, len(paths))
	for _, p := range paths {
		if ProjectHasLerdSkills(p) {
			opted = append(opted, p)
		}
	}
	if len(opted) == 0 {
		return
	}

	feedback.Header(fmt.Sprintf("Refreshing project AI skills (%d)", len(opted)))
	for _, p := range opted {
		s := feedback.Start(p)
		if err := RefreshProjectAISkills(p, false); err != nil {
			s.Fail(err)
			continue
		}
		s.OK("")
	}
}

// gatherProjectPaths lists registered sites plus immediate subdirs of parks.
// The park scan covers projects that were injected but never registered as
// lerd sites (e.g. non-PHP projects the user added by hand).
func gatherProjectPaths() []string {
	seen := make(map[string]struct{})
	add := func(p string) {
		if p == "" {
			return
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return
		}
		// Where /home links to /var/home a site is registered under one
		// spelling and parked under the other, and it is still one project.
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			abs = real
		}
		seen[abs] = struct{}{}
	}

	if reg, err := config.LoadSites(); err == nil {
		for _, s := range reg.Sites {
			add(s.Path)
		}
	}

	if cfg, err := config.LoadGlobal(); err == nil {
		for _, park := range cfg.ParkedDirectories {
			if park == "" {
				continue
			}
			parkAbs, err := filepath.Abs(park)
			if err != nil {
				continue
			}
			entries, err := os.ReadDir(parkAbs)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				add(filepath.Join(parkAbs, e.Name()))
			}
		}
	}

	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	return out
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// mcpEnabledGlobally reports whether the user opted into global MCP at some
// point. Checks (a) Claude Code user-scope registration and (b) the lerd-owned
// marker files written by mcp:enable-global. The marker check lets us detect
// users who enabled globally without Claude Code (Cursor-only, Junie-only) and
// users whose `claude` CLI is temporarily unavailable.
func mcpEnabledGlobally(home string) bool {
	return IsMCPGloballyRegistered() || MCPGlobalConfigured(home)
}

// MCPGlobalConfigured reports whether mcp:enable-global's marker files are in
// place. It reads files only, never the claude CLI, so the dashboard can ask on
// every settings load without starting a process.
func MCPGlobalConfigured(home string) bool {
	markers := []string{
		globalContextPath(home, filepath.Join(claudeSkills, "lerd", "SKILL.md")),
		filepath.Join(home, cursorSkills, "lerd", "SKILL.md"),
		filepath.Join(home, junieSkills, "lerd", "SKILL.md"),
		filepath.Join(home, agentsSkills, "lerd", "SKILL.md"),
		filepath.Join(home, ".cursor", "rules", "lerd.mdc"), // written by an older lerd
	}
	for _, p := range markers {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// downloadReleaseBinary downloads and extracts the release archive for the
// current platform. Returns the path to the extracted binary and a cleanup func.
// downloadReleaseBinary downloads and extracts the release archive for the
// current platform. Returns the path to the extracted directory and a cleanup func.
func downloadReleaseBinary(version string) (string, func(), error) {
	arch := runtime.GOARCH // "amd64" or "arm64"
	ver := stripV(version)
	if !lerdUpdate.ValidTag(ver) {
		return "", func() {}, fmt.Errorf("refusing unsafe release version %q", version)
	}

	filename := fmt.Sprintf("lerd_%s_%s_%s.tar.gz", ver, runtime.GOOS, arch)

	tmp, err := os.MkdirTemp("", "lerd-update-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { os.RemoveAll(tmp) }

	archive := filepath.Join(tmp, filename)
	if err := downloadArchive(ver, filename, archive); err != nil {
		cleanup()
		return "", func() {}, err
	}

	cmd := exec.Command("tar", "--no-same-owner", "-xzf", archive, "-C", tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("extract failed: %w\n%s", err, out)
	}

	if _, err := os.Stat(filepath.Join(tmp, "lerd")); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("binary not found in archive")
	}
	return tmp, cleanup, nil
}

// updateMarkerAsset names the release asset only `lerd update` fetches. Its
// GitHub download count separates updates from new installs per archive, and
// native Linux from WSL, which download the same one.
func updateMarkerAsset(goos, goarch string, wsl bool) string {
	if wsl {
		goos = "wsl"
	}
	return "update-" + goos + "-" + goarch + ".txt"
}

// downloadArchive fetches the release archive, trying each download base in
// order until one succeeds, and returns an aggregated error if none do.
func downloadArchive(ver, filename, archive string) error {
	var errs []string
	for _, base := range githubDownloadBases() {
		url := fmt.Sprintf("%s/v%s/%s", base, ver, filename)
		if err := download.File(context.Background(), url, archive, 0644, io.Discard); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", url, err))
			continue
		}
		return nil
	}
	return fmt.Errorf("download failed: %s", strings.Join(errs, "; "))
}

// downloadUpdate downloads the release lerd update moves to and counts it with
// the update marker. Restoring lerd.exe downloads the same archive uncounted.
func downloadUpdate(version string) (string, func(), error) {
	extracted, cleanup, err := downloadReleaseBinary(version)
	if err == nil {
		fetchUpdateMarker(version)
	}
	return extracted, cleanup, err
}

// fetchUpdateMarker requests the marker from each base until one serves it and
// ignores every failure: a release cut before the marker existed has none, and
// counting must never block an update.
func fetchUpdateMarker(version string) {
	client := &http.Client{Timeout: 5 * time.Second}
	asset := updateMarkerAsset(runtime.GOOS, runtime.GOARCH, platform.Current.WindowsSide)
	for _, base := range githubDownloadBases() {
		resp, err := client.Get(fmt.Sprintf("%s/v%s/%s", base, stripV(version), asset))
		if err != nil {
			continue
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode < 300 {
			return
		}
	}
}

// isHomebrewManaged reports whether the resolved binary path lives inside a
// Homebrew Cellar, in which case `lerd update` defers to `brew upgrade` rather
// than self-replacing files brew owns.
func isHomebrewManaged(path string) bool {
	return strings.Contains(path, "/Cellar/")
}

// isSystemPackageManaged reports whether the binary lives under a system prefix
// owned by a package manager. lerd's own installers use ~/.local/bin, so a
// binary under /usr came from a deb/rpm/pacman package and one under /nix/store
// from Nix; those are updated by their manager, not by self-replacing files it
// owns.
func isSystemPackageManaged(path string) bool {
	if strings.HasPrefix(path, "/nix/store/") {
		return true
	}
	for _, prefix := range packagedPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// lookPath is a seam for tests.
var lookPath = exec.LookPath

// systemPackageManagers maps a package manager binary to the commands that
// update and remove a packaged lerd, in detection order.
var systemPackageManagers = []struct{ bin, update, remove string }{
	{"apt", "sudo apt upgrade", "sudo apt remove lerd"},
	// Before dnf: atomic Fedora ships both, and layered packages are managed
	// by rpm-ostree there, not dnf.
	{"rpm-ostree", "rpm-ostree upgrade", "rpm-ostree uninstall lerd"},
	{"dnf", "sudo dnf upgrade lerd", "sudo dnf remove lerd"},
	{"pacman", "sudo pacman -Syu lerd", "sudo pacman -R lerd"},
	{"zypper", "sudo zypper update lerd", "sudo zypper remove lerd"},
}

// packageManagerUpdateHint names the command that updates a package-managed
// lerd: Nix is recognised by the binary path, everything else by the first
// known package manager present on the system.
func packageManagerUpdateHint(self string) string {
	if strings.HasPrefix(self, "/nix/store/") {
		return "nix profile upgrade lerd    (or rebuild your NixOS configuration)"
	}
	if isHomebrewManaged(self) {
		return "brew upgrade lerd"
	}
	for _, pm := range systemPackageManagers {
		if _, err := lookPath(pm.bin); err == nil {
			return pm.update
		}
	}
	return "your system package manager's upgrade command"
}

// packageManagerRemoveHint is the removal counterpart of
// packageManagerUpdateHint.
func packageManagerRemoveHint(self string) string {
	if strings.HasPrefix(self, "/nix/store/") {
		return "nix profile remove lerd    (or your NixOS configuration)"
	}
	if isHomebrewManaged(self) {
		return "brew uninstall lerd"
	}
	for _, pm := range systemPackageManagers {
		if _, err := lookPath(pm.bin); err == nil {
			return pm.remove
		}
	}
	return "your system package manager"
}

func selfPath() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("could not determine executable path: %w", err)
	}
	self, err = filepath.EvalSymlinks(self)
	if err != nil {
		return "", fmt.Errorf("could not resolve executable path: %w", err)
	}
	return self, nil
}

func copyFile(src, dest string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, in)
	return err
}

func stripV(v string) string { return lerdUpdate.StripV(v) }

// companionBinaries ship beside lerd in a release: the tray, and on WSL lerd.exe,
// its Windows side, which wsl:setup and lerd install copy out.
func companionBinaries() []string {
	if platform.Current.WindowsSide {
		return []string{"lerd-tray", "lerd.exe"}
	}
	return []string{"lerd-tray"}
}

// replaceCompanion swaps src in for dst. An archive without src is not an
// error, since not every architecture ships every companion.
func replaceCompanion(src, dst string) error {
	if _, err := os.Stat(src); err != nil {
		return nil
	}
	tmp := dst + ".tmp"
	if err := copyFile(src, tmp, 0755); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// fetchRelease downloads a release archive. Seam for tests.
var fetchRelease = downloadReleaseBinary

// lerdExeMissing reports whether a WSL install lacks the lerd.exe wsl:setup
// copies out to Windows.
func lerdExeMissing(self string) bool {
	if !platform.Current.WindowsSide {
		return false
	}
	_, err := os.Stat(filepath.Join(filepath.Dir(self), "lerd.exe"))
	return err != nil
}

// releaseLacksLerdExe reports whether a WSL install got an extracted release
// without lerd.exe. It reads the archive because an older copy on disk would
// otherwise pass for the new one.
func releaseLacksLerdExe(extracted string) bool {
	if !platform.Current.WindowsSide {
		return false
	}
	_, err := os.Stat(filepath.Join(extracted, "lerd.exe"))
	return err != nil
}

// restoreLerdExe puts back a missing lerd.exe from the release, which is the
// only place it ships: it has no asset of its own, it rides in the Linux archive.
func restoreLerdExe(self, latest string) error {
	if !lerdExeMissing(self) {
		return nil
	}
	if isHomebrewManaged(self) || isSystemPackageManaged(self) {
		return fmt.Errorf("lerd.exe is missing and %s belongs to a package manager, so lerd update cannot add it; install lerd with the installer for the Windows side", self)
	}
	dl := feedback.Start("restoring lerd.exe")
	extracted, cleanup, err := fetchRelease(latest)
	if err != nil {
		dl.Fail(err)
		return fmt.Errorf("restoring lerd.exe: %w", err)
	}
	defer cleanup()
	if releaseLacksLerdExe(extracted) {
		err := fmt.Errorf("release %s has no lerd.exe for this architecture", latest)
		dl.Fail(err)
		return err
	}
	dst := filepath.Join(filepath.Dir(self), "lerd.exe")
	if err := replaceCompanion(filepath.Join(extracted, "lerd.exe"), dst); err != nil {
		dl.Fail(err)
		return fmt.Errorf("restoring lerd.exe: %w", err)
	}
	dl.OK("")
	return nil
}

// backupBinary copies the current binary and version to backup locations for rollback.
func backupBinary(self, currentVersion string) {
	if err := copyFile(self, config.BackupBinaryFile(), 0755); err != nil {
		feedback.Warn("could not back up binary for rollback: %v", err)
		return
	}

	for _, name := range companionBinaries() {
		path := filepath.Join(filepath.Dir(self), name)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		if err := copyFile(path, config.BackupCompanionFile(name), 0755); err != nil {
			feedback.Warn("could not back up %s: %v", name, err)
		}
	}

	os.WriteFile(config.BackupVersionFile(), []byte(lerdUpdate.StripV(currentVersion)), 0644) //nolint:errcheck
}

// runRollback restores the previously backed-up binary.
func runRollback() error {
	bakPath := config.BackupBinaryFile()
	if _, err := os.Stat(bakPath); os.IsNotExist(err) {
		return fmt.Errorf("no backup found — rollback is only available after a successful update")
	}

	prevVersion := "unknown"
	if data, err := os.ReadFile(config.BackupVersionFile()); err == nil {
		prevVersion = strings.TrimSpace(string(data))
	}

	self, err := selfPath()
	if err != nil {
		return err
	}

	feedback.Header(fmt.Sprintf("Rolling back to v%s", prevVersion))

	// Atomically replace lerd.
	tmp := self + ".tmp"
	if err := copyFile(bakPath, tmp, 0755); err != nil {
		return fmt.Errorf("restoring backup: %w", err)
	}
	if err := os.Rename(tmp, self); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("replacing binary: %w", err)
	}

	for _, name := range companionBinaries() {
		replaceCompanion(config.BackupCompanionFile(name), filepath.Join(filepath.Dir(self), name))
	}

	// Remove backup files so you can't double-rollback.
	os.Remove(bakPath)
	for _, name := range companionBinaries() {
		os.Remove(config.BackupCompanionFile(name))
	}
	os.Remove(config.BackupVersionFile())

	// Update the cache.
	lerdUpdate.WriteUpdateCache(prevVersion)

	// Recreate the network cleanly so the rolled-back binary's
	// `lerd install` starts from a known-good state. The current
	// binary's probe logic decides v4-only vs dual-stack; the old
	// binary's EnsureNetwork will accept whatever schema it finds.
	feedback.Line("Resetting lerd network for rollback")
	if attached, _, err := podman.RecreateNetwork("lerd", nil); err == nil {
		for _, c := range attached {
			_ = podman.StartUnit(c)
		}
	}

	// Old install daemon-reloads before WriteServiceUnit, so a leftover
	// Type=notify on disk pins the cache and the post-write Restart blocks
	// on sd_notify(READY=1) which the old binary never sends. Strip it so
	// the cache picks up Type=simple immediately.
	prepUserUnitsForRollback("lerd-ui.service", "lerd-watcher.service")
	prepDNSForRollback()

	feedback.Note(fmt.Sprintf("Rolled back to v%s, applying infrastructure changes...", prevVersion))

	// Re-exec the new binary with `install`, same as a normal update.
	installCmd := exec.Command(self, "install")
	installCmd.Stdout = os.Stdout
	installCmd.Stderr = os.Stderr
	installCmd.Stdin = os.Stdin
	return installCmd.Run()
}

// prepUserUnitsForRollback strips any "Type=notify" line from the named
// systemd user unit files on disk so the rolled-back binary's install
// flow does not restart them under a notify cache the old binary cannot
// satisfy.
func prepUserUnitsForRollback(units ...string) {
	for _, name := range units {
		path := filepath.Join(config.SystemdUserDir(), name)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		stripped := stripTypeNotify(string(data))
		if string(data) == stripped {
			continue
		}
		_ = os.WriteFile(path, []byte(stripped), 0644)
	}
}

// stripTypeNotify removes any line whose trimmed content is exactly
// "Type=notify" from a systemd unit file body.
func stripTypeNotify(content string) string {
	lines := strings.Split(content, "\n")
	out := lines[:0]
	for _, line := range lines {
		if strings.TrimSpace(line) == "Type=notify" {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

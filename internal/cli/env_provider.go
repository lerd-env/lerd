package cli

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/hostbin"
	"github.com/geodro/lerd/internal/tools"
)

// refreshProvidedEnv writes the tmpfs files the PHP prepend loads: the site's
// env_provider output, and per instance its own run then its values. A failed
// run, a refused one, or a file nothing provides is removed; approve is --yes.
func refreshProvidedEnv(site config.Site, approve bool) error {
	proj, err := config.LoadProjectConfig(site.Path)
	if err != nil {
		return fmt.Errorf("env_provider: reading .lerd.yaml: %w", err)
	}
	instances, _ := site.Instances()
	if (proj == nil || proj.EnvProvider == "") && len(instances) == 0 {
		dropSiteEnv(site.Name)
		return nil
	}
	if err := providedEnvSupported(); err != nil {
		return err
	}
	if !validProvidedEnvSite(site.Name) {
		return fmt.Errorf("env_provider: site name %q cannot name a provided env file", site.Name)
	}
	unlock, err := lockProvidedEnv(site.Name)
	if err != nil {
		return err
	}
	defer unlock()
	if proj == nil || proj.EnvProvider == "" {
		dropProvidedEnv(site.Name)
	}
	var failed []error
	if proj.EnvProvider != "" {
		if approve {
			if err := config.ApproveSiteCommand(site.Name, proj.EnvProvider); err != nil {
				return err
			}
		}
		if err := approveHostCommand(site.Name, proj.EnvProvider, "env_provider"); err != nil {
			dropSiteEnv(site.Name)
			return err
		}
		// Stale secrets would serve silently; a missing one fails loudly.
		if out, err := runEnvProvider(site, proj.EnvProvider, nil); err != nil {
			dropProvidedEnv(site.Name)
			failed = append(failed, err)
		} else if err := storeProvidedEnv(site.Name, append(providedEnvHeader(site), out...)); err != nil {
			return err
		}
	}
	keep := make([]string, 0, len(instances))
	for _, inst := range instances {
		values := site.InstanceValues(inst)
		var out []byte
		if proj.EnvProvider != "" {
			env := []string{"LERD_SITE=" + site.Name, "LERD_INSTANCE=" + inst.Name}
			for _, k := range slices.Sorted(maps.Keys(values)) {
				env = append(env, k+"="+values[k])
			}
			if out, err = runEnvProvider(site, proj.EnvProvider, env); err != nil {
				failed = append(failed, fmt.Errorf("instance %s: %w", inst.Name, err))
				continue
			}
		}
		key := config.ProvidedEnvKey(site.Name, inst.Name)
		if err := storeProvidedEnv(key, instanceEnvFile(providedEnvHeader(site), out, values)); err != nil {
			return err
		}
		keep = append(keep, key)
	}
	dropInstanceEnv(site.Name, keep)
	// Unlink and an edit never wait on a run, so one they overtook drops what it
	// wrote here; each saves its change before its own drop, so either order is safe.
	if !siteStillServed(site.Name) || !providerStillCurrent(site.Path, proj.EnvProvider) {
		dropSiteEnv(site.Name)
	}
	return errors.Join(failed...)
}

// dropSiteEnv removes every provided env file of the site, its instances' too.
func dropSiteEnv(siteName string) {
	dropProvidedEnv(siteName)
	dropInstanceEnv(siteName, nil)
}

// runEnvProvider runs the provider in the checkout and returns its stdout. The
// watcher runs it under a daemon's bare PATH, so the dirs hostbin knows a CLI
// is installed to follow the project's own.
func runEnvProvider(site config.Site, provider string, env []string) ([]byte, error) {
	var stdout bytes.Buffer
	cmd := exec.Command("/bin/sh", "-c", provider)
	cmd.Dir = site.Path
	path := strings.Join(append([]string{HostCommandPath(site.Path)}, hostbin.ExtraDirs()...), string(os.PathListSeparator))
	cmd.Env = append(append(os.Environ(), "PATH="+path), env...)
	cmd.Stdout = &stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("env_provider failed: %w", err)
	}
	return stdout.Bytes(), nil
}

// instanceEnvFile puts the instance's values after the provider's output, so
// the prepend, which keeps the last of a repeated key, lets lerd's win.
func instanceEnvFile(header, provided []byte, values map[string]string) []byte {
	b := bytes.NewBuffer(append(header, provided...))
	if len(provided) > 0 && provided[len(provided)-1] != '\n' {
		b.WriteByte('\n')
	}
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", "")
	for _, k := range slices.Sorted(maps.Keys(values)) {
		fmt.Fprintf(b, "%s=\"%s\"\n", k, quote.Replace(values[k]))
	}
	return b.Bytes()
}

// providerStillCurrent reports whether .lerd.yaml still names the command that
// ran. One that cannot be read proves nothing, so the file stays.
func providerStillCurrent(dir, ran string) bool {
	proj, err := config.LoadProjectConfig(dir)
	return err != nil || (proj != nil && proj.EnvProvider == ran)
}

// siteStillServed reports whether the registry still serves the site. One that
// cannot be read proves nothing, so the file stays.
func siteStillServed(name string) bool {
	reg, err := config.LoadSites()
	return err != nil || slices.ContainsFunc(reg.Sites, func(s config.Site) bool { return s.Name == name && !s.Ignored })
}

// lockProvidedEnv makes the site's provider runs take turns across the CLI, the
// dashboard and the watcher, from the run to its write or drop, so a slow run
// that fails cannot drop the file a newer one wrote meanwhile.
func lockProvidedEnv(siteName string) (unlock func(), err error) {
	if !validProvidedEnvSite(siteName) {
		return nil, fmt.Errorf("site name %q cannot name a lock file", siteName)
	}
	if err := os.MkdirAll(config.RunDir(), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(config.RunDir(), "provided-env-"+siteName+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// validProvidedEnvSite mirrors the prepend's check on LERD_SITE, so a name lerd
// writes is one PHP will read, and it is safe inside a path or a shell word.
func validProvidedEnvSite(name string) bool {
	if name == "" || strings.Contains(name, "..") {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// providedEnvHeader names the directories the file may be loaded from: the site
// and its worktrees, then lerd's tool directory, whose scripts count only when
// run from inside one. Any other script, whatever its LERD_SITE, loads nothing.
func providedEnvHeader(site config.Site) []byte {
	roots := []string{site.Path}
	if wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain()); len(wts) > 0 {
		for _, wt := range wts {
			roots = append(roots, wt.Path)
		}
	}
	var b bytes.Buffer
	for _, r := range roots {
		writeHeaderDir(&b, "root", r)
	}
	// After the roots: a prepend that predates this line stops reading there.
	// The directory itself only exists once a tool was fetched, so it is the
	// data dir that gets resolved.
	writeHeaderDir(&b, "tools", filepath.Join(config.CanonicalPath(config.DataDir()), filepath.Base(tools.PharDir())))
	return b.Bytes()
}

// writeHeaderDir writes dir under every spelling the PHP containers mount.
func writeHeaderDir(b *bytes.Buffer, key, dir string) {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	for _, spelling := range append([]string{dir}, homeSpellings(dir)...) {
		if spelling == "" || strings.ContainsAny(spelling, "\r\n") {
			continue
		}
		fmt.Fprintf(b, "#lerd-%s=%s\n", key, spelling)
	}
}

// homeSpellingsFn is config.HomeSpellings, swapped in tests for a fake /home.
var homeSpellingsFn = config.HomeSpellings

// homeSpellings returns path under every other spelling of $HOME the PHP
// containers mount, such as /home/<user> for /var/home/<user> on Bazzite, since
// a command run from one spelling never resolves to another inside them.
func homeSpellings(path string) []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	real := config.CanonicalPath(home)
	if !strings.HasPrefix(path, real+string(filepath.Separator)) {
		return nil
	}
	var out []string
	for _, h := range homeSpellingsFn(home) {
		if h != real {
			out = append(out, h+strings.TrimPrefix(path, real))
		}
	}
	return out
}

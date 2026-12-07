package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/geodro/lerd/internal/download"
)

const (
	desktopAppDownloadHint = "https://github.com/lerd-env/lerd-desktop/releases/latest"
	desktopDMGBase         = "https://github.com/lerd-env/lerd-desktop/releases/latest/download"
	desktopTeamID          = "ZY476R7D97"
	launcherBundleID       = "sh.lerd.launcher"
	// An Apple-issued certificate for Lerd's team. Matching the team in codesign's
	// printed output would also pass an ad hoc signature carrying it as identifier.
	desktopSignedBy = `anchor apple generic and certificate leaf[subject.OU] = "` + desktopTeamID + `"`
)

// Seams so a test runs the install without the network, hdiutil or /Applications.
var (
	macAppsDir      = "/Applications"
	fetchDesktopDMG = func(url, dest string) error {
		return download.File(context.Background(), url, dest, 0o644, os.Stdout)
	}
	runMacTool = func(name string, args ...string) ([]byte, error) {
		return exec.Command(name, args...).CombinedOutput()
	}
	bundleIDOf = func(app string) string {
		out, _ := runMacTool("/usr/libexec/PlistBuddy", "-c", "Print :CFBundleIdentifier", filepath.Join(app, "Contents", "Info.plist"))
		return strings.TrimSpace(string(out))
	}
)

func desktopAppAvailable() bool { return true }

// installDesktopApp copies the app out of its DMG into /Applications, or
// ~/Applications when that is not writable, as lerd never asks for root.
func installDesktopApp() error {
	dest := macAppsDir
	if !dirWritable(dest) {
		home, _ := os.UserHomeDir()
		dest = filepath.Join(home, "Applications")
	}
	app := filepath.Join(dest, "Lerd.app")
	// Only an empty slot or lerd's own launcher, which the app replaces.
	if _, err := os.Stat(app); err == nil && bundleIDOf(app) != launcherBundleID {
		return fmt.Errorf("%s is another application", app)
	}
	tmp, err := os.MkdirTemp("", "lerd-desktop-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	dmg, mnt := filepath.Join(tmp, "Lerd.dmg"), filepath.Join(tmp, "mnt")
	if err := fetchDesktopDMG(desktopDMGBase+"/Lerd-"+arch+".dmg", dmg); err != nil {
		return err
	}
	if out, err := runMacTool("hdiutil", "attach", "-nobrowse", "-readonly", "-quiet", "-mountpoint", mnt, dmg); err != nil {
		return fmt.Errorf("mounting the app: %v %s", err, out)
	}
	defer runMacTool("hdiutil", "detach", "-quiet", mnt) //nolint:errcheck
	return copySignedApp(filepath.Join(mnt, "Lerd.app"), dest, app)
}

// copySignedApp checks the signature first: Gatekeeper never sees a file lerd
// downloaded itself, so this is the only check the app gets.
func copySignedApp(src, dest, app string) error {
	if _, err := runMacTool("codesign", "--verify", "--deep", "--strict", "-R="+desktopSignedBy, src); err != nil {
		return fmt.Errorf("the downloaded app is not signed by Lerd, not installing it")
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	// Copied beside it first, so a copy that fails leaves the launcher in place,
	// into a folder of this run's own so an overlapping install has another.
	stage, err := os.MkdirTemp(dest, ".Lerd.app.partial-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	partial := filepath.Join(stage, "Lerd.app")
	if out, err := runMacTool("ditto", src, partial); err != nil {
		return fmt.Errorf("copying the app: %v %s", err, out)
	}
	if err := os.RemoveAll(app); err != nil {
		return err
	}
	if err := os.Rename(partial, app); err != nil {
		return err
	}
	// Registered now so lerd:// opens it, and the launcher step sees it.
	_, _ = runMacTool("/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister", "-f", app)
	return nil
}

func dirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".lerd-write-")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

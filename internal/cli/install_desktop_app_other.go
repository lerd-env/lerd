//go:build !darwin && !linux

package cli

import "errors"

const desktopAppDownloadHint = "https://github.com/lerd-env/lerd-desktop/releases/latest"

func desktopAppAvailable() bool { return false }

func installDesktopApp() error { return errors.New("no desktop app for this platform") }

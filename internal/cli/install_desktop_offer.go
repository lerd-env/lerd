package cli

import (
	"fmt"
	"os"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/desktopnotify"
	"github.com/geodro/lerd/internal/feedback"
)

// desktopAppOffer holds what offerDesktopApp needs from the machine, so the
// decision can be tested without a terminal, a download or the app.
type desktopAppOffer struct {
	scriptDeclined func() bool
	skip           func() bool
	declined       func() bool
	decline        func()
	ask            func(question string) (yes, answered bool)
	install        func() error
	setNative      func()
}

func defaultDesktopAppOffer() desktopAppOffer {
	return desktopAppOffer{
		scriptDeclined: func() bool { return os.Getenv("LERD_DESKTOP_APP_ASKED") == "declined" },
		skip:           desktopAppSkip,
		declined: func() bool {
			cfg, err := config.LoadGlobal()
			return err == nil && cfg.DesktopApp.Declined
		},
		decline: saveDesktopAppDeclined,
		ask:     askYesNo,
		install: installDesktopApp,
		setNative: func() {
			if err := runNotifyTarget(config.NotifyTargetNative); err != nil {
				feedback.Warn("could not switch notifications to the app: %v", err)
			}
		},
	}
}

// desktopAppSkip is true when there is nothing to offer: install.sh already
// asked (it passes LERD_DESKTOP_APP_ASKED), the app is there, or this machine
// cannot run it.
func desktopAppSkip() bool {
	return os.Getenv("LERD_DESKTOP_APP_ASKED") != "" || !desktopAppAvailable() || desktopAppInstalled() || desktopAppRegistered()
}

// desktopAppRegistered also counts an app installed system-wide, which the
// uninstall check leaves out as one it cannot remove.
var desktopAppRegistered = desktopnotify.AppInstalled

func saveDesktopAppDeclined() {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return
	}
	cfg.DesktopApp.Declined = true
	if err := config.SaveGlobal(cfg); err != nil {
		feedback.Warn("could not save the desktop app choice: %v", err)
	}
}

// offerDesktopApp asks on install and update whether to install the Lerd
// desktop app, until someone says no. Unattended runs never ask.
func offerDesktopApp(unattended bool, o desktopAppOffer) {
	if o.scriptDeclined() {
		o.decline()
		return
	}
	if unattended || o.skip() || o.declined() {
		return
	}
	yes, answered := o.ask("Install the Lerd desktop app, a dedicated window with native notifications?")
	if !answered {
		return
	}
	if !yes {
		o.decline()
		feedback.Note("not asking again, get it any time from " + desktopAppDownloadHint)
		return
	}
	step("Installing the Lerd desktop app")
	if err := o.install(); err != nil {
		fmt.Println()
		feedback.Warn("could not install the desktop app: %v, get it from %s", err, desktopAppDownloadHint)
		return
	}
	ok()
	o.setNative()
}

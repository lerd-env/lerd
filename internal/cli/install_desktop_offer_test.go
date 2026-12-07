package cli

import (
	"errors"
	"testing"
)

type desktopOfferRun struct {
	asked, declined, installed, native bool
}

func fakeDesktopOffer(r *desktopOfferRun, yes, answered bool, installErr error) desktopAppOffer {
	return desktopAppOffer{
		skip:           func() bool { return false },
		scriptDeclined: func() bool { return false },
		declined:       func() bool { return false },
		decline:        func() { r.declined = true },
		ask: func(string) (bool, bool) {
			r.asked = true
			return yes, answered
		},
		install: func() error {
			r.installed = true
			return installErr
		},
		setNative: func() { r.native = true },
	}
}

func TestOfferDesktopApp_InstallsAndGoesNativeOnYes(t *testing.T) {
	var r desktopOfferRun
	offerDesktopApp(false, fakeDesktopOffer(&r, true, true, nil))
	if !r.installed || !r.native || r.declined {
		t.Errorf("got %+v, want installed and native", r)
	}
}

func TestOfferDesktopApp_RemembersANo(t *testing.T) {
	var r desktopOfferRun
	offerDesktopApp(false, fakeDesktopOffer(&r, false, true, nil))
	if r.installed || !r.declined {
		t.Errorf("got %+v, want declined and nothing installed", r)
	}
}

// An EOF is not a no: nothing is saved, so the next interactive run asks again.
func TestOfferDesktopApp_UnansweredSavesNothing(t *testing.T) {
	var r desktopOfferRun
	offerDesktopApp(false, fakeDesktopOffer(&r, false, false, nil))
	if r.installed || r.declined {
		t.Errorf("got %+v, want nothing done", r)
	}
}

func TestOfferDesktopApp_FailedInstallLeavesNotificationsAlone(t *testing.T) {
	var r desktopOfferRun
	offerDesktopApp(false, fakeDesktopOffer(&r, true, true, errors.New("download failed")))
	if r.native || r.declined {
		t.Errorf("got %+v, want notifications untouched", r)
	}
}

func TestOfferDesktopApp_DoesNotAsk(t *testing.T) {
	cases := map[string]func(*desktopAppOffer){
		"skipped":  func(o *desktopAppOffer) { o.skip = func() bool { return true } },
		"declined": func(o *desktopAppOffer) { o.declined = func() bool { return true } },
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			var r desktopOfferRun
			o := fakeDesktopOffer(&r, true, true, nil)
			mod(&o)
			offerDesktopApp(false, o)
			if r.asked {
				t.Error("asked when it should not have")
			}
		})
	}
	t.Run("unattended", func(t *testing.T) {
		var r desktopOfferRun
		offerDesktopApp(true, fakeDesktopOffer(&r, true, true, nil))
		if r.asked {
			t.Error("asked on an unattended run")
		}
	})
}

// A no given to install.sh is saved by the lerd install it runs, so a later
// update does not ask again.
func TestOfferDesktopApp_SavesANoGivenToTheScript(t *testing.T) {
	var r desktopOfferRun
	o := fakeDesktopOffer(&r, true, true, nil)
	o.scriptDeclined = func() bool { return true }
	offerDesktopApp(false, o)
	if !r.declined || r.asked {
		t.Errorf("got %+v, want the no saved without asking", r)
	}
}

// install.sh asks on a fresh install before running lerd install, and says so.
func TestDesktopAppSkip_WhenTheScriptAlreadyAsked(t *testing.T) {
	t.Setenv("LERD_DESKTOP_APP_ASKED", "1")
	if !desktopAppSkip() {
		t.Error("want the question skipped once install.sh asked it")
	}
}

// A system-wide Flatpak is not one uninstall can remove, but it is installed,
// so the launcher already defers to it and install must not offer a second copy.
func TestDesktopAppSkip_WhenTheAppIsRegisteredSystemWide(t *testing.T) {
	t.Setenv("LERD_DESKTOP_APP_ASKED", "")
	prevInstalled, prevRegistered := desktopAppInstalled, desktopAppRegistered
	t.Cleanup(func() { desktopAppInstalled, desktopAppRegistered = prevInstalled, prevRegistered })
	desktopAppInstalled = func() bool { return false }
	desktopAppRegistered = func() bool { return true }
	if desktopAppAvailable() && !desktopAppSkip() {
		t.Error("want no offer while a system-wide app is registered")
	}
}

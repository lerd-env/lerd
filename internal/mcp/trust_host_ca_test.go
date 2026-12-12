package mcp

import (
	"errors"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// stubPHPDownloads installs PHP 8.4 and 8.5 with every base image local except
// those in missing.
func stubPHPDownloads(t *testing.T, missing map[string]bool) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	prevV, prevP, prevF := installedPHPFn, phpDownloadFn, frankenDownloadFn
	t.Cleanup(func() { installedPHPFn, phpDownloadFn, frankenDownloadFn = prevV, prevP, prevF })
	installedPHPFn = func() ([]string, error) { return []string{"8.4", "8.5"}, nil }
	describe := func(img string) podman.PendingDownload {
		return podman.PendingDownload{Image: img, Bytes: 300 << 20, Local: !missing[img]}
	}
	phpDownloadFn = func(v string) podman.PendingDownload { return describe("php-base:" + v) }
	frankenDownloadFn = func(v string) podman.PendingDownload { return describe("franken-base:" + v) }
}

// recordLerd stubs runLerdLongFn, failing the call whose first argument is failOn.
func recordLerd(t *testing.T, failOn string) *[]string {
	t.Helper()
	stubPHPDownloads(t, nil)
	var ran []string
	prev := runLerdLongFn
	t.Cleanup(func() { runLerdLongFn = prev })
	runLerdLongFn = func(_ bool, args ...string) (string, error) {
		ran = append(ran, strings.Join(args, " "))
		if args[0] == failOn {
			return "php:trust-host-ca needs the container runtime", errors.New("exit 1")
		}
		return "ok", nil
	}
	return &ran
}

func trustCall(t *testing.T, args map[string]any) (string, bool) {
	t.Helper()
	h, ok := groupDispatch["runtime"]["trust_host_ca"]
	if !ok {
		t.Fatal("runtime has no action trust_host_ca")
	}
	args["action"] = "trust_host_ca"
	res, _ := h(args)
	return toolText(res), resultIsError(res)
}

func TestTrustHostCA_turnsItOnAndRebuilds(t *testing.T) {
	ran := recordLerd(t, "")
	if text, isErr := trustCall(t, map[string]any{"mode": "on"}); isErr {
		t.Fatalf("error: %s", text)
	}
	if strings.Join(*ran, "; ") != "php:trust-host-ca on; php:rebuild" {
		t.Fatalf("ran %v", *ran)
	}
}

func TestTrustHostCA_aRefusalRebuildsNothing(t *testing.T) {
	ran := recordLerd(t, "php:trust-host-ca")
	text, isErr := trustCall(t, map[string]any{"mode": "off"})
	if !isErr || !strings.Contains(text, "container runtime") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
	if len(*ran) != 1 {
		t.Fatalf("ran %v after the refusal", *ran)
	}
}

func TestTrustHostCA_refusesAnUnknownMode(t *testing.T) {
	ran := recordLerd(t, "")
	if text, isErr := trustCall(t, map[string]any{"mode": "yes"}); !isErr || !strings.Contains(text, "on or off") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
	if len(*ran) != 0 {
		t.Fatalf("ran %v", *ran)
	}
}

func TestTrustHostCA_withoutAModeReportsTheSetting(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ran := recordLerd(t, "")
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.PHP.TrustHostCA = true }); err != nil {
		t.Fatal(err)
	}
	text, isErr := trustCall(t, map[string]any{})
	if isErr || !strings.HasPrefix(text, "on:") || len(*ran) != 0 {
		t.Fatalf("isErr=%v text=%q ran %v", isErr, text, *ran)
	}
}

func TestTrustHostCA_disclosesMissingImagesBeforeSavingAnything(t *testing.T) {
	ran := recordLerd(t, "")
	stubPHPDownloads(t, map[string]bool{"php-base:8.5": true, "franken-base:8.4": true})
	if err := config.AddSite(config.Site{Name: "oct", Domains: []string{"oct.test"}, Path: t.TempDir(), PHPVersion: "8.4", Runtime: "frankenphp"}); err != nil {
		t.Fatal(err)
	}
	text, isErr := trustCall(t, map[string]any{"mode": "on"})
	if !isErr || !strings.Contains(text, "php-base:8.5") || !strings.Contains(text, "franken-base:8.4") || strings.Contains(text, "php-base:8.4") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
	if len(*ran) != 0 {
		t.Fatalf("ran %v before the user agreed to the download", *ran)
	}
	if _, isErr := trustCall(t, map[string]any{"mode": "on", "confirm": true}); isErr || len(*ran) != 2 {
		t.Fatalf("confirm: isErr=%v ran %v", isErr, *ran)
	}
}

// php:rebuild skips paused and ignored FrankenPHP sites, so their images are
// never pulled and need no approval.
func TestTrustHostCA_skipsFrankenPHPSitesTheRebuildSkips(t *testing.T) {
	ran := recordLerd(t, "")
	stubPHPDownloads(t, map[string]bool{"franken-base:8.4": true})
	for _, s := range []config.Site{
		{Name: "paused", Domains: []string{"paused.test"}, Path: t.TempDir(), PHPVersion: "8.4", Runtime: "frankenphp", Paused: true},
		{Name: "ignored", Domains: []string{"ignored.test"}, Path: t.TempDir(), PHPVersion: "8.4", Runtime: "frankenphp", Ignored: true},
	} {
		if err := config.AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	if text, isErr := trustCall(t, map[string]any{"mode": "on"}); isErr || len(*ran) != 2 {
		t.Fatalf("isErr=%v text=%q ran %v", isErr, text, *ran)
	}
}

// The CLI's "run lerd php:rebuild" hint is stale once the rebuild has run, and
// an assistant reading it could rebuild every image again.
func TestTrustHostCA_doesNotAskForTheRebuildItRan(t *testing.T) {
	stubPHPDownloads(t, nil)
	prev := runLerdLongFn
	t.Cleanup(func() { runLerdLongFn = prev })
	runLerdLongFn = func(_ bool, args ...string) (string, error) {
		if args[0] == "php:trust-host-ca" {
			return "✓ PHP images will trust the root CAs this machine added, run 'lerd php:rebuild' to apply it now", nil
		}
		return "✓ PHP-FPM images rebuilt", nil
	}
	text, isErr := trustCall(t, map[string]any{"mode": "on"})
	if isErr || strings.Contains(text, "php:rebuild") || !strings.Contains(text, "rebuilt") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
}

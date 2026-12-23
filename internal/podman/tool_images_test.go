package podman

import (
	"regexp"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// S3 buckets used to be provisioned by running the minio client image, until
// Docker Hub stopped answering for it on every tag and a fresh install could
// not create a bucket at all. lerd speaks S3 itself now, so no tool image may
// carry a client whose registry lerd does not control.
func TestToolImagesCarryNoS3Client(t *testing.T) {
	for _, img := range ToolImages() {
		if strings.Contains(img, "minio") || strings.Contains(img, "rclone") {
			t.Errorf("tool image %q is an S3 client; S3 is served by the compiled-in client", img)
		}
	}
}

// stripe-cli 1.51 made listen refuse to start without an event selection, and
// :latest moved onto it under every install; a listener has to name its events
// on an image that knows the flag.
func TestStripeListenExecStart_NamesItsEventsOnAPinnedImage(t *testing.T) {
	useRuntimeConfig(t, "")
	got := StripeListenExecStart("lerd-stripe-shop", config.StripeAuth{APIKey: "sk_test_x"}, config.StripeForward{URL: "https://shop.test/stripe/webhook"})
	for _, want := range []string{
		" run --rm --replace --name lerd-stripe-shop --network host ",
		StripeCLIImage + " listen --api-key sk_test_x --forward-to https://shop.test/stripe/webhook --skip-verify --all-snapshot",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("ExecStart = %q, want it to contain %q", got, want)
		}
	}
	if strings.HasSuffix(StripeCLIImage, ":latest") {
		t.Errorf("StripeCLIImage = %q: an older image cached as :latest rejects --all-snapshot", StripeCLIImage)
	}
}

// A listener stopped before its container started leaves it in Created, where
// --rm never fires and lerd uninstall, which removes units, leaves it behind.
func TestStripeListenUnit_RemovesItsContainerOnStop(t *testing.T) {
	useRuntimeConfig(t, "")
	got := StripeListenUnit("shop", config.StripeAuth{APIKey: "sk_test_x"}, config.StripeForward{URL: "https://shop.test/stripe/webhook"})
	for _, want := range []string{
		"Description=Lerd Stripe Listener (shop)\n",
		"ExecStart=" + StripeListenExecStart("lerd-stripe-shop", config.StripeAuth{APIKey: "sk_test_x"}, config.StripeForward{URL: "https://shop.test/stripe/webhook"}) + "\n",
		"ExecStopPost=-" + PodmanBin() + " rm -f --ignore lerd-stripe-shop\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("unit = %q, want it to contain %q", got, want)
		}
	}
}

// A saved Stripe CLI project is read from the host's config folder, mounted
// unlabelled so SELinux lets the container use a folder under home.
func TestStripeListenExecStart_SignsInWithASavedProject(t *testing.T) {
	useRuntimeConfig(t, "")
	auth := config.StripeAuth{ProjectName: "acme", ConfigDir: "/home/dev/.config/stripe"}
	got := StripeListenExecStart("lerd-stripe-shop", auth, config.StripeForward{URL: "https://shop.test/stripe/webhook"})
	want := PodmanBin() + " run --rm --replace --name lerd-stripe-shop --network host " + UnitRunLogArgs() +
		strings.Join(HostMountRunArgs(), " ") +
		" -v /home/dev/.config/stripe:/root/.config/stripe " +
		StripeCLIImage + " listen --project-name acme" +
		" --forward-to https://shop.test/stripe/webhook --skip-verify --all-snapshot"
	if got != want {
		t.Errorf("ExecStart =\n%s\nwant\n%s", got, want)
	}
}

// Login writes the saved project into the host's Stripe CLI config folder,
// the same file the listener later mounts read-only.
func TestStripeLoginArgs_SavesIntoTheHostConfig(t *testing.T) {
	got := strings.Join(StripeLoginArgs("/home/dev/.config/stripe", "acme"), " ")
	want := "run --rm -it " + strings.Join(HostMountRunArgs(), " ") +
		" -v /home/dev/.config/stripe:/root/.config/stripe " + StripeCLIImage + " login --project-name acme"
	if got != want {
		t.Errorf("args =\n%s\nwant\n%s", got, want)
	}
}

// Thin events alone take over the one route; with their own route the snapshot
// events keep coming. The CLI refuses both kinds on one destination, and its
// --thin-events flag prints them without forwarding.
func TestStripeListenExecStart_ThinEvents(t *testing.T) {
	auth := config.StripeAuth{APIKey: "sk_test_x"}
	events := []string{"v2.core.account.updated", "v2.core.account[requirements].updated"}
	forward := config.StripeForward{URL: "https://shop.test/webhook", ThinEvents: events}
	one := StripeListenExecStart("lerd-stripe-shop", auth, forward)
	want := " --forward-to https://shop.test/webhook --skip-verify --events v2.core.account.updated,v2.core.account[requirements].updated"
	if !strings.HasSuffix(one, want) {
		t.Errorf("one route: ExecStart = %q, want suffix %q", one, want)
	}
	forward.ThinURL = "https://shop.test/thin"
	two := StripeListenExecStart("lerd-stripe-shop", auth, forward)
	want = " --forward-to https://shop.test/webhook --skip-verify --all-snapshot --events v2.core.account.updated,v2.core.account[requirements].updated --forward-thin-to https://shop.test/thin"
	if !strings.HasSuffix(two, want) {
		t.Errorf("two routes: ExecStart = %q, want suffix %q", two, want)
	}
}

// useRuntimeConfig points the config at a temp home with the given service
// container runtime, so a test never reads the developer's own choice.
func useRuntimeConfig(t *testing.T, runtime string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	prev := appleContainersFn
	appleContainersFn = config.AppleContainers
	t.Cleanup(func() { appleContainersFn = prev })
	if runtime == "" {
		return
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Container.Runtime = runtime
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
}

// On Apple's runtime there is no host network, so the listener reaches
// <site>.test through the shared hosts file, and its stop removes it there.
func TestStripeListenUnit_RunsOnApple(t *testing.T) {
	useRuntimeConfig(t, config.ContainerRuntimeApple)
	if !config.AppleContainers() {
		t.Skip("Apple containers exist only on Apple silicon macOS")
	}
	got := StripeListenUnit("shop", config.StripeAuth{APIKey: "sk_test_x"}, config.StripeForward{URL: "https://shop.test/stripe/webhook"})
	for _, want := range []string{
		"ExecStart=/bin/sh -c \"'" + AppleBin() + "' ",
		"rm' '-f' 'lerd-stripe-shop'",
		"'run' '--rm' '--name' 'lerd-stripe-shop'",
		"'listen' '--api-key' 'sk_test_x' '--forward-to' 'https://shop.test/stripe/webhook'",
		"ExecStopPost=-" + AppleBin() + " rm -f lerd-stripe-shop\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("unit = %q, want it to contain %q", got, want)
		}
	}
	if strings.Contains(got, "--network host") {
		t.Errorf("Apple has no host network: %q", got)
	}
}

// A project's webhook path reaches the Apple listener's shell script, so shell
// syntax in it stays inside single quotes and never runs.
func TestStripeListenExecStart_QuotesAProjectPathOnApple(t *testing.T) {
	useRuntimeConfig(t, config.ContainerRuntimeApple)
	if !config.AppleContainers() {
		t.Skip("Apple containers exist only on Apple silicon macOS")
	}
	evil := "https://shop.test/hook$(touch${IFS}/tmp/pwned)"
	got := StripeListenExecStart("lerd-stripe-shop", config.StripeAuth{APIKey: "k"}, config.StripeForward{URL: evil})
	script, ok := strings.CutPrefix(got, `/bin/sh -c "`)
	if !ok {
		t.Fatalf("ExecStart = %q", got)
	}
	// Undo the unit's double quoting, then drop every single-quoted value: what
	// is left is what sh reads as code, and the URL must not be in it.
	inner := strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(strings.TrimSuffix(script, `"`))
	code := regexp.MustCompile(`'[^']*'`).ReplaceAllString(inner, "")
	if strings.Contains(code, "$(") || !strings.Contains(inner, ShellQuote(evil)) {
		t.Errorf("unquoted shell code in %q", code)
	}
}

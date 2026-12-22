package podman

import (
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/config"
)

// lerd runs a few public images as throw-away containers rather than as
// services: no quadlet names them and no container outlives the command, so
// nothing in lerd's config references them. They are listed here so cleanup can
// tell them apart from an image nobody wants, and so the refs live in one place
// instead of being repeated at each call site.
const (
	// ProbeImage backs the IPv6 network probe, which runs it with --pull never:
	// removing it downgrades the probe to inconclusive rather than pulling.
	ProbeImage = "alpine:latest"
)

// StripeCLIImage is the image a site's stripe listener worker runs. Pinned,
// because an older image cached as :latest rejects the --all-snapshot flag
// that stripe-cli 1.51 made mandatory.
const StripeCLIImage = "docker.io/stripe/stripe-cli:v1.53.1"

// StripeListenExecStart is the ExecStart of a site's stripe listener unit. Thin
// events are named through --events, as --thin-events only prints them, and only
// --forward-thin-to gives them a route beside the --all-snapshot one.
func StripeListenExecStart(containerName string, auth config.StripeAuth, forward config.StripeForward) string {
	mount, signIn := "", "--api-key "+auth.APIKey
	if auth.ProjectName != "" {
		// Read-write and the whole folder: a login keeps its OAuth token in
		// credentials.json beside config.toml and refreshes it there.
		mount = strings.Join(HostMountRunArgs(), " ") + " -v " + auth.ConfigDir + ":/root/.config/stripe "
		signIn = "--project-name " + auth.ProjectName
	}
	events := "--all-snapshot"
	if len(forward.ThinEvents) > 0 {
		thin := "--events " + strings.Join(forward.ThinEvents, ",")
		if forward.ThinURL == "" {
			events = thin
		} else {
			events += " " + thin + " --forward-thin-to " + forward.ThinURL
		}
	}
	listen := fmt.Sprintf("listen %s --forward-to %s --skip-verify %s", signIn, forward.URL, events)
	if appleContainersFn() {
		return appleStripeExecStart(containerName, auth, listen)
	}
	return fmt.Sprintf("%s run --rm --replace --name %s --network host %s%s%s %s",
		PodmanBin(), containerName, UnitRunLogArgs(), mount, StripeCLIImage, listen)
}

// appleStripeExecStart runs the listener on Apple's runtime. With no host
// network there, the shared hosts file sends <site>.test to the Mac.
func appleStripeExecStart(containerName string, auth config.StripeAuth, listen string) string {
	mount := "-v " + config.ContainerHostsFile() + ":/etc/hosts:ro "
	if auth.ProjectName != "" {
		mount += "-v " + auth.ConfigDir + ":/root/.config/stripe "
	}
	// Apple has no --replace and launchd never runs ExecStopPost, so a record left
	// by a sleep or reboot is removed first or every later run fails on the name.
	run := fmt.Sprintf("%s rm -f %s >/dev/null 2>&1; exec %s run --rm --name %s %s%s %s",
		AppleBin(), containerName, AppleBin(), containerName, mount, StripeCLIImage, listen)
	return "/bin/sh -c " + ShellQuote(run)
}

// ToolImages lists every image lerd runs as a throw-away container.
func ToolImages() []string {
	return []string{ProbeImage}
}

// StripeLoginArgs are the podman run args for `stripe login`, saving the
// login into the host's Stripe CLI config folder at configDir.
func StripeLoginArgs(configDir, projectName string) []string {
	args := append([]string{"run", "--rm", "-it"}, HostMountRunArgs()...)
	return append(args, "-v", configDir+":/root/.config/stripe", StripeCLIImage, "login", "--project-name", projectName)
}

// StripeListenUnit is a site's stripe listener service unit. ExecStopPost
// removes the container, because a stop that lands before it starts leaves it
// in Created, where --rm never fires.
func StripeListenUnit(siteName string, auth config.StripeAuth, forward config.StripeForward) string {
	containerName := "lerd-stripe-" + siteName
	return fmt.Sprintf(`[Unit]
Description=Lerd Stripe Listener (%s)
After=network.target

[Service]
Type=simple
Restart=on-failure
RestartSec=5
ExecStart=%s
ExecStopPost=-%s %s

[Install]
WantedBy=default.target
`, siteName, StripeListenExecStart(containerName, auth, forward), stripeRemoveCmd(), containerName)
}

func stripeRemoveCmd() string {
	if appleContainersFn() {
		return AppleBin() + " rm -f"
	}
	return PodmanBin() + " rm -f --ignore"
}

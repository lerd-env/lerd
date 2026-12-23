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
	listen := stripeListenArgs(auth, forward)
	if appleContainersFn() {
		return appleStripeExecStart(containerName, auth, listen)
	}
	mount := ""
	if auth.ProjectName != "" {
		// Read-write and the whole folder: a login keeps its OAuth token in
		// credentials.json beside config.toml and refreshes it there.
		mount = strings.Join(HostMountRunArgs(), " ") + " -v " + auth.ConfigDir + ":/root/.config/stripe "
	}
	return fmt.Sprintf("%s run --rm --replace --name %s --network host %s%s%s %s",
		PodmanBin(), containerName, UnitRunLogArgs(), mount, StripeCLIImage, strings.Join(listen, " "))
}

// stripeListenArgs are the listen command's arguments, one value each.
func stripeListenArgs(auth config.StripeAuth, forward config.StripeForward) []string {
	args := []string{"listen", "--api-key", auth.APIKey}
	if auth.ProjectName != "" {
		args = []string{"listen", "--project-name", auth.ProjectName}
	}
	args = append(args, "--forward-to", forward.URL, "--skip-verify")
	if len(forward.ThinEvents) == 0 {
		return append(args, "--all-snapshot")
	}
	thin := []string{"--events", strings.Join(forward.ThinEvents, ",")}
	if forward.ThinURL == "" {
		return append(args, thin...)
	}
	args = append(args, "--all-snapshot")
	return append(append(args, thin...), "--forward-thin-to", forward.ThinURL)
}

// appleStripeExecStart runs the listener on Apple's runtime. With no host
// network there, the shared hosts file sends <site>.test to the Mac.
func appleStripeExecStart(containerName string, auth config.StripeAuth, listen []string) string {
	run := []string{AppleBin(), "run", "--rm", "--name", containerName, "-v", config.ContainerHostsFile() + ":/etc/hosts:ro"}
	if auth.ProjectName != "" {
		run = append(run, "-v", auth.ConfigDir+":/root/.config/stripe")
	}
	run = append(append(run, StripeCLIImage), listen...)
	// Apple has no --replace and launchd never runs ExecStopPost, so a record left
	// by a sleep or reboot is removed first. Every value is quoted: a project's
	// webhook path reaches this script, and sh must never read it as code.
	script := shQuoteAll(AppleBin(), "rm", "-f", containerName) + " >/dev/null 2>&1; exec " + shQuoteAll(run...)
	// Double-quoted for the unit's own parser, which undoes \" and \\ there.
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(script)
	return `/bin/sh -c "` + esc + `"`
}

// shQuoteAll single-quotes each argument for sh.
func shQuoteAll(args ...string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = ShellQuote(a)
	}
	return strings.Join(quoted, " ")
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

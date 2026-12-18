package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"charm.land/huh/v2"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/imagepull"
	"github.com/geodro/lerd/internal/lifecycle"
	"github.com/geodro/lerd/internal/nativephp"
	phpPkg "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/services"
	"github.com/geodro/lerd/internal/shims"
	"github.com/geodro/lerd/internal/store"
	"github.com/spf13/cobra"
)

// knownServices returns the default-preset service names (mysql, redis, etc.).
// Backed by the preset YAMLs so adding a default preset surfaces here automatically.
func knownServices() []string { return config.DefaultPresetNames() }

// sqliteEnvVars are the keys a framework that declares no sqlite wiring of its
// own gets. They are the dotenv names Laravel and the frameworks built on it
// use, which is what every project reaching this fallback has.
var sqliteEnvVars = []string{
	"DB_CONNECTION=sqlite",
	"DB_DATABASE=database/database.sqlite",
}

// sqliteVarsFor returns the env values that point a project at its file
// database. Which keys those are is the definition's to say, like every other
// wiring: a Datasources driver reaches CakePHP and DB_CONNECTION does not.
func sqliteVarsFor(fw *config.Framework) []string {
	if fw != nil && fw.Env.SQLite != nil && len(fw.Env.SQLite.Vars) > 0 {
		return fw.Env.SQLite.Vars
	}
	return sqliteEnvVars
}

// serviceEnvVars returns the recommended Laravel .env KEY=VALUE pairs for a
// default-preset service or sqlite. Returns nil for any other name.
func serviceEnvVars(name string) []string {
	if name == "sqlite" {
		return sqliteEnvVars
	}
	return config.DefaultPresetEnvVars(name)
}

// isKnownService returns true if name is a default-preset service.
func isKnownService(name string) bool { return config.IsDefaultPreset(name) }

// NewServiceCmd returns the service command with subcommands.
func NewServiceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "service",
		Short: "Manage Lerd services (mysql, redis, postgres, meilisearch, rustfs, mailpit)",
	}

	cmd.AddCommand(newServiceStartCmd())
	cmd.AddCommand(newServiceStopCmd())
	cmd.AddCommand(newServiceRestartCmd())
	cmd.AddCommand(newServiceStatusCmd())
	cmd.AddCommand(newServiceListCmd())
	cmd.AddCommand(newServiceAddCmd())
	cmd.AddCommand(newServiceExternalCmd())
	cmd.AddCommand(newServiceUseCmd())
	cmd.AddCommand(newServicePresetCmd())
	cmd.AddCommand(newServiceSearchCmd())
	cmd.AddCommand(newServiceUpdateCmd())
	cmd.AddCommand(newServiceRollbackCmd())
	cmd.AddCommand(newServiceMigrateCmd())
	cmd.AddCommand(newServiceRemoveCmd())
	cmd.AddCommand(newServiceReinstallCmd())
	cmd.AddCommand(newServiceConfigCmd())
	cmd.AddCommand(newServiceExposeCmd())
	cmd.AddCommand(newServicePinCmd())
	cmd.AddCommand(newServiceUnpinCmd())
	cmd.AddCommand(newServicePortCmd())
	cmd.AddCommand(newServiceDomainCmd())
	cmd.AddCommand(newServiceExecCmd())

	return cmd
}

// newServiceDomainCmd returns the `service domain` command.
func newServiceDomainCmd() *cobra.Command {
	var remove bool
	var port int
	var cors, noCORS bool
	cmd := &cobra.Command{
		Use:   "domain <service> [domain]",
		Short: "Serve a service on its own domain, reachable from the app and the browser",
		Long: `Give a service a hostname nginx serves it on, over HTTPS:

    lerd service domain rustfs rustfs.test

serves lerd-rustfs at https://rustfs.test. A bare name is qualified with lerd's
TLD, so "storage" means storage.test.

An app reaches a service by container name, which resolves nowhere outside the
podman network. That is fine until something hands the browser a URL built from
it: an S3 presigned URL carries its host inside the signature, so the app and
the browser have to agree on one name before the URL is signed, and rewriting
the host afterwards invalidates the signature. A service domain is that shared
name, resolving to nginx from inside the app container and from the host alike.

A service exposing more than one port declares which one its domain serves, and
lerd falls back to the primary otherwise. Override it with --port when the
service is yours or the preset says nothing:

    lerd service domain rustfs console.rustfs.test --port 9001

A page that talks to the service directly, rather than through the app, needs
the browser preflight answered: a presigned upload is issued by the app but sent
by the browser, which asks first and sends nothing if the answer does not name
the origin it came from. Services that work this way ask for it themselves, and
--cors turns it on for one that does not, --no-cors off for one that does:

    lerd service domain rustfs --cors

Only origins lerd serves are answered, never "*".

Run with no domain to show the current one, or --remove to stop serving it. The
service stays reachable at lerd-<name> on the podman network either way.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			feedback.Begin()
			if cors && noCORS {
				return fmt.Errorf("--cors and --no-cors ask for opposite things; pass one")
			}
			// Resolved before the change: a site is recognised by whichever
			// address its env currently names, so removing the domain first
			// would lose every site the domain itself is what wired.
			affected := config.SitesUsingService(name)
			if remove {
				if err := serviceops.RemoveServiceDomain(name); err != nil {
					return err
				}
				feedback.Done("removed the domain for " + feedback.Val(name))
				syncServiceDomainSites(name, affected)
				return nil
			}
			// --cors alone changes the answer on the domain the service already
			// has, so it does not have to be renamed to its current value to
			// turn the preflight on.
			if len(args) == 1 && (cors || noCORS) {
				if err := serviceops.SetServiceDomainCORS(name, cors); err != nil {
					return err
				}
				feedback.Done(corsDoneMessage(name, cors))
				return nil
			}
			if len(args) == 1 {
				if current := config.ServiceDomain(name); current != "" {
					fmt.Printf("%s is served at %s -> port %d%s\n", name, config.SiteURL(current, true),
						serviceops.ServiceDomainPort(name), corsSuffix(name))
					return nil
				}
				fmt.Printf("%s has no domain. Give it one with: lerd service domain %s %s\n",
					name, name, serviceops.DefaultServiceDomain(name))
				return nil
			}
			domain, err := serviceops.SetServiceDomain(name, args[1], port)
			if err != nil {
				return err
			}
			if cors || noCORS {
				if err := serviceops.SetServiceDomainCORS(name, cors); err != nil {
					return err
				}
			}
			feedback.Done("serving " + feedback.Val(name) + " at " + config.SiteURL(domain, true) + corsSuffix(name))
			syncServiceDomainSites(name, affected)
			return nil
		},
	}
	cmd.Flags().BoolVar(&remove, "remove", false, "Stop serving the service on its domain")
	cmd.Flags().IntVar(&port, "port", 0, "Container port the domain proxies to (default: the preset's, then the service's primary)")
	cmd.Flags().BoolVar(&cors, "cors", false, "Answer browser preflights on the domain, for a page that uploads to the service directly")
	cmd.Flags().BoolVar(&noCORS, "no-cors", false, "Stop answering browser preflights on a service whose preset asks for them")
	return cmd
}

// corsSuffix names the preflight answer wherever the domain is reported, so the
// state is visible without opening config.yaml to find it.
func corsSuffix(service string) string {
	if serviceops.ServiceDomainCORS(service) {
		return ", answering browser preflights"
	}
	return ""
}

func corsDoneMessage(service string, enabled bool) string {
	if enabled {
		return "answering browser preflights on " + feedback.Val(service)
	}
	return "no longer answering browser preflights on " + feedback.Val(service)
}

// adoptDefaultServiceDomains takes the domain each preset declares for a service
// that has none, then rewrites the env of the sites using it. Together those two
// are what make the fix arrive with an update: the domain is provisioned and the
// projects pointing at the service are repointed at it in the same pass.
func adoptDefaultServiceDomains() {
	for _, service := range serviceops.AdoptDefaultServiceDomains() {
		// Resolved after the adoption on purpose: the sites still name the
		// container at this point, which is what the lookup matches on.
		sites := config.SitesUsingService(service)
		step := feedback.Start("serving " + feedback.Val(service) + " at " + serviceops.ServiceDomainURL(service))
		step.OK("")
		syncServiceDomainSites(service, sites)
	}
}

// domainSyncEnvFn is the seam the domain sweep re-execs the env step through,
// swapped in tests so the sweep can be driven without a real project to write.
var domainSyncEnvFn = runLerdEnvKeepingDBTo

// syncServiceDomainSites rewrites the env of every site that uses the service,
// so a domain that just appeared or just went away reaches the projects pointing
// at it. Without this a domain does nothing until each project runs `lerd env`
// itself, and removing one leaves every project on a name that resolves nowhere.
// It re-execs the env step rather than editing the values here, so both
// directions are computed by the one path that owns them. The sites are resolved
// by the caller before the domain changes, since a site wired to the domain
// names the container nowhere and would vanish from the list the moment the
// domain does.
func syncServiceDomainSites(service string, sites []config.Site) {
	if len(sites) == 0 {
		return
	}
	announceKeptDBs(sites)
	bar := feedback.StartProgress(
		fmt.Sprintf("rewriting .env for %d site%s using %s", len(sites), pluralS(len(sites)), service),
		len(sites))
	for _, site := range sites {
		if err := domainSyncEnvFn(site.Path, io.Discard); err != nil {
			bar.Failed(site.Name, err.Error())
			continue
		}
		bar.Step(site.Name)
	}
	bar.Done(envSyncTally(bar.Completed(), bar.Failures()))
}

// envSyncTally summarises the sweep the way the store refresh does: the count
// alone when every site took the change, and the failures named when some did
// not, since a site left on the old address is the thing worth noticing.
func envSyncTally(done, failed int) string {
	if failed == 0 {
		return fmt.Sprintf("%d updated", done)
	}
	return fmt.Sprintf("%d updated, %d failed", done, failed)
}

func newServiceStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "start <service>",
		Short: "Start a service",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]

			if !isKnownService(name) {
				if _, loadErr := config.LoadCustomService(name); loadErr != nil {
					return fmt.Errorf("unknown service %q", name)
				}
			}
			release, err := serviceops.WakeForStart(name)
			if err != nil {
				return err
			}
			defer release()
			image := serviceops.StartImage(name)

			if image != "" && !podman.ImageExists(image) {
				imagepull.Plan{
					imagepull.Pull(image, "the "+name+" image is not in the local store"),
				}.Fill().Report(os.Stdout)
				jobs := []BuildJob{{
					Label: "Pulling " + name,
					Run:   func(w io.Writer) error { return podman.PullImageTo(image, w) },
				}}
				if err := RunParallel(jobs); err != nil {
					return fmt.Errorf("pulling image: %w", err)
				}
			}

			feedback.Begin()
			svcStep := feedback.Start("starting lerd-" + name)
			if err := serviceops.StartService(name); err != nil {
				svcStep.Fail(err)
				return err
			}
			svcStep.OK("")
			// `service preset` registers without starting, and tells the user to
			// come here next, so this is where a two-step install first has a
			// running service to provision against. Nothing else in that path
			// would ever create the databases and buckets its linked sites
			// already point at.
			reprovisionOnStart(name)
			printEnvVars(name)
			return nil
		},
	}
}

// reprovisionOnStartFn is the seam the start path provisions through, swapped in
// tests so the reporting can be asserted without a service to provision against.
var reprovisionOnStartFn = serviceops.ReprovisionLinkedSites

// reprovisionOnStart recreates the per-site state a freshly started service is
// missing. Idempotent through the same lookups the reinstall path uses, so a
// service that already holds everything reports nothing and costs one lookup a
// site.
func reprovisionOnStart(name string) {
	emit := func(e serviceops.PhaseEvent) {
		if e.Phase == "reprovisioning_site" {
			feedback.Note(e.Message)
		}
	}
	if err := reprovisionOnStartFn(name, emit); err != nil {
		feedback.Warn("reprovisioning linked sites: %v", err)
	}
}

func newServiceStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop <service>",
		Short: "Stop a service",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			feedback.Begin()
			// StopService emits its own "stopping <service>" step for the
			// cascade, so don't wrap it here.
			return serviceops.StopService(name)
		},
	}
}

// serviceUpdateHint queries the registry for an update / upgrade tag and
// returns a short, colorised hint suitable for the list view's Update column.
// Returns "" for inactive services or when nothing is available.
func serviceUpdateHint(name, status string) string {
	if status != "active" {
		return ""
	}
	avail, err := serviceops.CheckUpdateAvailable(name)
	if err != nil || avail == nil {
		return ""
	}
	parts := []string{}
	if avail.Available && avail.LatestTag != "" {
		parts = append(parts, feedback.Green("→ "+avail.LatestTag))
	}
	if avail.UpgradeTag != "" {
		parts = append(parts, feedback.Amber("⇧ "+avail.UpgradeTag))
	}
	return strings.Join(parts, " ")
}

func newServiceUpdateCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "update <service> [tag]",
		Short: "Pull a newer image for a service and restart it",
		Long: `Pull a newer image for a service and restart it.

With no tag argument, applies the safe in-strategy update (e.g. mysql 8.4 → 8.4.9).
Pass an explicit tag to opt into the cross-strategy upgrade (e.g. meilisearch
v1.42.1 → v1.60.0) — this may require manual data migration; you've been warned.

With --all, applies the safe update to every installed service that has one,
one at a time, and reports each failure without stopping the rest.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if all {
				return cobra.NoArgs(cmd, args)
			}
			return cobra.RangeArgs(1, 2)(cmd, args)
		},
		RunE: func(_ *cobra.Command, args []string) error {
			if all {
				return updateAllServices()
			}
			name := args[0]
			targetImage := ""
			if len(args) == 2 {
				avail, err := serviceops.CheckUpdateAvailable(name)
				if err != nil {
					return err
				}
				if avail.CurrentImage == "" {
					return fmt.Errorf("could not resolve current image for %q", name)
				}
				if at := strings.LastIndex(avail.CurrentImage, ":"); at > 0 {
					targetImage = avail.CurrentImage[:at] + ":" + args[1]
				} else {
					targetImage = avail.CurrentImage + ":" + args[1]
				}
			}
			feedback.Begin()
			return serviceops.UpdateServiceStreaming(name, targetImage, printServiceUpdatePhase)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Update every installed service that has a safe update")
	return cmd
}

func printServiceUpdatePhase(ev serviceops.PhaseEvent) {
	switch ev.Phase {
	case "checking_registry":
		feedback.Line("checking registry")
	case "pulling_image":
		if ev.Message != "" {
			feedback.Note(strings.TrimSpace(ev.Message))
		} else if ev.Image != "" {
			feedback.Line("pulling " + ev.Image + imagepull.Note(ev.Bytes))
		}
	case "writing_quadlet":
		feedback.Line("writing quadlet for " + ev.Image)
	case "restarting_unit":
		feedback.Line("restarting " + ev.Unit)
	case "waiting_ready":
		feedback.Line("waiting for " + ev.Unit + " to accept connections")
	case "done":
		if ev.Message != "" {
			feedback.Done(ev.Message)
		} else {
			feedback.Done("now on " + feedback.Val(ev.Image))
		}
	}
}

// outdatedServices keeps the services the registry has a safe update for. A
// failed lookup skips the service rather than guessing it is current or not.
func outdatedServices(names []string, check func(string) (*serviceops.UpdateAvailability, error)) []string {
	var out []string
	for _, name := range names {
		if avail, err := check(name); err == nil && avail != nil && avail.Available {
			out = append(out, name)
		}
	}
	return out
}

func installedServiceNames() []string {
	var names []string
	for _, svc := range knownServices() {
		if serviceops.ServiceInstalled(svc) {
			names = append(names, svc)
		}
	}
	customs, _ := config.ListCustomServices()
	for _, svc := range customs {
		names = append(names, svc.Name)
	}
	return names
}

func updateAllServices() error {
	names := outdatedServices(installedServiceNames(), serviceops.CheckUpdateAvailable)
	if len(names) == 0 {
		fmt.Println("All services are up to date.")
		return nil
	}
	var failed []string
	for _, name := range names {
		feedback.Begin()
		feedback.Line("updating " + feedback.Val(name))
		if err := serviceops.UpdateServiceStreaming(name, "", printServiceUpdatePhase); err != nil {
			feedback.Fail(fmt.Errorf("%s: %w", name, err))
			failed = append(failed, name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d services failed to update: %s", len(failed), len(names), strings.Join(failed, ", "))
	}
	return nil
}

func newServiceMigrateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "migrate <service> <version>",
		Short: "Migrate a service across data-incompatible versions (dump + restore)",
		Long: `Migrate a service across versions whose on-disk data dirs are NOT compatible
(e.g. mysql 8.x → 9.x, postgres 16 → 17, meilisearch v1.x → v1.y across minors).

<version> is a preset version label such as 18, resolved to that version's
image (postgres 18 becomes postgis/postgis:18-3.6-alpine). An argument that
matches no preset version is used verbatim as the target image tag.

Flow: dump current data into ~/.local/share/lerd/backups/<svc>-<ts>.sql, stop
the unit, move the data dir aside, pull the target image, start fresh, restore
the dump. The old data dir is preserved alongside the dump so manual recovery
is always possible.

Supported families: mysql, mariadb, postgres.`,
		Args: cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			name, version := args[0], args[1]
			avail, err := serviceops.CheckUpdateAvailable(name)
			if err != nil {
				return err
			}
			if avail.CurrentImage == "" {
				return fmt.Errorf("could not resolve current image for %q", name)
			}
			targetImage, err := serviceops.ResolveMigrateTarget(name, avail.CurrentImage, version)
			if err != nil {
				return err
			}
			feedback.Begin()
			feedback.Line("migrating " + name + ": " + avail.CurrentImage + " → " + feedback.Val(targetImage))
			feedback.Note("dumps and the previous data dir are kept under ~/.local/share/lerd/backups")
			emit := func(ev serviceops.PhaseEvent) {
				switch ev.Phase {
				case "dumping_data":
					feedback.Line("dumping: " + ev.Message)
				case "stopping_unit":
					feedback.Line("stopping " + ev.Unit)
				case "swapping_data_dir":
					feedback.Line("moving data dir aside")
				case "pulling_image":
					if ev.Message != "" {
						feedback.Note(strings.TrimSpace(ev.Message))
					} else if ev.Image != "" {
						feedback.Line("pulling " + ev.Image + imagepull.Note(ev.Bytes))
					}
				case "writing_quadlet":
					feedback.Line("writing quadlet for " + ev.Image)
				case "restarting_unit":
					feedback.Line("restarting " + ev.Unit)
				case "waiting_ready":
					feedback.Line("waiting for the new container to be ready")
				case "restoring_data":
					feedback.Line("restoring " + ev.Message)
				case "restore_warnings":
					feedback.Warn("%s", ev.Message)
				case "done":
					if ev.Message != "" {
						feedback.Note(ev.Message)
					}
					feedback.Done("migration complete")
				}
			}
			return serviceops.MigrateService(name, targetImage, emit)
		},
	}
}

func newServiceRollbackCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rollback <service>",
		Short: "Roll back a service to its previously-running image",
		Long: `Roll back a service to whatever it was running before the last update.
Toggling: a second rollback returns to the original (so you can flip-flop).
Errors when no previous image is recorded — i.e. the service was never updated.`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			emit := func(ev serviceops.PhaseEvent) {
				if ev.Phase == "done" {
					feedback.Done("rolled back to " + feedback.Val(ev.Image))
					return
				}
				printServiceUpdatePhase(ev)
			}
			feedback.Begin()
			return serviceops.RollbackService(name, emit)
		},
	}
}

func newServiceRestartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restart <service>",
		Short: "Restart a service",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			feedback.Begin()
			svcStep := feedback.Start("restarting lerd-" + name)
			if err := serviceops.RestartService(name); err != nil {
				svcStep.Fail(err)
				return err
			}
			svcStep.OK("")
			printEnvVars(name)
			return nil
		},
	}
}

func newServiceStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status <service>",
		Short: "Show the status of a service",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			unit := "lerd-" + args[0]
			status, err := podman.UnitStatus(unit)
			if err != nil {
				return err
			}
			note := ""
			if status == "inactive" {
				note = serviceInactiveReason(args[0])
			}
			fmt.Printf("%s: %s%s\n", unit, colorStatus(status), note)
			return nil
		},
	}
}

func newServiceListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all services and their status",
		RunE: func(_ *cobra.Command, _ []string) error {
			var rows [][]string
			statusCell := func(name, status string) string {
				cell := colorStatus(status)
				if status == "inactive" {
					if reason := serviceInactiveReason(name); reason != "" {
						cell += feedback.Dim(reason)
					}
				}
				return cell
			}
			for _, svc := range knownServices() {
				// A removed default preset (no unit) is not installed; it lives in
				// the preset picker as installable, so it shouldn't linger here as
				// "unknown". ServiceInstalled is the #678 single source of truth.
				if !serviceops.ServiceInstalled(svc) {
					continue
				}
				unit := "lerd-" + svc
				status, err := podman.UnitStatus(unit)
				if err != nil {
					status = "unknown"
				}
				ver := podman.ServiceVersionLabel(podman.InstalledImage(unit))
				rows = append(rows, []string{svc, ver, statusCell(svc, status), serviceUpdateHint(svc, status)})
			}
			customs, _ := config.ListCustomServices()
			for _, svc := range customs {
				unit := "lerd-" + svc.Name
				status, err := podman.UnitStatus(unit)
				if err != nil {
					status = "unknown"
				}
				ver := podman.ServiceVersionLabel(svc.Image)
				if svc.External != nil {
					status, ver = serviceops.ExternalDBStatus(*svc.External), svc.External.VersionLabel()
				}
				tag := "[custom]"
				if svc.Plugin != "" {
					tag = "[plugin " + svc.Plugin + "]"
				}
				name := svc.Name + " " + feedback.Dim(tag)
				rows = append(rows, []string{name, ver, statusCell(svc.Name, status), serviceUpdateHint(svc.Name, status)})
				if len(svc.DependsOn) > 0 {
					rows = append(rows, []string{feedback.Dim("↳ depends on: " + strings.Join(serviceops.DependencyDisplayNames(svc.DependsOn), ", ")), "", "", ""})
				}
			}
			feedback.Table([]string{"Service", "Version", "Status", "Update"}, rows)
			return nil
		},
	}
}

// newServiceAddCmd returns the `service add` command.
func newServiceAddCmd() *cobra.Command {
	var (
		name          string
		image         string
		ports         []string
		envVars       []string
		containerEnv  []string
		dataDir       string
		detectKey     string
		detectPrefix  string
		description   string
		initExec      string
		initContainer string
		dashboard     string
		dependsOn     []string
	)

	cmd := &cobra.Command{
		Use:   "add [file.yaml]",
		Short: "Define a new custom service (from a YAML file or flags)",
		Long: `Define a new custom service and write its systemd quadlet.

Load from a YAML file:
  lerd service add mongodb.yaml

Or specify inline with flags (--name and --image are required):
  lerd service add --name mongodb --image docker.io/library/mongo:7 --port 27017:27017`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var svc *config.CustomService

			if len(args) == 1 {
				// YAML file mode — load and validate from disk
				loaded, err := config.LoadCustomServiceFromFile(args[0])
				if err != nil {
					return fmt.Errorf("loading %s: %w", args[0], err)
				}
				svc = loaded
			} else {
				// Flag mode — --name and --image are required
				if name == "" {
					return fmt.Errorf("required flag \"name\" not set")
				}
				if image == "" {
					return fmt.Errorf("required flag \"image\" not set")
				}
				svc = &config.CustomService{
					Name:        name,
					Image:       image,
					Ports:       ports,
					DataDir:     dataDir,
					EnvVars:     envVars,
					Dashboard:   dashboard,
					Description: description,
					DependsOn:   dependsOn,
				}
				if len(containerEnv) > 0 {
					svc.Environment = make(map[string]string, len(containerEnv))
					for _, kv := range containerEnv {
						k, v, _ := strings.Cut(kv, "=")
						svc.Environment[k] = v
					}
				}
				if detectKey != "" {
					svc.EnvDetect = &config.EnvDetect{
						Key:         detectKey,
						ValuePrefix: detectPrefix,
					}
				}
				if initExec != "" {
					svc.SiteInit = &config.SiteInit{
						Container: initContainer,
						Exec:      initExec,
					}
				}
			}

			if isKnownService(svc.Name) {
				return fmt.Errorf("%q is a built-in service and cannot be redefined", svc.Name)
			}
			if serviceops.ServiceInstalled(svc.Name) {
				return fmt.Errorf("custom service %q already exists; remove it first with: lerd service remove %s", svc.Name, svc.Name)
			}

			if err := config.SaveCustomService(svc); err != nil {
				return fmt.Errorf("saving service config: %w", err)
			}
			_ = config.SetServiceRemoved(svc.Name, false)
			if err := ensureCustomServiceQuadlet(svc); err != nil {
				return fmt.Errorf("writing quadlet: %w", err)
			}
			fmt.Printf("Custom service %q added. Start it with: lerd service start %s\n", svc.Name, svc.Name)
			return nil
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "Service name (slug: [a-z0-9-])")
	cmd.Flags().StringVar(&image, "image", "", "OCI image (e.g. docker.io/library/mongo:7)")
	cmd.Flags().StringArrayVar(&ports, "port", nil, "Port mapping host:container (repeatable)")
	cmd.Flags().StringArrayVar(&containerEnv, "env", nil, "Container environment variable KEY=VALUE (repeatable)")
	cmd.Flags().StringArrayVar(&envVars, "env-var", nil, ".env variable KEY=VALUE injected by `lerd env` (repeatable)")
	cmd.Flags().StringVar(&dataDir, "data-dir", "", "Mount path inside container for persistent data (host dir auto-created)")
	cmd.Flags().StringVar(&detectKey, "detect-key", "", "Env key for auto-detection in `lerd env`")
	cmd.Flags().StringVar(&detectPrefix, "detect-prefix", "", "Value prefix filter for auto-detection (optional)")
	cmd.Flags().StringVar(&description, "description", "", "Human-readable description")
	cmd.Flags().StringVar(&dashboard, "dashboard", "", "URL to open when clicking the dashboard button in the web UI")
	cmd.Flags().StringVar(&initExec, "init-exec", "", "Shell command to run inside the container once per site (supports {{site}} and {{site_testing}})")
	cmd.Flags().StringVar(&initContainer, "init-container", "", "Container to run --init-exec in (default: lerd-<name>)")
	cmd.Flags().StringArrayVar(&dependsOn, "depends-on", nil, "Service name that must be running before this service (repeatable)")

	return cmd
}

// newServicePresetCmd returns the `service preset` command.
func newServicePresetCmd() *cobra.Command {
	var version string
	cmd := &cobra.Command{
		Use:   "preset [name]",
		Short: "Install a bundled service preset (e.g. phpmyadmin, pgadmin)",
		Long: `Install a bundled, opt-in service preset.

Run with no arguments to list the available presets:
  lerd service preset

Install a preset by name:
  lerd service preset phpmyadmin

Pick a specific version on multi-version presets like mysql or postgres.
When --version is omitted on a multi-version preset and the terminal is
interactive, lerd prompts for the version:
  lerd service preset mysql --version 5.7
  lerd service preset mysql           # interactive picker

Installed presets are ordinary services. They can then be started,
stopped, removed, exposed, or pinned with the usual service subcommands.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return printPresetList()
			}
			name := args[0]
			pickedVersion := version
			if pickedVersion == "" {
				// EnsurePreset fetches a store-only preset so the version picker can
				// show its versions on first install, not just built-ins.
				if loaded, err := config.EnsurePreset(name); err == nil && len(loaded.Versions) > 0 {
					if isInteractive() {
						pickedVersion, err = promptPresetVersion(loaded)
						if err != nil {
							return err
						}
					}
				}
			}
			svc, err := InstallPresetByName(name, pickedVersion)
			if err != nil {
				return err
			}
			fmt.Printf("Installed preset %q. Start it with: lerd service start %s\n", svc.Name, svc.Name)
			if url := serviceops.ServiceDomainURL(svc.Name); url != "" {
				fmt.Printf("Served at: %s\n", url)
			}
			if svc.Dashboard != "" {
				fmt.Printf("Dashboard: %s\n", svc.Dashboard)
			}
			if len(svc.DependsOn) > 0 {
				fmt.Printf("Depends on: %s (will be auto-started)\n", strings.Join(serviceops.DependencyDisplayNames(svc.DependsOn), ", "))
			}
			if err := shims.Reconcile(clientShimPrompter()); err != nil {
				fmt.Printf("    WARN: client shims: %v\n", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "Pick a specific version for multi-version presets (e.g. 5.7)")
	return cmd
}

// promptPresetVersion shows an interactive picker for the versions a
// multi-version preset offers, defaulting to the preset's DefaultVersion and
// excluding any version tag that's already installed locally.
func promptPresetVersion(p *config.Preset) (string, error) {
	options := make([]huh.Option[string], 0, len(p.Versions))
	for _, v := range p.Versions {
		label := v.Label
		if label == "" {
			label = v.Tag
		}
		if serviceops.ServiceInstalled(config.PresetVersionServiceName(p.Name, v)) {
			label += " (already installed)"
		}
		options = append(options, huh.NewOption(label, v.Tag))
	}
	if len(options) == 0 {
		return "", fmt.Errorf("preset %s has no versions", p.Name)
	}
	picked := p.DefaultVersion
	if picked == "" {
		picked = p.Versions[0].Tag
	}
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title(fmt.Sprintf("Which %s version do you want to install?", p.Name)).
			Options(options...).
			Value(&picked),
	)).WithTheme(huh.ThemeFunc(huh.ThemeCatppuccin))
	if err := form.Run(); err != nil {
		return "", err
	}
	return picked, nil
}

// ListInstallablePresets returns every preset a user can install: the local
// presets (embedded defaults plus anything already cached) merged with the
// external store index for add-ons that aren't local yet. The store fetch is
// best-effort — offline, the local set is returned so the picker still works.
// Store entries carry enough (versions, image, description) to render the
// picker; the full definition is fetched on install.
func ListInstallablePresets() ([]config.PresetMeta, error) {
	metas, err := config.ListPresets()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(metas))
	for _, m := range metas {
		seen[m.Name] = true
	}
	if idx, ierr := store.NewServiceClient().FetchServiceIndex(); ierr == nil {
		for _, e := range idx.Services {
			if seen[e.Name] {
				continue
			}
			seen[e.Name] = true
			metas = append(metas, config.PresetMeta{
				Name:           e.Name,
				Label:          e.Label,
				Description:    e.Description,
				Dashboard:      e.Dashboard,
				DependsOn:      e.DependsOn,
				Image:          e.Image,
				Versions:       e.Versions,
				DefaultVersion: e.DefaultVersion,
				Category:       e.Category,
				Family:         e.Family,
				EnvRole:        e.EnvRole,
				Icon:           e.Icon,
				Color:          config.NormalizeBrandColor(e.Color),
				AdminFor:       e.AdminFor,
				AdminRank:      e.AdminRank,
				SuggestFor:     e.SuggestFor,
			})
		}
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].Name < metas[j].Name })
	return metas, nil
}

// printPresetList prints the installable presets (local + store) in a table.
func printPresetList() error {
	presets, err := ListInstallablePresets()
	if err != nil {
		return err
	}
	if len(presets) == 0 {
		fmt.Println("No presets bundled with this build.")
		return nil
	}
	var rows [][]string
	for _, p := range presets {
		status := "available"
		if len(p.Versions) == 0 {
			if serviceops.ServiceInstalled(p.Name) {
				status = "installed"
			}
		} else {
			for _, v := range p.Versions {
				if serviceops.ServiceInstalled(config.PresetVersionServiceName(p.Name, v)) {
					status = "installed"
					break
				}
			}
		}
		rows = append(rows, []string{p.Name, status, p.Description})
		if len(p.DependsOn) > 0 {
			rows = append(rows, []string{"", "", feedback.Dim("depends on: " + strings.Join(p.DependsOn, ", "))})
		}
		if p.Dashboard != "" {
			rows = append(rows, []string{"", "", feedback.Dim("dashboard: " + p.Dashboard)})
		}
		for _, v := range p.Versions {
			versionStatus := "available"
			label := v.Tag
			if v.Label != "" {
				label = v.Label
			}
			if serviceops.ServiceInstalled(config.PresetVersionServiceName(p.Name, v)) {
				versionStatus = "installed"
			}
			name := "↳ " + v.Tag
			if v.Tag == p.DefaultVersion {
				name = "↳ * " + v.Tag
			}
			rows = append(rows, []string{name, versionStatus, label})
		}
	}
	feedback.Table([]string{"Preset", "Status", "Description"}, rows)
	fmt.Println("\n* = default version")
	fmt.Println("Install with: lerd service preset <name> [--version <tag>]")
	return nil
}

// matchPresets filters the installable presets by a case-insensitive substring
// of the name, description or category. An empty query matches everything.
func matchPresets(presets []config.PresetMeta, query string) []config.PresetMeta {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]config.PresetMeta, 0, len(presets))
	for _, p := range presets {
		haystack := strings.ToLower(p.Name + " " + p.Description + " " + p.Category)
		if q == "" || strings.Contains(haystack, q) {
			out = append(out, p)
		}
	}
	return out
}

// newServiceSearchCmd returns the `service search` command, which filters every
// installable preset, bundled and store alike. Searching only the store made a
// service that is already installed answer as if it did not exist.
func newServiceSearchCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "search [query]",
		Short: "Search the service presets",
		Long: `Search the service presets, bundled and store alike.

Run with no query to list everything on offer:
  lerd service search

Filter by a substring of the name, description, or family:
  lerd service search search-engine

Install any result with the usual command, which fetches it on demand:
  lerd service preset <name>`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			query := ""
			if len(args) > 0 {
				query = args[0]
			}
			presets, err := ListInstallablePresets()
			if err != nil {
				return fmt.Errorf("searching the service presets: %w", err)
			}
			results := matchPresets(presets, query)
			if len(results) == 0 {
				fmt.Println("No matching service presets.")
				return nil
			}
			var rows [][]string
			for _, e := range results {
				where := "store"
				if serviceops.ServiceInstalled(e.Name) {
					where = "installed"
				} else if config.PresetExists(e.Name) {
					where = "local"
				}
				family := e.Category
				if family == "" {
					family = "-"
				}
				rows = append(rows, []string{e.Name, family, where, e.Description})
			}
			feedback.Table([]string{"Name", "Family", "Where", "Description"}, rows)
			fmt.Println("\nInstall with: lerd service preset <name>")
			return nil
		},
	}
}

// InstallPresetByName is a thin wrapper around serviceops.InstallPresetByName
// kept for the existing call sites in cli (init wizard, link, web UI handler).
func InstallPresetByName(name, version string) (*config.CustomService, error) {
	return serviceops.InstallPresetByName(name, version)
}

// MissingPresetDependencies is a thin wrapper around the serviceops helper.
func MissingPresetDependencies(svc *config.CustomService) []string {
	return serviceops.MissingPresetDependencies(svc)
}

// newServiceRemoveCmd returns the `service remove` command.
func newServiceRemoveCmd() *cobra.Command {
	var purge, noSnapshot bool
	cmd := &cobra.Command{
		Use:   "remove <service>",
		Short: "Stop and remove a service (custom or default)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if err := serviceops.RequireRemovable(name, purge); err != nil {
				return err
			}
			existing, _ := config.LoadCustomService(name)
			external := existing != nil && existing.External != nil

			feedback.Begin()
			if purge && !external {
				feedback.Note("removing service " + name + " and ALL its data at " + config.DataSubDir(name))
			}

			emit := func(e serviceops.PhaseEvent) {
				switch e.Phase {
				case "snapshotting_data", "snapshot_taken":
					feedback.Line(e.Message)
				case "stopping_unit":
					feedback.Line("stopping " + e.Unit)
				case "removing_data":
					feedback.Line("renaming data dir aside: " + e.Message)
				case "done":
					feedback.Done("removed service " + feedback.Val(name))
				}
			}

			opts := serviceops.RemoveOptions{RemoveData: purge, SkipSnapshot: noSnapshot}
			if err := serviceops.RemoveService(name, opts, emit); err != nil {
				return err
			}

			if err := shims.Reconcile(nil); err != nil {
				fmt.Printf("    WARN: client shims: %v\n", err)
			}

			if !purge && !external {
				fmt.Printf("Data at %s was NOT removed. Pass --purge to wipe it.\n", config.DataSubDir(name))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "also rename the service data dir aside (recoverable as <dir>.pre-remove-<ts>)")
	cmd.Flags().BoolVar(&noSnapshot, "no-snapshot", false, "with --purge, skip the snapshot of every database taken before the data goes")
	return cmd
}

// newServiceReinstallCmd returns the `service reinstall` command. Stops,
// removes, and reinstalls the same version. With --reset-data the data dir
// is renamed-aside and per-site DBs/buckets are recreated on the fresh service.
func newServiceReinstallCmd() *cobra.Command {
	var resetData, noSnapshot bool
	cmd := &cobra.Command{
		Use:   "reinstall <service>",
		Short: "Stop, remove, and reinstall a service in place",
		Long:  "Reinstall the service at its current version. With --reset-data every database on the service is snapshotted first, the data dir is renamed-aside (recoverable) and any linked sites' databases or buckets are recreated on the fresh service.",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			feedback.Begin()
			emit := func(e serviceops.PhaseEvent) {
				switch e.Phase {
				case "reinstall_starting":
					feedback.Line("reinstalling " + name)
				case "snapshotting_data", "snapshot_taken":
					feedback.Note(e.Message)
				case "stopping_unit":
					feedback.Note("stopping " + e.Unit)
				case "removing_data":
					feedback.Note("renaming data dir aside: " + e.Message)
				case "pulling_image":
					if e.Message == "" && e.Image != "" {
						feedback.Note("pulling " + e.Image + imagepull.Note(e.Bytes))
					}
				case "starting_unit":
					feedback.Note("starting " + e.Unit)
				case "waiting_ready":
					feedback.Note("waiting for " + e.Unit + " to be ready")
				case "reprovisioning_sites":
					feedback.Note("reprovisioning linked sites: " + e.Message)
				case "reprovisioning_site":
					feedback.Note(e.Message)
				case "reprovisioning_skipped":
					feedback.Note("reprovisioning skipped: " + e.Message)
				case "reprovisioning_failed":
					feedback.Warn("reprovisioning linked sites: %s", e.Message)
				case "domain_adopted":
					feedback.Note("serving on its own domain: " + e.Message)
				}
			}
			opts := serviceops.ReinstallOptions{ResetData: resetData, SkipSnapshot: noSnapshot}
			if err := serviceops.ReinstallService(name, opts, emit); err != nil {
				return err
			}
			fmt.Printf("Reinstalled %q.\n", name)
			return nil
		},
	}
	cmd.Flags().BoolVar(&resetData, "reset-data", false, "wipe data dir (rename-aside) and recreate linked-site databases/buckets on the fresh service")
	cmd.Flags().BoolVar(&noSnapshot, "no-snapshot", false, "with --reset-data, skip the snapshot of every database taken before the data goes")
	return cmd
}

// migrateServiceUnits rewrites unit files for all globally configured services.
// This ensures BindForLAN and other install-time settings are applied even for
// services that already have a unit file on disk. Default presets are skipped
// when no quadlet exists for them (i.e. the user removed the service); without
// this skip a subsequent CLI invocation would silently recreate the quadlet.
func migrateServiceUnits() {
	for _, svc := range knownServices() {
		if !podman.QuadletInstalled("lerd-" + svc) {
			continue
		}
		ensureServiceQuadlet(svc) //nolint:errcheck
	}
	customs, _ := config.ListCustomServices()
	for _, svc := range customs {
		ensureCustomServiceQuadlet(svc) //nolint:errcheck
	}
}

// ensureServiceQuadlet writes the unit file for a default-preset service and
// reloads the service manager. Delegates to serviceops so install + runtime +
// MCP all generate byte-identical quadlets.
func ensureServiceQuadlet(name string) error {
	return serviceops.EnsureDefaultPresetQuadlet(name)
}

// ensureCustomServiceQuadlet defers to serviceops so the CLI and the MCP
// tools generate identical quadlets.
func ensureCustomServiceQuadlet(svc *config.CustomService) error {
	return serviceops.EnsureCustomServiceQuadlet(svc)
}

// installedServiceDefinition returns the definition a service quadlet should be
// written from. A site's .lerd.yaml keeps the copy it was linked with, while the
// installed YAML is the one reconcile keeps in sync with the store, so an
// install that preferred the site copy would put the service back on an image
// and a host port the store has since moved away from.
func installedServiceDefinition(name string, inline *config.CustomService) *config.CustomService {
	if installed, err := config.LoadCustomService(name); err == nil && installed != nil {
		return installed
	}
	return inline
}

// restoreInlineService brings back a site's inline service on install. A unit
// written without its definition runs as an orphan the rest of lerd calls not
// installed, so a service with no installed YAML gets the site's copy saved too.
func restoreInlineService(name string, inline *config.CustomService) error {
	def := installedServiceDefinition(name, inline)
	if _, err := config.LoadCustomService(name); err != nil {
		def.Name = name
		if err := config.SaveCustomService(def); err != nil {
			return err
		}
	}
	return ensureCustomServiceQuadlet(def)
}

// newServiceExposeCmd returns the `service expose` command.
func newServiceExposeCmd() *cobra.Command {
	var remove bool
	cmd := &cobra.Command{
		Use:   "expose <service> <host:container>",
		Short: "Add (or remove) an extra published port on a built-in service",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			name, port := args[0], args[1]
			if remove {
				if err := serviceops.RemoveExtraPort(name, port); err != nil {
					return err
				}
				fmt.Printf("Removed extra port %s from %s.\n", port, name)
				return nil
			}
			if err := serviceops.AddExtraPort(name, port); err != nil {
				return err
			}
			fmt.Printf("Added extra port %s to %s.\n", port, name)
			return nil
		},
	}
	cmd.Flags().BoolVar(&remove, "remove", false, "Remove the port mapping instead of adding it (accepts the host port or the full host:container spec)")
	return cmd
}

// printEnvVars prints the recommended .env variables for a service.
func printEnvVars(name string) {
	if envs := serviceEnvVars(name); len(envs) > 0 {
		fmt.Println("\nAdd to your .env:")
		for _, v := range envs {
			fmt.Println(v)
		}
		fmt.Println()
		return
	}
	// Fall back to custom service env_vars
	svc, err := config.LoadCustomService(name)
	if err != nil || len(svc.EnvVars) == 0 {
		return
	}
	fmt.Println("\nAdd to your .env:")
	for _, v := range svc.EnvVars {
		fmt.Println(v)
	}
	fmt.Println()
}

func newServicePinCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pin <service>",
		Short: "Pin a service so it is never auto-stopped",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if err := config.SetServicePinned(name, true); err != nil {
				return err
			}
			fmt.Printf("Pinned %s — it will not be auto-stopped when no sites use it.\n", name)
			if err := ensureServiceRunning(name); err != nil {
				feedback.Warn("could not start %s: %v", name, err)
			}
			return nil
		},
	}
}

func newServiceUnpinCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unpin <service>",
		Short: "Unpin a service so it can be auto-stopped when unused",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if err := config.SetServicePinned(name, false); err != nil {
				return err
			}
			fmt.Printf("Unpinned %s — it will be auto-stopped when no sites use it.\n", name)
			return nil
		},
	}
}

// newServicePortCmd returns the `service port` command, which moves a service's
// published host port (e.g. lerd-mysql 3306 → 3307) so a host server can keep the
// default port. The container-internal port is untouched. Works for any built-in
// or installed custom service.
func newServicePortCmd() *cobra.Command {
	var reset bool
	var container int
	cmd := &cobra.Command{
		Use:   "port <service> [port]",
		Short: "Set or reset a service's published host port",
		Long: `Move a service's published host port without touching its
container-internal port. For example:

    lerd service port mysql 3307

frees 127.0.0.1:3306 for a host-installed MySQL while lerd-mysql stays reachable
on 3307. Containerized apps reach the service over the lerd network by name, so
they are unaffected. Works for any built-in or installed service. Use --reset
(or "port mysql 0") to return to the default.

A multi-port service exposes more than its primary port (mailpit's 8025 web UI
behind the 1025 SMTP port). Target a specific mapping with --container, the
container-internal port of the mapping to move:

    lerd service port mailpit 8026 --container 8025`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			newPort := 0
			if !reset {
				if len(args) < 2 {
					return fmt.Errorf("provide a port, or pass --reset to use the default")
				}
				p, err := strconv.Atoi(args[1])
				if err != nil {
					return fmt.Errorf("invalid port %q: must be 0-65535", args[1])
				}
				newPort = p
			}
			set := func() (serviceops.PortChange, error) {
				if container > 0 {
					return serviceops.SetPublishedPortFor(name, container, newPort)
				}
				return serviceops.SetPublishedPort(name, newPort)
			}
			res, err := set()
			if err != nil {
				if errors.Is(err, serviceops.ErrPortInUse) {
					return fmt.Errorf("%w; pick another (check: %s)", err, FindListenerCmd(strconv.Itoa(newPort)))
				}
				return err
			}
			switch {
			case res.NoOp && res.Actual == 0:
				fmt.Printf("%s already uses its default published port.\n", name)
			case res.NoOp:
				fmt.Printf("%s is already published on port %d.\n", name, res.Actual)
			case !res.Installed && res.Requested == 0:
				fmt.Printf("%s is not installed; cleared its saved published-port override.\n", name)
			case !res.Installed:
				fmt.Printf("%s is not installed; saved published port %d for the next install.\n", name, res.Requested)
			case res.Actual == 0:
				fmt.Printf("Reset %s to its default published port.\n", name)
			case res.Requested == 0:
				fmt.Printf("%s stays published on 127.0.0.1:%d — a host server owns its default port.\n", name, res.Actual)
			default:
				fmt.Printf("lerd-%s now publishes 127.0.0.1:%d (container-internal port unchanged).\n", name, res.Actual)
				fmt.Printf("Update host clients pointed at lerd's %s to port %d; containerized apps are unaffected.\n", name, res.Actual)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&reset, "reset", false, "Reset to the preset default published port")
	cmd.Flags().IntVar(&container, "container", 0, "Container-internal port of a specific mapping to move (multi-port services)")
	return cmd
}

// sitesToRefreshForPortMove picks the sites whose .env has to follow a service's
// published port. Both host-proxy and native-runtime sites connect over loopback
// on that published port, so both go stale when it moves; container sites reach
// the service by name on its unchanged internal port. A site with no framework
// has no env mapping to write, and `lerd env` there only fails noisily.
func sitesToRefreshForPortMove(sites []config.Site, mode string) []config.Site {
	out := make([]config.Site, 0, len(sites))
	for _, s := range sites {
		if s.Framework == "" || !usesLoopbackServicesIn(&s, mode) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// portMoveEnvRefresh is the seam a port move re-runs a site's env through.
var portMoveEnvRefresh = runLerdEnvKeepingDB

// refreshHostProxySitesForService regenerates the .env of every host-proxy site
// that uses service, so a published-port change — set manually via `lerd service
// port` or by the auto port-ownership guard — is reflected in the loopback
// host:port those sites connect through. Container sites are left untouched: they
// reach the service by name over the lerd network on its unchanged
// container-internal port, which a published-port move never alters. Per site it
// warns rather than failing, so one unwritable site can't block the rest.
func refreshHostProxySitesForService(service string) {
	mode := config.PHPRuntimeContainer
	if cfg, err := config.LoadGlobal(); err == nil {
		mode = cfg.PHPRuntimeMode()
	}
	refreshed := 0
	sites := sitesToRefreshForPortMove(config.SitesUsingService(service), mode)
	announceEnvSweep(sites)
	for _, s := range sites {
		if err := portMoveEnvRefresh(s.Path); err != nil {
			fmt.Printf("Warning: could not refresh site %q for the new %s port: %v\n", s.Name, service, err)
			continue
		}
		refreshed++
	}
	if refreshed > 0 {
		fmt.Printf("Refreshed %d site(s) to follow %s's published port.\n", refreshed, service)
	}
}

// Wire the port-ownership guard's shift callback to the host-proxy refresh so any
// quadlet-write path that auto-shifts a DB port (install, start, reinstall) keeps
// host-proxy sites pointed at the right loopback port. `lerd service port` silences
// this hook and refreshes once itself (see newServicePortCmd).
func init() {
	serviceops.OnPublishedPortShift = func(service string, _ int) {
		refreshHostProxySitesForService(service)
	}
	// Route reconcile's "is the unit installed" check through the platform
	// service manager (launchd plist on macOS, .container quadlet on Linux) so
	// it matches `lerd start`'s notion of an installed unit.
	serviceops.UnitInstalledFn = services.Mgr.ContainerUnitInstalled
	// Drop-in alternatives for missing depends_on (mariadb for mysql, valkey
	// for redis) come from the store index so a clean box that has not cached
	// those presets yet still sees them in the error — ListPresets alone only
	// has the embedded defaults plus whatever is already fetched.
	serviceops.ListStoreDropIns = listStoreDropIns
}

var (
	storeDropInMu    sync.Mutex
	storeDropInIdx   *store.ServiceIndex
	storeDropInIdxAt time.Time
)

func listStoreDropIns(dep string) []string {
	storeDropInMu.Lock()
	defer storeDropInMu.Unlock()
	if storeDropInIdx == nil || time.Since(storeDropInIdxAt) > 5*time.Minute {
		if idx, err := store.NewServiceClient().FetchServiceIndex(); err == nil {
			storeDropInIdx = idx
			storeDropInIdxAt = time.Now()
		}
	}
	if storeDropInIdx == nil {
		return nil
	}
	var out []string
	for _, e := range storeDropInIdx.Services {
		if e.Family == dep || e.EnvRole == dep {
			out = append(out, e.Name)
		}
	}
	return out
}

// autoStopUnusedServices stops any running service that has no active sites
// referencing it and was not manually started by the user.
func autoStopUnusedServices() {
	candidates := knownServices()
	if customs, err := config.ListCustomServices(); err == nil {
		for _, c := range customs {
			candidates = append(candidates, c.Name)
		}
	}
	for _, name := range candidates {
		if config.CountSitesUsingService(name) == 0 && !config.ServiceIsManuallyStarted(name) && !config.ServiceIsPinned(name) {
			unit := "lerd-" + name
			running, _ := podman.ContainerRunning(unit)
			if !running {
				status, _ := podman.UnitStatus(unit)
				running = status == "active" || status == "activating"
			}
			if running {
				// Soft stop only: do not go through StopService, which sets the
				// paused flag. Auto-stop means "nothing needs this right now",
				// not "the user manually stopped it"; lerd start must bring
				// redis/mailpit back the way it did before the shared lifecycle.
				_ = serviceops.StopWithDependents(name)
			}
		}
	}
}

// activePHPVersions returns the set of PHP versions actually in use by
// non-ignored, non-paused sites.
func activePHPVersions() map[string]bool { return lifecycle.ActivePHPVersions() }

// activeFrankenPHPVersions returns the distinct, normalized PHP versions used by
// non-ignored, non-paused FrankenPHP sites, for derived-image rebuild detection.
func activeFrankenPHPVersions() []string {
	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range reg.Sites {
		if s.Ignored || s.Paused || !s.IsFrankenPHP() {
			continue
		}
		v := config.NormalizeFrankenPHPVersion(s.PHPVersion)
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// stopUnusedNativePools stops the running native pools no active version needs.
func stopUnusedNativePools(installed []string, active map[string]bool, running func(string) bool, stop func(string) error) {
	for _, v := range installed {
		if active[v] || !running(v) {
			continue
		}
		if err := stop(v); err != nil {
			feedback.Warn("stopping native php-fpm %s: %v", v, err)
		}
	}
}

// fpmRunsACommand reports whether a PHP-FPM container has a command running in
// it; a seam so a test stands in for podman.
var fpmRunsACommand = func(container string) bool {
	// Processes, not ExecIDs: podman keeps a detached exec's ID after it ends.
	out, err := podman.Run("top", container, "args")
	if err != nil {
		return false
	}
	return fpmTopHasCommand(out)
}

// fpmTopHasCommand reports whether `podman top <fpm> args` lists any process
// besides php-fpm itself, after the header line.
func fpmTopHasCommand(out string) bool {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for _, l := range lines[1:] {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "php-fpm") {
			return true
		}
	}
	return false
}

// StopUnusedFPMs stops every PHP-FPM no active site or worktree needs, keeping
// the default version; the watcher runs it once after login.
func StopUnusedFPMs() { autoStopUnusedFPMs() }

// phpVersionsKept is every PHP version lerd keeps running: the active sites',
// the default for the php and composer shims, and under the native runtime any
// a worktree pins.
func phpVersionsKept() map[string]bool {
	kept := activePHPVersions()
	if kept == nil {
		kept = map[string]bool{}
	}
	if cfg, err := config.LoadGlobal(); err == nil && cfg != nil {
		kept[cfg.PHP.DefaultVersion] = true
	}
	if !lifecycle.FPMContainersWanted() {
		for _, v := range nativeVersionsWanted() {
			kept[v] = true
		}
	}
	return kept
}

// autoStopUnusedFPMs stops any PHP-FPM container or native pool whose PHP version is no longer
// referenced by any active (non-ignored, non-paused) site.
func autoStopUnusedFPMs() {
	versions, err := phpPkg.ListInstalled()
	if err != nil {
		return
	}
	active := phpVersionsKept()
	if !lifecycle.FPMContainersWanted() {
		stopUnusedNativePools(nativephp.ListInstalled(), active, nativephp.Running, nativephp.Stop)
	}
	for _, v := range versions {
		if active[v] {
			continue
		}
		unit := "lerd-php" + strings.ReplaceAll(v, ".", "") + "-fpm"
		status, _ := podman.UnitStatus(unit)
		if (status == "active" || status == "activating") && !fpmRunsACommand(unit) {
			if err := podman.StopUnit(unit); err != nil {
				feedback.Warn("stopping %s: %v", unit, err)
			}
		}
	}
}

// serviceInactiveReason returns an extra note for an inactive service explaining
// why it is stopped, if the reason is that no sites are using it.
func serviceInactiveReason(name string) string {
	if config.ServiceIsIdleSuspended(name) {
		return " (sleeping, wakes on the next request)"
	}
	if config.CountSitesUsingService(name) == 0 {
		return " (no sites using this service)"
	}
	return ""
}

// colorStatus returns an ANSI-colored status string.
func colorStatus(status string) string {
	switch status {
	case "active":
		return feedback.Green(status)
	case "inactive":
		return feedback.Amber(status)
	case "failed":
		return feedback.Red(status)
	default:
		return status
	}
}

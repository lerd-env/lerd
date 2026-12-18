package cli

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
	"github.com/geodro/lerd/internal/webserver"
	"github.com/spf13/cobra"
)

// NewNginxPortsCmd returns the nginx:ports command, which moves nginx to other
// host ports on a machine where something else owns 80 and 443.
func NewNginxPortsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "nginx:ports [<http> <https> | default]",
		Short: "Show or change the host ports nginx serves sites on",
		Long: `Moves nginx to other host ports, for a machine where another program owns 80
and 443. Sites are then reached with the port, as in https://myapp.test:18443.

  lerd nginx:ports              Show the current ports
  lerd nginx:ports 18080 18443  Move to these HTTP and HTTPS ports
  lerd nginx:ports default      Go back to 80 and 443

A port another program already holds is refused, and so is 443 for HTTP or 80 for
HTTPS. If nginx does not start on the new ports, the old ones are put back. A
port below 1024 can ask for sudo.`,
		Args: cobra.MaximumNArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				httpPort, httpsPort := config.NginxPorts()
				fmt.Printf("HTTP:  %d\nHTTPS: %d\n", httpPort, httpsPort)
				return nil
			}
			httpPort, httpsPort, err := parseNginxPorts(args)
			if err != nil {
				return err
			}
			feedback.Begin()
			if err := SetNginxPorts(httpPort, httpsPort); err != nil {
				return err
			}
			ports := feedback.Val(fmt.Sprintf("%d and %d", httpPort, httpsPort))
			if !portsNginxRunningFn() {
				feedback.Done("nginx is stopped, it will serve on " + ports + " once lerd starts")
				return nil
			}
			feedback.Done("nginx serves on " + ports)
			return nil
		},
	}
}

func parseNginxPorts(args []string) (httpPort, httpsPort int, err error) {
	if len(args) == 1 && args[0] == "default" {
		return 80, 443, nil
	}
	if len(args) != 2 {
		return 0, 0, errors.New("give both ports, HTTP then HTTPS, or `default` for 80 and 443")
	}
	var ports [2]int
	for i, a := range args {
		n, err := strconv.Atoi(a)
		if err != nil || n < 1 || n > 65535 {
			return 0, 0, fmt.Errorf("invalid port %q, expected a number between 1 and 65535", a)
		}
		ports[i] = n
	}
	if ports[0] == ports[1] {
		return 0, 0, errors.New("HTTP and HTTPS need two different ports")
	}
	// Containers reach nginx directly, where 80 and 443 always keep their own protocol.
	if ports[0] == 443 {
		return 0, 0, errors.New("port 443 is for HTTPS, give another port for HTTP")
	}
	if ports[1] == 80 {
		return 0, 0, errors.New("port 80 is for HTTP, give another port for HTTPS")
	}
	return ports[0], ports[1], nil
}

// Seams so a test never reads or restarts the developer's own nginx.
var (
	portsListFn         = PortListOutput
	portsNginxRunningFn = webserver.Running
	portsApplyFn        = applyNginxPorts
	portsFollowFn       = followNginxPorts
)

// SetNginxPorts moves nginx to these host ports and puts the old ones back when
// it does not come up on them. A stopped nginx is left stopped.
func SetNginxPorts(httpPort, httpsPort int) error {
	running := portsNginxRunningFn()
	if err := refuseTakenNginxPorts(running, httpPort, httpsPort); err != nil {
		return err
	}
	oldHTTP, oldHTTPS := config.NginxPorts()
	if err := saveNginxPorts(httpPort, httpsPort); err != nil {
		return err
	}
	err := portsApplyFn(running)
	if err == nil {
		portsFollowFn(oldHTTP, oldHTTPS)
		return nil
	}
	err = fmt.Errorf("moving nginx to %d and %d: %w", httpPort, httpsPort, err)
	if back := saveNginxPorts(oldHTTP, oldHTTPS); back != nil {
		return errors.Join(err, back)
	}
	if back := portsApplyFn(running); back != nil {
		return errors.Join(err, fmt.Errorf("going back to %d and %d: %w", oldHTTP, oldHTTPS, back))
	}
	return fmt.Errorf("%w (back on %d and %d)", err, oldHTTP, oldHTTPS)
}

// refuseTakenNginxPorts names a port another program listens on, or one lerd uses
// itself, running or not. One nginx has now is its own while it runs, or while
// macOS's forward holds it for nginx.
func refuseTakenNginxPorts(running bool, ports ...int) error {
	listening := portsListFn()
	oldHTTP, oldHTTPS := config.NginxPorts()
	for _, p := range ports {
		port := strconv.Itoa(p)
		if owner := lerdPortOwner(p); owner != "" && p != oldHTTP && p != oldHTTPS {
			return fmt.Errorf("port %d is used by %s, give another one", p, owner)
		}
		if !PortInUseIn(port, listening) {
			continue
		}
		if (p == oldHTTP || p == oldHTTPS) && (running || portOwnedByMachineProxy(port, listening)) {
			continue
		}
		return fmt.Errorf("port %d is already in use, find what holds it with: %s", p, FindListenerCmd(port))
	}
	return nil
}

// lerdPortOwner names what in this lerd holds a host port, "" for none. Presets
// nobody installed are left out, as one installed later picks a free port.
func lerdPortOwner(port int) string {
	switch port {
	case forwarderPort:
		return "lerd's DNS"
	case 7073:
		return "lerd's dashboard"
	case config.XdebugClientPort:
		return "Xdebug"
	}
	var names []string
	if cfg, err := config.LoadGlobal(); err == nil {
		names = slices.Sorted(maps.Keys(cfg.Services))
	}
	customs, _ := config.ListCustomServices()
	for _, svc := range customs {
		names = append(names, svc.Name)
	}
	for _, name := range names {
		if !config.ServiceEntryOrphaned(name) && slices.Contains(config.HostPortsFor(name), port) {
			return name
		}
	}
	if held, _ := siteHostPorts(""); held[port] {
		return "a site's dev server"
	}
	return ""
}

func saveNginxPorts(httpPort, httpsPort int) error {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort = httpPort, httpsPort
	return config.SaveGlobal(cfg)
}

// applyNginxPorts brings the system, the configs and nginx in line with the
// saved ports. Every vhost is rewritten, since the HTTPS redirect names the port.
func applyNginxPorts(running bool) error {
	// No DNS grant is wanted here, only what publishing the ports needs.
	if err := runSystemSetup(false); err != nil {
		return err
	}
	reg, err := config.LoadSites()
	if err != nil {
		return fmt.Errorf("reading the sites: %w", err)
	}
	// On macOS the ports decide whether nginx can run on the host.
	moved, err := webserver.Place()
	if err != nil {
		return fmt.Errorf("placing nginx: %w", err)
	}
	if moved && !moveOnHostFn() {
		moveEnsureImageFn()
	}
	rewriteAllNginxConfigs(reg.Sites)
	rewakeSleepingSites(reg.Sites)
	if _, err := moveRewriteUnitFn(); err != nil {
		return fmt.Errorf("writing the nginx unit: %w", err)
	}
	if !running {
		return podman.DaemonReloadFn()
	}
	if err := moveRestartUnitFn(); err != nil {
		return fmt.Errorf("starting nginx: %w", err)
	}
	httpPort, _ := config.NginxPorts()
	if !answersOn(httpPort, 10*time.Second) {
		return fmt.Errorf("nothing answers on port %d after the restart", httpPort)
	}
	if err := moveContainerHostsFn(); err != nil {
		feedback.Warn("pointing containers at nginx: %v", err)
	}
	// LAN and public shares live in lerd-ui and keep the ports they started with. A
	// lerd share in a terminal looks them up itself.
	if services.Mgr.IsActive("lerd-ui") {
		if err := services.Mgr.Restart("lerd-ui"); err != nil {
			feedback.Warn("restarting lerd-ui, shares keep the old ports until it restarts: %v", err)
		}
	}
	return nil
}

// answersOn waits for a listener on port. It dials the name, so a bind on only
// one of IPv4 and IPv6 counts.
func answersOn(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("localhost", strconv.Itoa(port)), time.Second)
		if err == nil {
			conn.Close()
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// followNginxPorts moves what names a site's address on the old ports: the env of
// the site and its worktrees, its dev server's config and its Stripe listener.
// One site failing must not leave the rest behind, so each is only warned about.
func followNginxPorts(oldHTTP, oldHTTPS int) {
	reg, err := config.LoadSites()
	if err != nil {
		feedback.Warn("reading the sites, their URLs keep the old port: %v", err)
		return
	}
	for i := range reg.Sites {
		s := &reg.Sites[i]
		if s.Ignored {
			continue
		}
		oldPort := oldHTTP
		if s.Secured {
			oldPort = oldHTTPS
		}
		if err := config.MoveSiteURL(s.Path, s.PrimaryDomain(), s.Secured, oldPort); err != nil {
			feedback.Warn("moving the URL of %s: %v", s.Name, err)
		}
		if err := config.MoveServiceURLs(s.Path, oldHTTPS); err != nil {
			feedback.Warn("moving the service URLs of %s: %v", s.Name, err)
		}
		wts, _ := switchWorktreesFor(s.Path, s.PrimaryDomain())
		for _, wt := range wts {
			if err := gitpkg.SyncWorktreeURL(s.Path, wt.Path, wt.Domain, s.Secured); err != nil {
				feedback.Warn("moving the URL of %s: %v", wt.Domain, err)
			}
			if err := config.MoveServiceURLs(wt.Path, oldHTTPS); err != nil {
				feedback.Warn("moving the service URLs of %s: %v", wt.Domain, err)
			}
		}
		RefreshInstanceValues(s)
		if s.Paused {
			continue
		}
		RefreshDevServers(s)
		restartStripeIfActive(s)
	}
}

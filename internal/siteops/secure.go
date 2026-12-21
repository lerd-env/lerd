package siteops

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/webserver"
)

// Indirection points so tests can swap in inert stubs without touching mkcert,
// nginx, podman, or the daemon HTTP API. Production code uses the real impls.
var (
	secureCertFn   = certs.SecureSite
	unsecureCertFn = certs.UnsecureSite
	reissueCertFn  = certs.ReissueCertForWorktree
	nginxReloadFn  = webserver.Reload
	notifyDaemonFn = defaultNotifyDaemon
)

// defaultNotifyDaemon posts an action to the running lerd-ui daemon HTTP
// API. Best-effort: if the daemon isn't running, the systemd services it
// would have refreshed (Stripe listener, LAN share proxy) aren't being
// supervised anyway, so silently skipping the notification is correct.
func defaultNotifyDaemon(domain, action string) error {
	url := fmt.Sprintf("http://127.0.0.1:7073/api/sites/%s/%s", domain, action)
	req, err := http.NewRequest(http.MethodPost, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// The daemon's cross-origin gate blocks unsafe methods that can't prove
	// they came from a trusted local client; this header clears it.
	req.Header.Set("X-Lerd-CSRF", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// SetSecured toggles the site's TLS state and runs every step the toggle
// depends on. It is the single source of truth for "what happens when a
// site is secured/unsecured"; CLI, UI, and MCP all call this with no
// per-caller variation so a new step added here applies everywhere.
//
// Steps:
//  1. Issue or remove the certificate (also regenerates the nginx vhost on disk).
//  2. Persist site.Secured to the registry.
//  3. Sync APP_URL and VITE_REVERB_HOST/SCHEME/PORT in the project's .env.
//  4. Update the per-project .lerd.yaml secured flag.
//  5. Reload nginx so the new vhost takes effect.
//  6. Notify the daemon to refresh dependent listeners (Stripe webhook URL,
//     LAN share proxy backend port). The daemon owns the in-process state
//     for these, so even callers running inside the daemon hit the same
//     HTTP endpoints; a tiny loopback roundtrip is the cost of having one
//     identical post-toggle path.
//  7. Realign the generated dev server config, and any dev server running on
//     the old scheme, with the site's new one.
//  8. Cascade to the group secondaries when the site is a secured group main,
//     and refuse to unsecure a secondary whose main is secured (see #811).
func SetSecured(site *config.Site, secured bool) error {
	_, err := SetSecuredCascade(site, secured)
	return err
}

// SetSecuredCascade is SetSecured, additionally naming the group secondaries it
// secured alongside a group main so a caller can report them. Securing a main
// silently changing other sites is the kind of thing a user should be told.
func SetSecuredCascade(site *config.Site, secured bool) ([]string, error) {
	if !secured {
		if main := securedMainOf(site); main != nil {
			return nil, fmt.Errorf("site %q is a secondary of the secured group main %q: on plain HTTP its subdomain would be served by the main's *.%s wildcard over https. Unsecure %q first",
				site.Name, main.Name, main.PrimaryDomain(), main.Name)
		}
	}
	if secured {
		// HTTPS needs the lerd-managed DNS/cert layer; gate here so UI and MCP
		// callers fail the same clean way the CLI does instead of erroring deep
		// in the cert layer.
		if gcfg, _ := config.LoadGlobal(); !gcfg.DNSManaged() {
			return nil, certs.ErrDNSDisabled
		}
		if err := secureCertFn(*site); err != nil {
			return nil, fmt.Errorf("issuing certificate: %w", err)
		}
	} else {
		if err := unsecureCertFn(*site); err != nil {
			return nil, fmt.Errorf("removing certificate: %w", err)
		}
	}
	site.Secured = secured
	// An explicit toggle outranks the scheme remembered across a DNS disable.
	site.SecuredBeforeDNSOff = false
	if err := config.AddSite(*site); err != nil {
		return nil, fmt.Errorf("updating site registry: %w", err)
	}
	_ = config.SyncSiteURL(site.Path, site.PrimaryDomain(), secured)
	_ = config.SetProjectSecured(site.Path, secured)
	// Values naming the site are rewritten once the registry and .env hold the
	// new scheme, as a DNS toggle does, so an app of its project reads it too.
	config.RefreshInstanceValues(site)
	if err := nginxReloadFn(); err != nil {
		return nil, fmt.Errorf("reloading nginx: %w", err)
	}
	// The command prints the new URL as its result, so it must not return while
	// the previous vhost is still answering: nginx reload is asynchronous, and
	// opening that URL straight away is the obvious next thing to do.
	waitSchemeServedFn(site.PrimaryDomain(), secured)
	_ = notifyDaemonFn(site.PrimaryDomain(), "stripe:refresh")
	_ = notifyDaemonFn(site.PrimaryDomain(), "lan:refresh")
	RefreshDevServers(site)
	payload := plugins.SitePayload(site)
	payload["secured"] = strconv.FormatBool(secured)
	plugins.Emit(plugins.EventSiteSecured, payload)
	if secured && site.IsGroupMain() {
		return cascadeGroupSecondaries(site)
	}
	return nil, nil
}

// RenewCert force-reissues a secured site's TLS certificate on demand, resetting
// its validity window, and reloads nginx so the fresh cert takes effect. The new
// cert covers the site's own domains plus every worktree wildcard SAN, matching
// what securing the site issues. This is the manual counterpart to the automatic
// self-heal (certs.EnsureCert reissues only an aging cert on start/watcher pass);
// callers reach for it to reset the clock without toggling HTTPS off and on. It
// is the single source of truth shared by the CLI and MCP renew paths.
func RenewCert(site *config.Site) error {
	if !site.Secured {
		return fmt.Errorf("site %q is not secured, run 'lerd secure' first", site.Name)
	}
	if err := reissueCertFn(*site); err != nil {
		return fmt.Errorf("reissuing certificate: %w", err)
	}
	if err := nginxReloadFn(); err != nil {
		return fmt.Errorf("reloading nginx: %w", err)
	}
	return nil
}

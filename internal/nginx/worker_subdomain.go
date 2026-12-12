package nginx

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/geodro/lerd/internal/config"
)

// subVhostConf names a vhost lerd writes beside a site's own, a worker's or an
// instance's, after its site rather than its host, so the worktree sweeps over
// *.<primary>.conf never take it.
func subVhostConf(primary, kind, label string) string {
	return primary + "." + kind + "-" + label + ".conf"
}

func removeSubVhostsOf(primary, kind string) {
	matches, _ := filepath.Glob(filepath.Join(config.NginxConfD(), subVhostConf(primary, kind, "*")))
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

// syncWorkerSubdomainVhosts rewrites the vhosts serving the site's workers on
// their own subdomain and drops any no longer declared. A worktree vhost on the
// same host is removed, since nginx would keep answering from it.
func syncWorkerSubdomainVhosts(site config.Site, phpVersion string, ssl bool) {
	removeSubVhostsOf(site.PrimaryDomain(), "worker")
	vhosts, refused := workerSubdomainVhosts(site, phpVersion, ssl)
	for _, msg := range refused {
		fmt.Fprintln(os.Stderr, "lerd: "+msg)
	}
	for _, label := range slices.Sorted(maps.Keys(vhosts)) {
		if !strings.Contains(label, ".") {
			_ = RemoveVhost(label + "." + site.PrimaryDomain())
		}
		if err := writeSiteConf(subVhostConf(site.PrimaryDomain(), "worker", label), vhosts[label]); err != nil {
			fmt.Fprintf(os.Stderr, "lerd: worker subdomain %q not served: %v\n", label, err)
		}
	}
}

// workerSubdomainVhosts renders each worker's subdomain vhost, keyed by label or
// <label>.<instance>, and names every claim refused. While the site waits on a
// sleeping service its wildcard serves the waking page instead.
func workerSubdomainVhosts(site config.Site, phpVersion string, ssl bool) (map[string][]byte, []string) {
	if !site.ServesWorkerSubdomains() || siteWaitsOnSleepingService(site.Name) {
		return nil, nil
	}
	fw, ok := config.GetFrameworkForDir(site.Framework, site.Path)
	if !ok {
		return nil, nil
	}
	vhosts := map[string][]byte{}
	owners := map[string]string{}
	var refused []string
	for _, np := range fw.Proxies() {
		label := np.Proxy.Subdomain
		onSite, insts := site.ProxyTargets(fw, np)
		if label == "" || (!onSite && len(insts) == 0) {
			continue
		}
		if first, taken := owners[label]; taken {
			refused = append(refused, fmt.Sprintf("worker %q subdomain not served: %q is already claimed by worker %q", np.Worker, label, first))
			continue
		}
		owners[label] = np.Worker
		targets := map[string]*config.Instance{}
		if onSite {
			targets[label] = nil
		}
		for i := range insts {
			targets[label+"."+insts[i].Name] = &insts[i]
		}
		for key, inst := range targets {
			rendered, err := renderWorkerSubdomainVhost(site, np, inst, phpVersion, ssl)
			if err != nil {
				refused = append(refused, fmt.Sprintf("worker %q subdomain not served: %v", np.Worker, err))
				continue
			}
			vhosts[key] = rendered
		}
	}
	return vhosts, refused
}

// renderWorkerSubdomainVhost proxies the whole of <label>.<primary> to the
// worker, or <label>.<instance domain> to an instance's, under the site's
// certificate, which already carries both wildcards.
func renderWorkerSubdomainVhost(site config.Site, np config.NamedProxy, inst *config.Instance, phpVersion string, ssl bool) ([]byte, error) {
	label := np.Proxy.Subdomain
	if err := config.ValidateSubdomainLabel(label); err != nil {
		return nil, err
	}
	parent := site.PrimaryDomain()
	if inst != nil {
		parent = inst.PrimaryDomain()
	}
	host := label + "." + parent
	if owner, err := config.FindSiteByDomain(host); err == nil {
		return nil, fmt.Errorf("%s is served by site %q", host, owner.Name)
	}
	upstream, _ := fpmUpstream(&site, phpVersion)
	if np.Proxy.OnHost() {
		upstream = hostProxyUpstream()
	}
	name := "vhost-custom.conf.tmpl"
	if ssl {
		name = "vhost-custom-ssl.conf.tmpl"
	}
	tmplData, err := GetTemplate(name)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New(strings.TrimSuffix(name, ".conf.tmpl")).Parse(string(tmplData))
	if err != nil {
		return nil, err
	}
	data := VhostData{
		Domain:          host,
		ServerNames:     host,
		CustomContainer: upstream,
		CustomPort:      site.WorkerProxyPort(np, inst),
		RequestTimeout:  resolveRequestTimeout(site.Path, phpVersion),
	}
	if ssl {
		data.CertDomain = site.PrimaryDomain()
	}
	return renderVhost(tmpl, data)
}

// workerVhostDrift names the first worker vhost on disk that differs from what
// lerd would write: missing, changed, or left over from an undeclared label.
func workerVhostDrift(site config.Site) (path, detail string) {
	want, _ := workerSubdomainVhosts(site, sitePHPVersion(site), site.Secured)
	return subVhostDrift(site.PrimaryDomain(), "worker", want)
}

// subVhostDrift compares the vhosts of one kind lerd writes beside a site's own,
// keyed by label, with the files on disk named by subVhostConf.
func subVhostDrift(primary, kind string, want map[string][]byte) (path, detail string) {
	for _, label := range slices.Sorted(maps.Keys(want)) {
		path = filepath.Join(config.NginxConfD(), subVhostConf(primary, kind, label))
		current, err := os.ReadFile(path)
		if err != nil {
			return path, "no " + kind + " vhost on disk for " + label + " of " + primary
		}
		if !bytes.Equal(current, want[label]) {
			return path, firstDifference(string(current), string(want[label]))
		}
	}
	matches, _ := filepath.Glob(filepath.Join(config.NginxConfD(), subVhostConf(primary, kind, "*")))
	for _, m := range matches {
		label := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(m), primary+"."+kind+"-"), ".conf")
		if _, ok := want[label]; !ok {
			return m, "carries a " + kind + " vhost for " + label + " of " + primary + ", which lerd no longer writes"
		}
	}
	return "", ""
}

package nginx

import (
	"fmt"
	"html"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
)

// servedInstances is the site's instances, or none when it declares none or
// lerd refused them, which the link summary has already reported.
func servedInstances(site config.Site) []config.Instance {
	insts, err := site.Instances()
	if err != nil {
		return nil
	}
	return insts
}

// renderServedFPMVhost renders what the site's own domain serves: the app, or
// for a site run as instances, the page that lists them.
func renderServedFPMVhost(site config.Site, phpVersion string, ssl bool) ([]byte, error) {
	if len(servedInstances(site)) == 0 {
		return renderFPMVhost(site, phpVersion, ssl)
	}
	page, err := instancesPageFile(site.PrimaryDomain())
	if err != nil {
		return nil, err
	}
	site.Secured = ssl
	return []byte(landingVhostConf(site, config.PausedDir(), page)), nil
}

// withInstanceDomains adds the instances' domains to the site's own, for the
// pages that stand in for the whole site while it is paused or waking.
func withInstanceDomains(site config.Site) config.Site {
	site.Domains = slices.Clone(site.Domains)
	for _, inst := range servedInstances(site) {
		site.Domains = append(site.Domains, inst.Domains...)
	}
	return site
}

// syncSubVhosts rewrites every vhost lerd writes beside the site's own.
func syncSubVhosts(site config.Site, phpVersion string, ssl bool) {
	syncWorkerSubdomainVhosts(site, phpVersion, ssl)
	syncInstanceVhosts(site, phpVersion, ssl)
}

// removeSubVhosts drops every vhost lerd writes beside the site's own, and the
// page that lists its instances.
func removeSubVhosts(primary string) {
	removeSubVhostsOf(primary, "worker")
	removeInstanceVhosts(primary)
}

// removeInstanceVhosts drops the instances' vhosts written beside primary's
// own and the page listing them.
func removeInstanceVhosts(primary string) {
	page, err := instancesPageFile(primary)
	if err != nil {
		return
	}
	removeSubVhostsOf(primary, "instance")
	_ = os.Remove(filepath.Join(config.PausedDir(), page))
}

// syncInstanceVhosts writes one vhost per instance and the page listing them,
// and drops what no longer is declared. A worktree vhost on an instance's
// host is removed, since nginx would keep answering from it.
func syncInstanceVhosts(site config.Site, phpVersion string, ssl bool) {
	primary := site.PrimaryDomain()
	if _, err := instancesPageFile(primary); err != nil {
		fmt.Fprintf(os.Stderr, "lerd: instances of %s not served: %v\n", site.Name, err)
		return
	}
	removeInstanceVhosts(primary)
	vhosts, refused := instanceVhosts(site, phpVersion, ssl)
	for _, msg := range refused {
		fmt.Fprintln(os.Stderr, "lerd: "+msg)
	}
	insts := servedInstances(site)
	if len(insts) == 0 {
		return
	}
	if err := writeInstancesPage(primary, insts); err != nil {
		fmt.Fprintf(os.Stderr, "lerd: page listing the instances of %s not written: %v\n", site.Name, err)
	}
	for _, inst := range insts {
		if _, ok := vhosts[inst.Name]; !ok {
			continue
		}
		for _, d := range inst.Domains {
			_ = RemoveVhost(d)
		}
		if err := writeSiteConf(subVhostConf(primary, "instance", inst.Name), vhosts[inst.Name]); err != nil {
			fmt.Fprintf(os.Stderr, "lerd: instance %q not served: %v\n", inst.Name, err)
		}
	}
}

// instanceVhosts renders the vhost of each instance, keyed by name, and names
// every instance refused. While the site waits on a sleeping service its
// landing vhost carries the instances' domains instead.
func instanceVhosts(site config.Site, phpVersion string, ssl bool) (map[string][]byte, []string) {
	if siteWaitsOnSleepingService(site.Name) {
		return nil, nil
	}
	vhosts := map[string][]byte{}
	var refused []string
	for _, inst := range servedInstances(site) {
		if err := site.InstanceDomainsFree(inst); err != nil {
			refused = append(refused, fmt.Sprintf("instance %q not served: %v", inst.Name, err))
			continue
		}
		rendered, err := renderFPMVhostAs(site, phpVersion, ssl, &inst)
		if err != nil {
			refused = append(refused, fmt.Sprintf("instance %q not served: %v", inst.Name, err))
			continue
		}
		vhosts[inst.Name] = rendered
	}
	return vhosts, refused
}

// instanceVhostDrift is workerVhostDrift for the instances' vhosts.
func instanceVhostDrift(site config.Site) (path, detail string) {
	if _, err := instancesPageFile(site.PrimaryDomain()); err != nil {
		return "", ""
	}
	want, _ := instanceVhosts(site, sitePHPVersion(site), site.Secured)
	for name, rendered := range want {
		want[name] = asHost(rendered)
	}
	return subVhostDrift(site.PrimaryDomain(), "instance", want)
}

// MissingInstanceVhost names an instance lerd would serve on the site's domain
// or a worktree's that has no vhost on disk, or is "" when none is missing or
// the site serves a page lerd swapped in, such as a paused site's.
func MissingInstanceVhost(site config.Site) string {
	if len(servedInstances(site)) == 0 {
		return ""
	}
	if _, ok, err := renderSiteVhost(site); err != nil || !ok {
		return ""
	}
	if _, err := instancesPageFile(site.PrimaryDomain()); err != nil {
		return ""
	}
	want, _ := instanceVhosts(site, sitePHPVersion(site), site.Secured)
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if !confExists(subVhostConf(site.PrimaryDomain(), "instance", name)) {
			return name
		}
	}
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range wts {
		if site.WorktreeInstanceClash(wt.Path).Taken() {
			continue
		}
		for _, inst := range servedInstances(site) {
			host := inst.WorktreeDomain(wt.Branch)
			if !hostServedBySite(host) && !confExists(subVhostConf(wt.Domain, "instance", inst.Name)) {
				return host
			}
		}
	}
	return ""
}

func confExists(name string) bool {
	_, err := os.Stat(filepath.Join(config.NginxConfD(), name))
	return err == nil
}

// writeWorktreeInstanceVhosts serves a worktree of an app with instances as the
// app is served: its own domain lists the instances, and each answers on its
// own domain with the worktree's label in front, <label>.<instance domain>.
func writeWorktreeInstanceVhosts(tmpl *template.Template, data VhostData, parent config.Site, insts []config.Instance) error {
	domain := data.Domain
	page, err := instancesPageFile(domain)
	if err != nil {
		return err
	}
	removeSubVhostsOf(domain, "instance")
	served := make([]config.Instance, 0, len(insts))
	for _, inst := range insts {
		inst = parent.WorktreeInstance(inst, data.LerdBranch)
		host := inst.PrimaryDomain()
		if hostServedBySite(host) {
			continue
		}
		vh := data
		vh.Domain, vh.ServerNames, vh.LerdInstance = host, host+" *."+host, inst.Name
		rendered, err := renderVhost(tmpl, vh)
		if err != nil {
			return err
		}
		if err := writeSiteConf(subVhostConf(domain, "instance", inst.Name), rendered); err != nil {
			return err
		}
		served = append(served, inst)
	}
	if err := writeInstancesPage(domain, served); err != nil {
		return err
	}
	return writeConfD(domain, []byte(landingVhostConfFor(domain+" *."+domain, data.CertDomain, data.CertDomain != "", config.PausedDir(), page)))
}

// pausedWorktreeInstanceHosts drops the vhosts of the instances a worktree on
// domain serves and names their hosts, for its paused page to answer on.
func pausedWorktreeInstanceHosts(domain, parentDomain string) []string {
	removeInstanceVhosts(domain)
	parent, err := config.FindSiteByDomain(parentDomain)
	if err != nil {
		return nil
	}
	label := strings.TrimSuffix(domain, "."+parentDomain)
	var names []string
	for _, inst := range servedInstances(*parent) {
		host := inst.WorktreeDomain(label)
		if !hostServedBySite(host) {
			names = append(names, host, "*."+host)
		}
	}
	return names
}

// instancesPageFile names the page listing a site's instances, beside its paused
// and waking pages. It refuses a domain that could name a path elsewhere, as
// applog.ResolveLogFilePath refuses a log name, and every instance file needs it.
func instancesPageFile(primary string) (string, error) {
	if primary == "" || strings.ContainsAny(primary, "/\\") || strings.Contains(primary, "..") {
		return "", fmt.Errorf("domain %q cannot name a file", primary)
	}
	return "instances-" + primary + ".html", nil
}

func writeInstancesPage(primary string, insts []config.Instance) error {
	page, err := instancesPageFile(primary)
	if err != nil {
		return err
	}
	dir := config.PausedDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	path := filepath.Join(dir, page)
	config.GuardRealWrite(path)
	return WriteFileAtomic(path, []byte(instancesPageHTML(primary, insts)), 0644)
}

// instancesPageHTML lists the instances as links. The script keeps the scheme
// and port the visitor came in on, which nginx may publish off 80 and 443.
func instancesPageHTML(primary string, insts []config.Instance) string {
	var items strings.Builder
	for _, inst := range insts {
		host := html.EscapeString(inst.PrimaryDomain())
		fmt.Fprintf(&items, "      <a class=\"btn-secondary\" data-host=\"%s\" href=\"//%s/\">%s <span>%s</span></a>\n",
			host, host, html.EscapeString(inst.Name), host)
	}
	return `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Instances — Lerd</title>
  <style>
` + StatusPageFrameCSS + StatusPageTextCSS + `    .instances { display: flex; flex-direction: column; gap: 0.5rem; }
    .btn-secondary { display: flex; justify-content: space-between; padding: 0.6rem 0.9rem; border-radius: 6px; text-decoration: none; background: #262a36; color: #e5e7eb; border: 1px solid #2d3142; }
    .btn-secondary:hover { background: #2d3142; }
    .btn-secondary span { color: #9ca3af; font-size: 0.8rem; }
  </style>
</head>
<body>
  <div class="card">
    ` + StatusPageLogo + `
    <h1>Instances</h1>
    <p class="host">` + html.EscapeString(primary) + `</p>
    <p>This app runs as several instances. Open one:</p>
    <div class="instances">
` + items.String() + `    </div>
  </div>
  <script>
    for (const a of document.querySelectorAll('a[data-host]')) {
      a.href = location.protocol + '//' + a.dataset.host + (location.port ? ':' + location.port : '') + '/';
    }
  </script>
</body>
</html>
`
}

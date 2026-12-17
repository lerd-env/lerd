package nginx

import (
	"fmt"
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

// renderServedFPMVhost renders what the site's own domain serves: the app, as
// its main checkout, whether or not it also runs instances.
func renderServedFPMVhost(site config.Site, phpVersion string, ssl bool) ([]byte, error) {
	return renderFPMVhost(site, phpVersion, ssl)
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

// removeSubVhosts drops every vhost lerd writes beside the site's own.
func removeSubVhosts(primary string) {
	removeSubVhostsOf(primary, "worker")
	removeInstanceVhosts(primary)
}

// removeInstanceVhosts drops the instances' vhosts written beside primary's own.
func removeInstanceVhosts(primary string) {
	if checkVhostPrimary(primary) != nil {
		return
	}
	removeSubVhostsOf(primary, "instance")
}

// syncInstanceVhosts writes one vhost per instance and drops what no longer
// is declared. A worktree vhost on an instance's
// host is removed, since nginx would keep answering from it.
func syncInstanceVhosts(site config.Site, phpVersion string, ssl bool) {
	primary := site.PrimaryDomain()
	if err := checkVhostPrimary(primary); err != nil {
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
	if checkVhostPrimary(site.PrimaryDomain()) != nil {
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
	if checkVhostPrimary(site.PrimaryDomain()) != nil {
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

// InstanceVhostsOutOfStep names the declared instances lerd would serve that
// have no vhost, and those with one that are no longer declared. Both are none
// while the app itself is not served, or a paused or waking page stands in.
func InstanceVhostsOutOfStep(site config.Site) (missing, stale []string) {
	primary := site.PrimaryDomain()
	if checkVhostPrimary(primary) != nil || !confExists(primary+".conf") || siteWaitsOnSleepingService(site.Name) {
		return nil, nil
	}
	if _, ok, err := renderSiteVhost(site); err != nil || !ok {
		return nil, nil
	}
	want, _ := instanceVhosts(site, sitePHPVersion(site), site.Secured)
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if !confExists(subVhostConf(primary, "instance", name)) {
			missing = append(missing, name)
		}
	}
	declared := config.DeclaredInstanceNames(site.Path)
	matches, _ := filepath.Glob(filepath.Join(config.NginxConfD(), subVhostConf(primary, "instance", "*")))
	for _, m := range matches {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(m), primary+".instance-"), ".conf")
		if !slices.Contains(declared, name) {
			stale = append(stale, name)
		}
	}
	return missing, stale
}

func confExists(name string) bool {
	_, err := os.Stat(filepath.Join(config.NginxConfD(), name))
	return err == nil
}

// writeWorktreeInstanceVhosts serves a worktree of an app with instances as the
// app is served: its own domain serves the worktree as the main checkout, rendered,
// and each instance answers with the worktree's label in front, <label>.<instance domain>.
func writeWorktreeInstanceVhosts(tmpl *template.Template, data VhostData, rendered []byte, parent config.Site, insts []config.Instance) error {
	domain := data.Domain
	if err := checkVhostPrimary(domain); err != nil {
		return err
	}
	removeSubVhostsOf(domain, "instance")
	for _, inst := range insts {
		inst = parent.WorktreeInstance(inst, data.LerdBranch)
		host := inst.PrimaryDomain()
		if hostServedBySite(host) {
			continue
		}
		vh := data
		vh.Domain, vh.ServerNames, vh.LerdInstance = host, host+" *."+host, inst.Name
		vh.PageInjectConf = pageInjectConf(parent.Name, data.LerdBranch, inst.Name)
		conf, err := renderVhost(tmpl, vh)
		if err != nil {
			return err
		}
		if err := writeSiteConf(subVhostConf(domain, "instance", inst.Name), conf); err != nil {
			return err
		}
	}
	return writeConfD(domain, rendered)
}

// pausedWorktreeInstanceHosts drops the vhosts of the instances a worktree on
// domain serves and names their hosts, for its paused page to answer on.
func pausedWorktreeInstanceHosts(domain, parentDomain string) []string {
	removeInstanceVhosts(domain)
	parent, err := config.FindSiteByDomain(parentDomain)
	if err != nil {
		return nil
	}
	branch := strings.TrimSuffix(domain, "."+parentDomain)
	wts, _ := gitpkg.DetectWorktrees(parent.Path, parentDomain)
	for _, wt := range wts {
		if wt.Domain == domain {
			branch = wt.Branch
		}
	}
	var names []string
	for _, inst := range servedInstances(*parent) {
		host := inst.WorktreeDomain(branch)
		if !hostServedBySite(host) {
			names = append(names, host, "*."+host)
		}
	}
	return names
}

// checkVhostPrimary refuses a domain that could name a path outside conf.d, as
// applog.ResolveLogFilePath refuses a log name, and every instance file needs it.
func checkVhostPrimary(primary string) error {
	if primary == "" || strings.ContainsAny(primary, "/\\") || strings.Contains(primary, "..") {
		return fmt.Errorf("domain %q cannot name a file", primary)
	}
	return nil
}

package stats

import "strings"

// WithoutSites hides resource rows belonging to private sites while streaming.
// Rows without a site fall back to name matching, so a failed lookup hides too
// much rather than showing a private site.
func WithoutSites(snap Snapshot, sites map[string]bool) Snapshot {
	if len(sites) == 0 {
		return snap
	}
	kept := make([]ContainerStat, 0, len(snap.Containers))
	for _, c := range snap.Containers {
		if !sites[c.Site] && (c.Site != "" || !belongsToSite(c.Name, sites)) {
			kept = append(kept, c)
		}
	}
	snap.Containers = kept
	return snap
}

func belongsToSite(name string, sites map[string]bool) bool {
	for site := range sites {
		if strings.HasSuffix(name, "-"+site) || strings.Contains(name, "-"+site+"-") {
			return true
		}
	}
	return false
}

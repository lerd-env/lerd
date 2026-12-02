package plugins

import (
	"cmp"
	"slices"
)

// SuggestFor names what a site has for a plugin to be suggested on it. Values
// are matched by plain name, so the registry can add one with no lerd release.
type SuggestFor struct {
	Frameworks []string `json:"frameworks,omitempty"`
	Services   []string `json:"services,omitempty"`
	Packages   []string `json:"packages,omitempty"`
	// Site names facts about the site itself: "database" or "worktrees".
	Site []string `json:"site,omitempty"`
}

// SiteFacts is what one site offers the matcher.
type SiteFacts struct {
	Framework string
	// Services holds each service's name and its family, so "postgres-18"
	// matches a plugin that names "postgres".
	Services   []string
	Database   bool
	Worktrees  bool
	HasPackage func(name string) bool
}

// Suggested returns the listings suggested for a site, best match first.
func Suggested(catalog []Listing, site SiteFacts) []Listing {
	type hit struct {
		l     Listing
		score int
	}
	var hits []hit
	for _, l := range catalog {
		if s := matchScore(l.SuggestFor, site); s > 0 {
			hits = append(hits, hit{l, s})
		}
	}
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(b.score-a.score, b.l.Stars-a.l.Stars, cmp.Compare(a.l.Name, b.l.Name))
	})
	out := make([]Listing, len(hits))
	for i, h := range hits {
		out[i] = h.l
	}
	return out
}

// matchScore is 0 for no match. A package the project requires is the most
// specific reason to suggest a plugin, so it outranks the broader matches.
func matchScore(s *SuggestFor, site SiteFacts) int {
	if s == nil {
		return 0
	}
	if site.HasPackage != nil && slices.ContainsFunc(s.Packages, site.HasPackage) {
		return 2
	}
	if site.Framework != "" && slices.Contains(s.Frameworks, site.Framework) {
		return 1
	}
	if slices.ContainsFunc(s.Services, func(name string) bool { return slices.Contains(site.Services, name) }) {
		return 1
	}
	// A fact this lerd does not know matches nothing rather than everything.
	if slices.ContainsFunc(s.Site, func(fact string) bool {
		return (fact == "database" && site.Database) || (fact == "worktrees" && site.Worktrees)
	}) {
		return 1
	}
	return 0
}

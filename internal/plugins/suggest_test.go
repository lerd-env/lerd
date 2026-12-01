package plugins

import (
	"slices"
	"testing"
)

func listing(name string, s *SuggestFor) Listing {
	return Listing{Name: name, SuggestFor: s}
}

func TestSuggested_matchesFrameworkServicePackageAndSiteFacts(t *testing.T) {
	catalog := []Listing{
		listing("rust", &SuggestFor{Frameworks: []string{"axum", "laravel-rust"}}),
		listing("db-browser", &SuggestFor{Services: []string{"postgres"}, Site: []string{"database"}}),
		listing("sail", &SuggestFor{Packages: []string{"laravel/sail"}}),
		listing("cleanup", &SuggestFor{Site: []string{"worktrees"}}),
		listing("generic", nil),
	}
	site := SiteFacts{
		Framework:  "laravel-rust",
		Services:   []string{"postgres"},
		Database:   true,
		HasPackage: func(string) bool { return false },
	}
	got := Suggested(catalog, site)
	want := []string{"db-browser", "rust"}
	if !slices.Equal(names(got), want) {
		t.Fatalf("got %v, want %v", names(got), want)
	}
}

func TestSuggested_packageMatchRanksFirst(t *testing.T) {
	catalog := []Listing{
		{Name: "inspect", Stars: 50, SuggestFor: &SuggestFor{Frameworks: []string{"laravel"}}},
		{Name: "sail", Stars: 1, SuggestFor: &SuggestFor{Packages: []string{"laravel/sail"}}},
	}
	site := SiteFacts{Framework: "laravel", HasPackage: func(p string) bool { return p == "laravel/sail" }}
	if got := names(Suggested(catalog, site)); !slices.Equal(got, []string{"sail", "inspect"}) {
		t.Fatalf("got %v", got)
	}
}

func TestSuggested_ignoresUnknownSiteFactsAndEmptySite(t *testing.T) {
	catalog := []Listing{listing("future", &SuggestFor{Site: []string{"some-later-fact"}})}
	if got := Suggested(catalog, SiteFacts{Database: true, Worktrees: true}); len(got) != 0 {
		t.Fatalf("an unknown site fact must match nothing, got %v", names(got))
	}
	if got := Suggested(nil, SiteFacts{}); len(got) != 0 {
		t.Fatalf("empty catalog: got %v", names(got))
	}
}

func names(ls []Listing) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.Name
	}
	return out
}

package tui

import (
	"slices"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dns"
	phpPkg "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/siteinfo"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
	"github.com/geodro/lerd/internal/webserver"
)

// Snapshot is the full view-model the TUI renders from. Produced by
// loadSnapshot from the same sources lerd-ui uses, so every pane reflects the
// same point-in-time state.
type Snapshot struct {
	Sites    []siteinfo.EnrichedSite
	Services []ServiceRow
	Status   StatusRow
	// Workspaces group sites for display only, in the order the user's config
	// lists them. The TUI shows them and never edits them.
	Workspaces []config.Workspace
	// Private names the sites streaming mode hides whenever it is on, so the
	// activity diff can tell one leaving or returning from an unlink or a link.
	Private map[string]bool
	// Pinned names the sites excluded from idle-suspend.
	Pinned map[string]bool
	// IdleSuspend and IdleServices say whether sites and services can sleep,
	// which is the only time a pin is worth showing.
	IdleSuspend, IdleServices bool
	// HorizonReload names the sites whose horizon restarts on code changes.
	HorizonReload map[string]bool
}

// ServiceRow is a flat row for the services pane. Sourced from podman unit
// status and service config so the TUI doesn't need to reach into ui/server.go.
// For site-owned workers (queue, schedule, horizon, reverb, custom framework
// workers) WorkerSite / WorkerKind are set so actions can run the right
// per-site command instead of `lerd service start/stop` which would fail.
type ServiceRow struct {
	Name    string
	Version string
	State   ServiceState
	Custom  bool
	// HandDefined marks a custom service the user wrote rather than one
	// installed from a preset, such as a non-default version.
	HandDefined bool
	Pinned      bool
	// KeptAwakeBy names the pinned sites keeping the service from sleeping.
	KeptAwakeBy []string
	SiteCount   int
	Dashboard   string
	DependsOn   []string

	WorkerSite string
	WorkerKind string
	WorkerPath string
	// WorkerInstance names the instance whose copy of the worker the row is.
	WorkerInstance string
}

// ServiceState is a tri-state the TUI uses to pick a glyph and colour.
type ServiceState int

const (
	stateStopped ServiceState = iota
	stateRunning
	statePaused
	stateSuspended
)

// StatusRow drives the top header bar.
type StatusRow struct {
	DNSOk          bool
	DNSDegraded    bool
	DNSDisabled    bool
	TLD            string
	NginxRunning   bool
	WatcherRunning bool
	PHPRunning     []string
	Version        string
	Autostart      bool
	LANExposed     bool
}

// KeptAwakeBy names the pinned sites keeping a service awake. The CLI wires in
// the idle engine's walk, which this package cannot import without a cycle.
var KeptAwakeBy = func(string) []string { return nil }

// dropHiddenKeptAwake keeps the sites streaming mode hides out of the names a
// service view prints, as their own rows are kept out of the sidebar.
func dropHiddenKeptAwake(rows []ServiceRow, hidden map[string]bool) {
	for i := range rows {
		rows[i].KeptAwakeBy = slices.DeleteFunc(rows[i].KeptAwakeBy, func(n string) bool { return hidden[n] })
	}
}

// loadSnapshot collects everything the TUI needs in one shot. Called on every
// refresh tick and on every eventbus publish.
func loadSnapshot() Snapshot {
	snap := Snapshot{}

	cfg, _ := config.LoadGlobal()
	if cfg != nil {
		snap.IdleSuspend = cfg.IdleSuspend.Enabled
		snap.IdleServices = cfg.IdleSuspend.Enabled && cfg.IdleSuspend.Services
	}
	hidden := map[string]bool{}
	if reg, err := config.LoadSites(); err == nil {
		hidden = cfg.StreamingHidden(reg)
		snap.Private = cfg.PrivateSites(reg)
		snap.Pinned = map[string]bool{}
		for _, s := range reg.Sites {
			if s.Pinned {
				snap.Pinned[s.Name] = true
			}
		}
	}

	enriched, err := siteinfo.LoadAll(siteinfo.EnrichUI)
	if err == nil {
		_ = siteinfo.PersistVersionChanges(enriched)
		sort.Slice(enriched, func(i, j int) bool { return enriched[i].Name < enriched[j].Name })
		for _, e := range enriched {
			if hidden[e.Name] {
				continue
			}
			snap.Sites = append(snap.Sites, e)
			if e.HasHorizon && config.ProjectReloadsWorker(e.Path, "horizon") {
				if snap.HorizonReload == nil {
					snap.HorizonReload = map[string]bool{}
				}
				snap.HorizonReload[e.Name] = true
			}
		}
	}

	workspaces, _ := config.ListWorkspaces()
	for _, w := range workspaces {
		if cfg.Streaming() && w.Private {
			continue
		}
		snap.Workspaces = append(snap.Workspaces, w)
	}

	snap.Services = loadServices()
	dropHiddenKeptAwake(snap.Services, hidden)
	// Workers live on sites but belong in the services pane too — same
	// operational surface lerd-ui surfaces as "active" rows for queue,
	// schedule, etc. Append them after the shared services so the user
	// sees the full running-units picture in one list.
	snap.Services = append(snap.Services, workerRows(snap.Sites)...)
	snap.Status = loadStatus()
	return snap
}

// workerRows synthesises one ServiceRow per active / defined worker across
// every enriched site. Naming matches the web UI (`queue-<site>`, etc.) so
// users moving between surfaces see familiar identifiers.
func workerRows(sites []siteinfo.EnrichedSite) []ServiceRow {
	var out []ServiceRow
	add := func(site siteinfo.EnrichedSite, kind, instance string, running, failing bool) {
		if instance == "" && site.RunsPerInstance(kind) {
			return
		}
		state := stateStopped
		switch {
		case failing:
			state = stateStopped
		case running:
			state = stateRunning
		case workerSuspended(&site, kind):
			// A worker the idle engine put to sleep is intentionally down and
			// wakes on the next request, so it must not read as a plain stop.
			state = stateSuspended
		}
		name := kind + "-" + site.Name
		if instance != "" {
			name += "-" + instance
		}
		out = append(out, ServiceRow{
			Name:           name,
			State:          state,
			WorkerSite:     site.Name,
			WorkerKind:     kind,
			WorkerPath:     site.Path,
			WorkerInstance: instance,
			SiteCount:      1,
		})
	}
	for _, s := range sites {
		if s.HasQueueWorker {
			add(s, "queue", "", s.QueueRunning, s.QueueFailing)
		}
		if s.HasScheduleWorker {
			add(s, "schedule", "", s.ScheduleRunning, s.ScheduleFailing)
		}
		if s.HasHorizon {
			add(s, "horizon", "", s.HorizonRunning, s.HorizonFailing)
		}
		if s.HasReverb {
			add(s, "reverb", "", s.ReverbRunning, s.ReverbFailing)
		}
		for _, fw := range s.FrameworkWorkers {
			switch fw.Name {
			case "queue", "schedule", "horizon", "reverb":
				continue
			}
			add(s, fw.Name, "", fw.Running, fw.Failing)
		}
		for _, inst := range s.Instances {
			for _, w := range inst.Workers {
				add(s, w.Name, inst.Name, w.Running, w.Failing)
			}
		}
	}
	return out
}

func loadServices() []ServiceRow {
	rows := make([]ServiceRow, 0, 16)
	for _, name := range siteinfo.KnownServices() {
		rows = append(rows, buildServiceRow(name, false))
	}
	customs, _ := config.ListCustomServices()
	for _, svc := range customs {
		r := buildServiceRow(svc.Name, true)
		r.HandDefined = handDefined(*svc)
		r.DependsOn = svc.DependsOn
		r.Dashboard = svc.Dashboard
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}

// handDefined reads the saved origin, since a hand-written service may share a
// preset's name.
func handDefined(svc config.CustomService) bool {
	return svc.Preset == ""
}

func buildServiceRow(name string, custom bool) ServiceRow {
	unit := "lerd-" + name
	status, _ := podman.UnitStatus(unit)
	state := stateStopped
	switch status {
	case "active", "activating":
		state = stateRunning
	}
	if config.ServiceIsPaused(name) {
		state = statePaused
	} else if state == stateStopped && config.ServiceIsIdleSuspended(name) {
		state = stateSuspended
	}
	version := podman.ServiceVersionLabel(podman.InstalledImage(unit))
	if custom && version == "" {
		if svc, err := config.LoadCustomService(name); err == nil {
			version = podman.ServiceVersionLabel(svc.Image)
			if svc.External != nil {
				version = svc.External.VersionLabel()
				if serviceops.ExternalDBReachable(*svc.External) {
					state = stateRunning
				}
			}
		}
	}
	return ServiceRow{
		Name:        name,
		Version:     version,
		State:       state,
		Custom:      custom,
		Pinned:      config.ServiceIsPinned(name),
		KeptAwakeBy: KeptAwakeBy(name),
		SiteCount:   config.CountSitesUsingService(name),
		// Default presets (mailpit, …) carry a dashboard URL too; custom
		// services have theirs set by the caller. Populating it here lets the
		// detail pane offer "open dashboard" for built-ins, not just customs.
		Dashboard: config.DefaultPresetDashboard(name),
	}
}

func loadStatus() StatusRow {
	cfg, _ := config.LoadGlobal()
	tld := "test"
	dnsDisabled := false
	if cfg != nil {
		tld = cfg.DNS.TLD
		dnsDisabled = !cfg.DNS.Enabled
	}
	dnsStatus := dns.CheckStatus(tld)
	row := StatusRow{
		TLD:          tld,
		DNSOk:        dnsStatus == dns.StatusOK,
		DNSDegraded:  dnsStatus == dns.StatusDegraded,
		DNSDisabled:  dnsDisabled,
		NginxRunning: webserver.Up(),
		Autostart:    lerdSystemd.IsAutostartEnabled(),
		LANExposed:   cfg != nil && cfg.LAN.Exposed,
	}

	if versions, err := phpPkg.ListInstalled(); err == nil {
		for _, v := range versions {
			short := strings.ReplaceAll(v, ".", "")
			if podman.Cache.Running("lerd-php" + short + "-fpm") {
				row.PHPRunning = append(row.PHPRunning, v)
			}
		}
	}

	st, _ := podman.UnitStatus("lerd-watcher")
	row.WatcherRunning = st == "active" || st == "activating"

	return row
}

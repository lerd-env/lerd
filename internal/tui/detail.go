package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/siteinfo"
)

// workerVisual is the single source for how a worker's live state renders: its
// style, dot glyph, and one-word label, applying the one precedence used
// everywhere — failing > unreachable > running > suspended > stopped. The five render sites
// (site rows, detail rows, worktree rows) all route through this so the
// orderings and colours can't drift apart. stoppedStyle and dimStyle share a
// colour, so the stopped word looks identical to the old dimStyle rendering.
func workerVisual(failing, unreachable, running, suspended bool) (style lipgloss.Style, glyph, word string) {
	switch {
	case failing:
		return failingStyle, glyphFailing, "failing"
	case unreachable:
		return unreachableStyle, glyphUnreachable, "unreachable"
	case running:
		return runningStyle, glyphRunning, "running"
	case suspended:
		return suspendedStyle, glyphSuspended, "suspended"
	default:
		return stoppedStyle, glyphStopped, "stopped"
	}
}

// detailRow is one line in the detail overlay that reacts to input.
// Informational rows use kindInfo and are skipped by cursor navigation.
type detailRow struct {
	kind detailKind
	// Worker kind: logical name used for `lerd queue/schedule/worker start`.
	workerName string
	// Domain kind: the full domain (including the TLD) this row represents.
	domain string
	// Worktree-scoped rows: branch is the sanitized branch name and path is
	// the worktree checkout path; actions cd into path so cwd-keyed CLI
	// helpers (workerNames, FindParentSiteForWorktree) target the right unit.
	branch     string
	branchPath string
}

type detailKind int

const (
	kindInfo detailKind = iota
	kindWorker
	kindHTTPS
	kindLANShare
	kindPHP
	kindNode
	kindDomain
	kindDomainAdd
	kindWorktreeHeader
	kindWorktreeWorker
	kindWorktreeDB
	kindWorktreeLAN
	kindWorktreePHP
	kindWorktreeNode
	kindSnapshotKeep
	kindAutoSnapshot
	kindPin
	kindRuntime
	kindHorizonReload
	kindStripe
)

// detailRows returns the rows the detail view draws, in the order the Overview
// renders them: Domains, Toggles, Workers, then the worktrees. Cursor movement
// walks this slice, so the order has to match the layout or `down` teleports the
// cursor to a block somewhere else on screen. Built on each render so worker
// lists stay in sync with live state.
func detailRows(s *siteinfo.EnrichedSite) []detailRow {
	var rows []detailRow
	rows = append(rows, detailRow{kind: kindInfo}) // header placeholder drawn separately
	for _, d := range s.Domains {
		rows = append(rows, detailRow{kind: kindDomain, domain: d})
	}
	rows = append(rows, detailRow{kind: kindDomainAdd})
	if s.ContainerPort == 0 && s.PHPVersion != "" {
		rows = append(rows, detailRow{kind: kindPHP})
	}
	if s.NodeVersion != "" {
		rows = append(rows, detailRow{kind: kindNode})
	}
	if cfg, _ := config.LoadGlobal(); cfg == nil || cfg.DNS.Enabled {
		rows = append(rows, detailRow{kind: kindHTTPS})
	}
	rows = append(rows, detailRow{kind: kindLANShare})
	rows = append(rows, detailRow{kind: kindAutoSnapshot})
	rows = append(rows, detailRow{kind: kindPin})
	if s.ContainerPort == 0 && s.PHPVersion != "" {
		rows = append(rows, detailRow{kind: kindRuntime})
	}
	if s.HasHorizon {
		rows = append(rows, detailRow{kind: kindHorizonReload})
	}
	if s.StripeSecretSet {
		rows = append(rows, detailRow{kind: kindStripe})
	}
	if s.HasQueueWorker {
		rows = append(rows, detailRow{kind: kindWorker, workerName: "queue"})
	}
	if s.HasScheduleWorker {
		rows = append(rows, detailRow{kind: kindWorker, workerName: "schedule"})
	}
	if s.HasHorizon {
		rows = append(rows, detailRow{kind: kindWorker, workerName: "horizon"})
	}
	if s.HasReverb {
		rows = append(rows, detailRow{kind: kindWorker, workerName: "reverb"})
	}
	for _, fw := range s.FrameworkWorkers {
		switch fw.Name {
		case "queue", "schedule", "horizon", "reverb":
			continue
		}
		rows = append(rows, detailRow{kind: kindWorker, workerName: fw.Name})
	}
	dbCapable := siteHasManagedDB(s)
	for _, wt := range s.Worktrees {
		rows = append(rows, detailRow{kind: kindWorktreeHeader, branch: wt.Branch, branchPath: wt.Path})
		for _, fw := range wt.FrameworkWorkers {
			rows = append(rows, detailRow{
				kind: kindWorktreeWorker, workerName: fw.Name,
				branch: wt.Branch, branchPath: wt.Path,
			})
		}
		if dbCapable {
			rows = append(rows, detailRow{kind: kindWorktreeDB, branch: wt.Branch, branchPath: wt.Path})
		}
		rows = append(rows, detailRow{kind: kindWorktreeLAN, branch: wt.Branch, branchPath: wt.Path})
		if s.ContainerPort == 0 && wt.PHPVersion != "" {
			rows = append(rows, detailRow{kind: kindWorktreePHP, branch: wt.Branch, branchPath: wt.Path})
		}
		if wt.NodeVersion != "" {
			rows = append(rows, detailRow{kind: kindWorktreeNode, branch: wt.Branch, branchPath: wt.Path})
		}
	}
	return rows
}

// siteHasManagedDB reports whether the site uses a lerd-managed database
// service that supports per-worktree isolation. Mirrors the gate the
// dashboard uses to render the Isolated DB toggle.
func siteHasManagedDB(s *siteinfo.EnrichedSite) bool {
	if s.ExternalDB != "" {
		return true
	}
	for _, svc := range s.Services {
		switch svc {
		case "mysql", "mariadb", "postgres":
			return true
		}
	}
	return false
}

// findWorktree returns the WorktreeInfo for the given branch, or nil when
// the branch has no live worktree on disk.
func findWorktree(s *siteinfo.EnrichedSite, branch string) *siteinfo.WorktreeInfo {
	for i := range s.Worktrees {
		if s.Worktrees[i].Branch == branch {
			return &s.Worktrees[i]
		}
	}
	return nil
}

// navigableRows filters out info rows so cursor moves skip them.
func navigableRows(rows []detailRow) []int {
	var idx []int
	for i, r := range rows {
		// The worktree header is a caption, not a control: it has no toggle and
		// renders no cursor, so leaving it navigable made the cursor vanish for a
		// keypress as it passed through.
		if r.kind == kindInfo || r.kind == kindWorktreeHeader {
			continue
		}
		idx = append(idx, i)
	}
	return idx
}

func (m *Model) detailToggleSelected(s *siteinfo.EnrichedSite, rows []detailRow, nav []int) tea.Cmd {
	if s == nil || len(nav) == 0 {
		return nil
	}
	if m.detailCursor >= len(nav) {
		m.detailCursor = len(nav) - 1
	}
	row := rows[nav[m.detailCursor]]
	switch row.kind {
	case kindWorker:
		return m.toggleWorker(s, row.workerName)
	case kindHTTPS:
		if s.Secured {
			m.setStatus("disabling HTTPS for "+s.Name+"…", 5*time.Second)
			return runLerd(s.Path, "unsecure", s.Name)
		}
		m.setStatus("enabling HTTPS for "+s.Name+"…", 5*time.Second)
		return runLerd(s.Path, "secure", s.Name)
	case kindLANShare:
		return m.toggleLAN(s, nil, s.Path, s.Name)
	case kindAutoSnapshot:
		mode, label := nextAutoSnapshotMode(s.AutoSnapshot)
		m.setStatus("automatic snapshots for "+s.Name+": "+label+"…", 5*time.Second)
		return runLerd(s.Path, "db:snapshot:auto", "site", s.Name, mode)
	case kindPin:
		if m.snap.Pinned[s.Name] {
			m.setStatus("letting "+s.Name+" idle again…", 5*time.Second)
			return tea.Sequence(runLerd("", "idle", "unpin", s.Name), loadCmd())
		}
		m.setStatus("keeping "+s.Name+" awake…", 5*time.Second)
		return tea.Sequence(runLerd("", "idle", "pin", s.Name), loadCmd())
	case kindRuntime:
		// Switching restarts the site's workers, so it runs as its own action
		// the user asked for, never as a side effect of anything else.
		if s.Runtime == "frankenphp" {
			m.setStatus("switching "+s.Name+" to php-fpm…", 30*time.Second)
			return tea.Sequence(runLerd(s.Path, "runtime", "fpm"), loadCmd())
		}
		m.setStatus("switching "+s.Name+" to frankenphp…", 30*time.Second)
		return tea.Sequence(runLerd(s.Path, "runtime", "frankenphp"), loadCmd())
	case kindHorizonReload:
		state := "on"
		if m.snap.HorizonReload[s.Name] {
			state = "off"
		}
		m.setStatus("turning reload horizon on code change "+state+" for "+s.Name+"…", 10*time.Second)
		return tea.Sequence(runLerd(s.Path, "horizon:reload", state), loadCmd())
	case kindStripe:
		if s.StripeRunning {
			m.setStatus("stopping the stripe listener for "+s.Name+"…", 10*time.Second)
			return tea.Sequence(runLerd(s.Path, "stripe:listen", "stop"), loadCmd())
		}
		m.setStatus("starting the stripe listener for "+s.Name+"…", 10*time.Second)
		return tea.Sequence(runLerd(s.Path, "stripe:listen"), loadCmd())
	case kindPHP:
		m.openPHPPicker(s)
		return nil
	case kindNode:
		m.openNodePicker(s)
		return nil
	case kindDomain:
		// Selecting a domain does nothing on its own; removal is `x`.
		return nil
	case kindDomainAdd:
		m.openDomainInput()
		return nil
	case kindWorktreeWorker:
		return m.toggleWorktreeWorker(s, row)
	case kindWorktreeDB:
		return m.toggleWorktreeDB(s, row)
	case kindWorktreeLAN:
		return m.toggleWorktreeLAN(s, row)
	case kindWorktreePHP:
		m.openWorktreePHPPicker(s, row)
		return nil
	case kindWorktreeNode:
		m.openWorktreeNodePicker(s, row)
		return nil
	}
	return nil
}

func (m *Model) toggleWorktreeLAN(s *siteinfo.EnrichedSite, row detailRow) tea.Cmd {
	wt := findWorktree(s, row.branch)
	if wt == nil {
		return nil
	}
	return m.toggleLAN(s, wt, row.branchPath, row.branch)
}

// toggleLAN shares or stops sharing the checkout at dir, as the picked instance.
func (m *Model) toggleLAN(s *siteinfo.EnrichedSite, wt *siteinfo.WorktreeInfo, dir, name string) tea.Cmd {
	inst := m.siteInstance(s)
	if inst != nil {
		name += " (" + inst.Name + ")"
	}
	verb := "starting"
	if lanPort(s, wt, inst) > 0 {
		verb = "stopping"
	}
	m.setStatus(verb+" LAN share for "+name+"…", 5*time.Second)
	return runLerd(dir, lanToggleArgs(s, wt, inst)...)
}

// lanPort is the port the checkout is shared on, as inst when one is picked,
// since an instance is shared apart from the main; 0 when it is not shared.
func lanPort(s *siteinfo.EnrichedSite, wt *siteinfo.WorktreeInfo, inst *siteinfo.InstanceInfo) int {
	branch, port := "", s.LANPort
	if wt != nil {
		branch, port = wt.Branch, wt.LANPort
	}
	if inst != nil {
		return s.InstanceLANPorts[config.CheckoutKey(branch, inst.Name)]
	}
	return port
}

func lanToggleArgs(s *siteinfo.EnrichedSite, wt *siteinfo.WorktreeInfo, inst *siteinfo.InstanceInfo) []string {
	args := []string{"lan", "share"}
	if lanPort(s, wt, inst) > 0 {
		args[1] = "unshare"
	}
	if inst != nil {
		args = append(args, "-i", inst.Name)
	}
	return args
}

func (m *Model) toggleWorktreeWorker(s *siteinfo.EnrichedSite, row detailRow) tea.Cmd {
	wt := findWorktree(s, row.branch)
	if wt == nil {
		return nil
	}
	running := worktreeWorkerRunning(wt, row.workerName)
	inst := m.siteInstance(s)
	_, own := checkoutWorker(s, wt, inst, row.workerName)
	if own != nil {
		running = own.Running
	}
	verb := "start"
	if running {
		verb = "stop"
	}
	if own != nil {
		// The picked instance's worktree copy, as lerd worker -i in the worktree runs it.
		m.setStatus(verb+"ing "+row.workerName+" on "+row.branch+" ("+inst.Name+")…", 5*time.Second)
		return runLerd(row.branchPath, "worker", verb, row.workerName, "-i", inst.Name)
	}
	if inst == nil && len(wt.InstanceWorkers) > 0 {
		// The worktree's own unit alone, beside its instances' copies.
		m.setStatus(verb+"ing "+row.workerName+" on "+row.branch+" (main)…", 5*time.Second)
		return runLerd(row.branchPath, "worker", verb, row.workerName, "--main")
	}
	m.setStatus(verb+"ing "+row.workerName+" on "+row.branch+"…", 5*time.Second)
	return runLerd(row.branchPath, "worker", verb, row.workerName)
}

func (m *Model) toggleWorktreeDB(s *siteinfo.EnrichedSite, row detailRow) tea.Cmd {
	wt := findWorktree(s, row.branch)
	if wt == nil {
		return nil
	}
	if wt.DBIsolated {
		m.setStatus("sharing parent DB on "+row.branch+"…", 5*time.Second)
		return runLerd(row.branchPath, "db:share")
	}
	m.setStatus("isolating DB on "+row.branch+"…", 5*time.Second)
	return runLerd(row.branchPath, "db:isolate")
}

func worktreeWorkerRunning(wt *siteinfo.WorktreeInfo, name string) bool {
	if wt == nil {
		return false
	}
	for _, fw := range wt.FrameworkWorkers {
		if fw.Name == name {
			return fw.Running
		}
	}
	return false
}

func worktreeWorkerFailing(wt *siteinfo.WorktreeInfo, name string) bool {
	if wt == nil {
		return false
	}
	for _, fw := range wt.FrameworkWorkers {
		if fw.Name == name {
			return fw.Failing
		}
	}
	return false
}

func worktreeWorkerUnreachable(wt *siteinfo.WorktreeInfo, name string) bool {
	if wt == nil {
		return false
	}
	for _, fw := range wt.FrameworkWorkers {
		if fw.Name == name {
			return fw.Unreachable
		}
	}
	return false
}

func worktreeWorkerSuspended(wt *siteinfo.WorktreeInfo, name string) bool {
	if wt == nil {
		return false
	}
	return slices.Contains(wt.IdleSuspended, name)
}

func worktreeWorkerLabel(wt *siteinfo.WorktreeInfo, name string) string {
	if wt == nil {
		return name
	}
	for _, fw := range wt.FrameworkWorkers {
		if fw.Name == name && fw.Label != "" {
			return fw.Label
		}
	}
	return name
}

// removeFocusedDomain gates `lerd domain remove <name>` behind a confirm
// modal so a stray `x` keypress doesn't silently destroy a working alias.
// Returns handled=true once the prompt opens; the actual command fires
// later from handleConfirmKey when the user presses y.
func (m *Model) removeFocusedDomain() (handled bool, cmd tea.Cmd) {
	if m.activeTab != tabSites || m.focus != paneDetail || m.detailMode != detailSite {
		return false, nil
	}
	s := m.currentSite()
	if s == nil {
		return false, nil
	}
	rows := m.siteRows(s)
	nav := navigableRows(rows)
	if m.detailCursor >= len(nav) {
		return false, nil
	}
	row := rows[nav[m.detailCursor]]
	if row.kind != kindDomain {
		return false, nil
	}
	short := trimTLD(row.domain)
	sitePath := s.Path
	siteName := s.Name
	full := row.domain
	m.openConfirm(
		"Remove domain",
		"Remove "+full+" from "+siteName+"?\nThis unregisters the alias from nginx and lerd-dns immediately.",
		runLerd(sitePath, "domain", "remove", short),
	)
	return true, nil
}

// trimTLD strips the configured TLD suffix from a full domain so the short
// form is what `lerd domain add/remove` expects. Falls back to stripping
// the last dotted component if the config can't be read.
func trimTLD(full string) string {
	cfg, _ := config.LoadGlobal()
	if cfg != nil && cfg.DNS.TLD != "" {
		if trimmed := strings.TrimSuffix(full, "."+cfg.DNS.TLD); trimmed != full {
			return trimmed
		}
	}
	if i := strings.LastIndexByte(full, '.'); i >= 0 {
		return full[:i]
	}
	return full
}

// currentTLD returns the configured TLD, defaulting to "test" when global
// config can't be read. Centralised so the handful of call sites don't
// each have to inline the fallback.
func currentTLD() string {
	cfg, _ := config.LoadGlobal()
	if cfg != nil && cfg.DNS.TLD != "" {
		return cfg.DNS.TLD
	}
	return "test"
}

func (m *Model) toggleWorker(s *siteinfo.EnrichedSite, name string) tea.Cmd {
	inst := m.siteInstance(s)
	own := instanceWorker(inst, name)
	running := workerRunning(s, name)
	if own != nil {
		running = own.Running
	}
	verb := "start"
	if running {
		verb = "stop"
	}
	if own != nil {
		// The picked instance's copy, as lerd worker -i starts and stops it.
		m.setStatus(verb+"ing "+name+" worker for "+s.Name+" ("+inst.Name+")…", 5*time.Second)
		return runLerd(s.Path, "worker", verb, name, "-i", inst.Name)
	}
	if inst == nil && len(m.siteInstances(s)) > 0 && s.RunsPerInstance(name) {
		// The main's own unit alone, as lerd worker --main starts and stops it.
		m.setStatus(verb+"ing "+name+" worker for "+s.Name+" (main)…", 5*time.Second)
		return runLerd(s.Path, "worker", verb, name, "--main")
	}
	m.setStatus(verb+"ing "+name+" worker for "+s.Name+"…", 5*time.Second)
	switch name {
	case "queue":
		return runLerd(s.Path, "queue", verb)
	case "schedule":
		return runLerd(s.Path, "schedule", verb)
	case "horizon":
		return runLerd(s.Path, "horizon", verb)
	case "reverb":
		return runLerd(s.Path, "reverb", verb)
	default:
		return runLerd(s.Path, "worker", verb, name)
	}
}

func workerRunning(s *siteinfo.EnrichedSite, name string) bool {
	switch name {
	case "queue":
		return s.QueueRunning
	case "schedule":
		return s.ScheduleRunning
	case "horizon":
		return s.HorizonRunning
	case "reverb":
		return s.ReverbRunning
	}
	for _, fw := range s.FrameworkWorkers {
		if fw.Name == name {
			return fw.Running
		}
	}
	return false
}

func workerFailing(s *siteinfo.EnrichedSite, name string) bool {
	switch name {
	case "queue":
		return s.QueueFailing
	case "schedule":
		return s.ScheduleFailing
	case "horizon":
		return s.HorizonFailing
	case "reverb":
		return s.ReverbFailing
	}
	for _, fw := range s.FrameworkWorkers {
		if fw.Name == name {
			return fw.Failing
		}
	}
	return false
}

// workerUnreachable reports whether the worker's process is up but its server
// isn't accepting. Only health-probed framework workers (e.g. vite) can be
// unreachable; q/s/r/h have no health block.
func workerUnreachable(s *siteinfo.EnrichedSite, name string) bool {
	for _, fw := range s.FrameworkWorkers {
		if fw.Name == name {
			return fw.Unreachable
		}
	}
	return false
}

// workerSuspended reports whether the idle engine has gracefully stopped this
// worker. It covers both well-known and framework workers via the site's
// recorded suspend list, so a sleeping worker reads "suspended" instead of a
// misleading "stopped".
func workerSuspended(s *siteinfo.EnrichedSite, name string) bool {
	return slices.Contains(s.IdleSuspendedWorkers, name)
}

func workerLabel(s *siteinfo.EnrichedSite, name string) string {
	for _, fw := range s.FrameworkWorkers {
		if fw.Name == name && fw.Label != "" {
			return fw.Label
		}
	}
	return name
}

// renderDetailIn draws the detail content inside style, which is a bordered
// pane for services and databases and a bare frame inside the site view.
func (m *Model) renderDetailIn(style lipgloss.Style, w, h int, focused bool) string {
	innerW, innerH := innerSize(style, w, h)

	contentW := innerW - 2 // a gap and the scrollbar

	var content []string
	cursorLine := 0
	switch m.detailMode {
	case detailSettings:
		content = settingsContentLines(m, focused, contentW)
	case detailSystem:
		content, cursorLine = systemContentLinesWithCursor(m, focused, contentW)
	case detailDumps:
		content, cursorLine = debugContentLines(m, focused, contentW)
	default:
		// On the Services tab the detail pane always shows the selected
		// service, same surface area the web UI's ServiceDetail covers,
		// whether focus sits on the list or has moved onto the pane itself.
		// Site detail is only the right answer on the Sites tab.
		if m.activeTab == tabServices {
			content, cursorLine = serviceDetailContentLinesWithCursor(m, m.currentService(), contentW)
			break
		}
		// The Databases tab's detail pane always shows the selected database,
		// whether focus sits on the list or has moved onto the pane.
		if m.activeTab == tabDatabases {
			content = databaseDetailContentLines(m, contentW)
			cursorLine = -1
			break
		}
		site := m.currentSite()
		if site == nil {
			content = []string{
				padToWidth(sectionStyle.Render("Site detail"), contentW),
				padToWidth(dimStyle.Render("no site selected"), contentW),
			}
		} else {
			tab := m.siteTab
			switch tab {
			case tabSiteEnv:
				content = siteEnvContentLines(m, site, contentW)
				cursorLine = -1
			case tabSiteDebug:
				content = siteDebugContentLines(m, site, contentW)
				cursorLine = -1
			case tabSiteDoctor:
				content = siteDoctorContentLines(m, site, contentW)
				cursorLine = -1
			default:
				content, cursorLine = detailContentLines(m, site, focused, contentW)
			}
		}
	}

	cur := -1
	if focused && m.followCursor {
		cur = cursorLine
	}
	visible := viewport(content, cur, innerH, &m.detailScroll)
	bar := renderScrollbar(innerH, len(content), m.detailScroll, len(visible))

	lines := make([]string, 0, innerH)
	for i := 0; i < innerH; i++ {
		row := spaces(contentW)
		if i < len(visible) {
			row = visible[i]
		}
		lines = append(lines, padToWidth(row, contentW)+bar[i])
	}

	return style.Render(strings.Join(lines, "\n"))
}

// settingsContentLines builds the settings rows for the right-hand pane when
// detailMode == detailSettings. Mirrors the detail pane's look so S feels
// like a pane swap, not a modal.
func settingsContentLines(m *Model, focused bool, innerW int) []string {
	rows := m.settingsRows()
	out := make([]string, 0, len(rows)+4)
	add := func(s string) { out = append(out, padToWidth(clipLine(s, innerW), innerW)) }

	if len(rows) == 0 {
		add(dimStyle.Render("  no settings available"))
		return out
	}

	// Pad every label to the longest so the on/off column lines up.
	labelW := 0
	for _, row := range rows {
		labelW = max(labelW, len([]rune(row.label)))
	}
	for i, row := range rows {
		selected := focused && i == m.settingsRow
		add(renderDetailRow(selected, onOffGlyph(row.on), padRight(row.label, labelW+2), onOffText(row.on)))
	}
	return out
}

// detailContentLines renders the site Overview and returns the line index of the
// selected row (for viewport scrolling). The Overview is a grid: sections declare
// whether they want the whole pane or half of it, and half-width sections pair up
// so Domains sits beside Toggles and Services beside Workers. A narrow pane
// collapses every section to full width and the grid becomes a single column.
func detailContentLines(m *Model, site *siteinfo.EnrichedSite, focused bool, innerW int) ([]string, int) {
	rows := m.siteRows(site)
	nav := navigableRows(rows)
	navPos := func(i int) int {
		for pos, rowIdx := range nav {
			if rowIdx == i {
				return pos
			}
		}
		return -1
	}
	sel := func(i int) bool { return focused && navPos(i) == m.detailCursor }

	colW := overviewColWidth(innerW)
	scheme := "http"
	if site.Secured {
		scheme = "https"
	}

	// Identity and the tab strip live in the site view's fixed header. A
	// worktree tab shows only that worktree's controls and its traffic.
	var secs []ovSection
	if wt := m.siteWorktree(site); wt != nil {
		secs = append(secs, overviewWorktree(site, wt, m.siteInstance(site), rows, sel, innerW)...)
		secs = append(secs, overviewTiming(m, site, innerW)...)
		body, cursorLine := composeOverview(secs, innerW)
		return body, max(0, cursorLine)
	}
	secs = append(secs, overviewDomains(m, site, rows, sel, scheme, colW)...)
	secs = append(secs, overviewToggles(m, site, rows, sel, colW)...)
	secs = append(secs, overviewServices(m, site, colW)...)
	secs = append(secs, overviewWorkers(site, m.siteInstance(site), rows, sel, innerW)...)
	secs = append(secs, overviewSuggested(site, innerW)...)
	secs = append(secs, overviewTiming(m, site, innerW)...)

	body, cursorLine := composeOverview(secs, innerW)
	return body, max(0, cursorLine)
}

// siteGroupLine describes the site's place in a group, or "" when it isn't in one.
func siteGroupLine(m *Model, site *siteinfo.EnrichedSite) string {
	if site.Group == "" {
		return ""
	}
	if site.GroupSubdomain != "" {
		// Resolve the main from the registry rather than trimming the label off
		// this site's own domain, which breaks if the primary isn't literally
		// <label>.<main> (e.g. an alias was promoted to primary).
		mainDomain := ""
		for _, s := range m.snap.Sites {
			if s.Group == site.Group && s.GroupSubdomain == "" {
				mainDomain = s.PrimaryDomain()
				break
			}
		}
		if mainDomain == "" {
			mainDomain = strings.TrimPrefix(site.PrimaryDomain(), site.GroupSubdomain+".")
		}
		line := "group: secondary of " + mainDomain
		if site.GroupSharedDB {
			line += " · shared db"
		}
		return line + projectSuffix(site)
	}
	n := 0
	for _, s := range m.snap.Sites {
		if s.Group == site.Group && s.GroupSubdomain != "" {
			n++
		}
	}
	noun := "secondaries"
	if n == 1 {
		noun = "secondary"
	}
	return fmt.Sprintf("group: main · %d %s", n, noun) + projectSuffix(site)
}

// projectSuffix names the project whose root .lerd.yaml sets the site's group.
func projectSuffix(site *siteinfo.EnrichedSite) string {
	if site.Project == "" {
		return ""
	}
	return " · project " + site.Project
}

func overviewDomains(m *Model, site *siteinfo.EnrichedSite, rows []detailRow, sel func(int) bool, scheme string, w int) []ovSection {
	b := newOvBuilder(w)
	b.plain(sectionStyle.Render("Domains"))
	if len(site.Domains) == 0 {
		b.plain(dimStyle.Render("  (no domain)"))
	}
	for i, row := range rows {
		switch row.kind {
		case kindDomain:
			s := sel(i)
			label := config.SiteURL(row.domain, site.Secured)
			b.add(renderDetailRow(s, accentStyle.Render("⊙"), label, dimStyle.Render(domainRole(site, row.domain))), s)
		case kindDomainAdd:
			s := sel(i)
			prefix := "  "
			if s {
				prefix = " " + accentStyle.Render("▸")
			}
			if m.domainInputActive {
				label := "add domain: "
				if m.domainInputEditing != "" {
					label = "rename " + m.domainInputEditing + " → "
				}
				b.add(prefix+" "+accentStyle.Render("+")+" "+selectedStyle.Render(label)+m.domainInput+"▌", s)
			} else {
				b.add(prefix+" "+accentStyle.Render("+")+" "+dimStyle.Render("add domain (space or a)"), s)
			}
		}
	}
	b.plain("")
	return b.section(ovHalf)
}

func overviewToggles(m *Model, site *siteinfo.EnrichedSite, rows []detailRow, sel func(int) bool, w int) []ovSection {
	b := newOvBuilder(w)
	b.plain(sectionStyle.Render("Toggles"))
	for i, row := range rows {
		s := sel(i)
		switch row.kind {
		case kindPHP:
			b.add(renderDetailRow(s, accentStyle.Render("λ"), "PHP", dimStyle.Render(site.PHPVersion)), s)
		case kindNode:
			b.add(renderDetailRow(s, accentStyle.Render("⬢"), "Node", dimStyle.Render(site.NodeVersion)), s)
		case kindHTTPS:
			b.add(renderDetailRow(s, onOffGlyph(site.Secured), "HTTPS", onOffText(site.Secured)), s)
		case kindLANShare:
			port := lanPort(site, nil, m.siteInstance(site))
			b.add(renderDetailRow(s, onOffGlyph(port > 0), "LAN share", lanShareText(port)), s)
		case kindAutoSnapshot:
			covered := autoSnapshotCovered(site.AutoSnapshot)
			b.add(renderDetailRow(s, onOffGlyph(covered), "Auto snapshots", autoSnapshotModeText(site.AutoSnapshot)), s)
		case kindPin:
			pinned := m.snap.Pinned[site.Name]
			state := dimStyle.Render("idles when unused")
			if pinned {
				state = runningStyle.Render("always awake")
			}
			b.add(renderDetailRow(s, onOffGlyph(pinned), "Keep awake", state), s)
		case kindRuntime:
			rt := "php-fpm"
			if site.Runtime == "frankenphp" {
				rt = "frankenphp"
			}
			b.add(renderDetailRow(s, accentStyle.Render("⇄"), "Runtime", dimStyle.Render(rt)), s)
		case kindHorizonReload:
			on := m.snap.HorizonReload[site.Name]
			b.add(renderDetailRow(s, onOffGlyph(on), "Reload horizon", onOffText(on)), s)
		case kindStripe:
			b.add(renderDetailRow(s, onOffGlyph(site.StripeRunning), "Stripe listener", onOffText(site.StripeRunning)), s)
		}
	}
	b.plain("")
	return b.section(ovHalf)
}

// nextAutoSnapshotMode cycles a site through follow → always → never, which is
// what a single toggle key can offer for a tri-state.
func nextAutoSnapshotMode(mode string) (next, label string) {
	switch mode {
	case config.AutoSnapshotOn:
		return config.AutoSnapshotOff, "never"
	case config.AutoSnapshotOff:
		return "default", "following the global policy"
	}
	return config.AutoSnapshotOn, "always"
}

// autoSnapshotCovered reports whether the site is on the schedule right now,
// resolving its override against the global policy.
func autoSnapshotCovered(mode string) bool {
	cfg, _ := config.LoadGlobal()
	return cfg.AutoSnapshotModeCovers(mode)
}

func autoSnapshotModeText(mode string) string {
	switch mode {
	case config.AutoSnapshotOn:
		return dimStyle.Render("always")
	case config.AutoSnapshotOff:
		return dimStyle.Render("never")
	}
	return dimStyle.Render("follows policy")
}

func overviewServices(m *Model, site *siteinfo.EnrichedSite, w int) []ovSection {
	if len(site.Services) == 0 {
		return nil
	}
	b := newOvBuilder(w)
	b.plain(sectionStyle.Render("Services used"))
	states := m.serviceStatesByName()
	for _, svc := range site.Services {
		b.plain(renderSiteServiceRow(svc, states[svc]))
	}
	b.plain("")
	return b.section(ovHalf)
}

// overviewSuggested lists the services the site's packages ask for and it does
// not have yet. Read only: adding one rewrites .lerd.yaml and .env, so it stays
// in the CLI and the web UI.
func overviewSuggested(site *siteinfo.EnrichedSite, w int) []ovSection {
	if len(site.SuggestedServices) == 0 {
		return nil
	}
	b := newOvBuilder(w)
	b.plain(sectionStyle.Render("Suggested services"))
	for _, sug := range site.SuggestedServices {
		why := sug.Reason
		if sug.Package != "" {
			why = strings.TrimSpace(sug.Package + "  " + why)
		}
		b.plain("   " + accentStyle.Render("+") + " " + padRight(sug.Name, 18) + dimStyle.Render(why))
	}
	b.plain("")
	return b.section(ovFull)
}

// siteWorkerUnit is the systemd unit a site's worker runs as: the picked
// instance's copy when it runs the worker, else the site's own.
func siteWorkerUnit(site *siteinfo.EnrichedSite, worker string, inst *siteinfo.InstanceInfo) string {
	if instanceWorker(inst, worker) != nil {
		return config.InstanceWorkerUnit(worker, site.Name, inst.Name)
	}
	return config.WorkerUnit(worker, site.Name, "")
}

// worktreeWorkerUnit is the unit a worktree's worker runs as: the picked
// instance's worktree copy when it runs one, else the worktree's own.
func worktreeWorkerUnit(site *siteinfo.EnrichedSite, wt *siteinfo.WorktreeInfo, worker string, inst *siteinfo.InstanceInfo) string {
	if _, copy := checkoutWorker(site, wt, inst, worker); copy != nil {
		return config.WorktreeInstanceWorkerUnit(worker, site.Name, inst.Name, filepath.Base(wt.Path))
	}
	return config.WorkerUnit(worker, site.Name, config.WorktreeUnitSlug(filepath.Base(wt.Path)))
}

// instanceWorker is the instance's copy of the worker, nil when it runs none.
func instanceWorker(inst *siteinfo.InstanceInfo, worker string) *siteinfo.WorkerInfo {
	if inst == nil {
		return nil
	}
	return findWorker(inst.Workers, worker)
}

func findWorker(ws []siteinfo.WorkerInfo, name string) *siteinfo.WorkerInfo {
	if i := slices.IndexFunc(ws, func(w siteinfo.WorkerInfo) bool { return w.Name == name }); i >= 0 {
		return &ws[i]
	}
	return nil
}

// checkoutWorker is the picked instance's copy of a worker on the checkout the
// view shows, the site's or the worktree wt's. perInstance says the checkout
// runs the worker once per instance, so no copy means the instance runs none.
func checkoutWorker(site *siteinfo.EnrichedSite, wt *siteinfo.WorktreeInfo, inst *siteinfo.InstanceInfo, worker string) (perInstance bool, copy *siteinfo.WorkerInfo) {
	// The main, picked as no instance, runs the checkout's own unit of every worker.
	if inst == nil {
		return false, nil
	}
	if wt == nil {
		perInstance, copy = site.RunsPerInstance(worker), instanceWorker(inst, worker)
		return perInstance, copy
	}
	for _, ws := range wt.InstanceWorkers {
		perInstance = perInstance || findWorker(ws, worker) != nil
	}
	if inst != nil {
		copy = findWorker(wt.InstanceWorkers[inst.Name], worker)
	}
	return perInstance, copy
}

// workerShown reports whether the view lists a worker: every one on the main,
// and on a picked instance only its own copies, as the dashboard does.
func workerShown(site *siteinfo.EnrichedSite, wt *siteinfo.WorktreeInfo, inst *siteinfo.InstanceInfo, worker string) bool {
	_, copy := checkoutWorker(site, wt, inst, worker)
	return inst == nil || copy != nil
}

// copyVisual is how the picked instance's copy of a worker reads.
func copyVisual(w *siteinfo.WorkerInfo) (lipgloss.Style, string, string) {
	return workerVisual(w.Failing, w.Unreachable, w.Running, false)
}

// overviewWorkers lists the site's worker rows, each the picked instance's copy
// when that instance runs it.
func overviewWorkers(site *siteinfo.EnrichedSite, inst *siteinfo.InstanceInfo, rows []detailRow, sel func(int) bool, w int) []ovSection {
	b := newOvBuilder(w)
	for i, row := range rows {
		if row.kind != kindWorker {
			continue
		}
		if b.empty() {
			b.plain(sectionStyle.Render("Workers"))
		}
		s := sel(i)
		glyph, state := workerGlyphFor(site, row.workerName), workerStateText(site, row.workerName)
		if own := instanceWorker(inst, row.workerName); own != nil {
			st, g, word := copyVisual(own)
			glyph, state = st.Render(g), st.Render(word)
		}
		b.add(renderDetailRow(s, glyph, workerLabel(site, row.workerName),
			state+dimStyle.Render("  "+siteWorkerUnit(site, row.workerName, inst))), s)
	}
	if b.empty() {
		return nil
	}
	b.plain("")
	// Full width: each row names its unit, which a half column would cut short.
	return b.section(ovFull)
}

// overviewWorktree is the Overview of a worktree tab: its own workers,
// isolated database, LAN share, PHP and Node. The header already names it.
func overviewWorktree(site *siteinfo.EnrichedSite, wt *siteinfo.WorktreeInfo, inst *siteinfo.InstanceInfo, rows []detailRow, sel func(int) bool, w int) []ovSection {
	b := newOvBuilder(w)
	b.plain(sectionStyle.Render("Worktree"))
	for i, row := range rows {
		s := sel(i)
		switch row.kind {
		case kindWorktreeWorker:
			glyph, state := worktreeWorkerGlyph(wt, row.workerName), worktreeWorkerStateText(wt, row.workerName)
			if _, own := checkoutWorker(site, wt, inst, row.workerName); own != nil {
				st, g, word := copyVisual(own)
				glyph, state = st.Render(g), st.Render(word)
			}
			b.add(renderDetailRow(s, glyph, worktreeWorkerLabel(wt, row.workerName),
				state+dimStyle.Render("  "+worktreeWorkerUnit(site, wt, row.workerName, inst))), s)
		case kindWorktreeDB:
			b.add(renderDetailRow(s, onOffGlyph(wt.DBIsolated), "Isolated DB", worktreeDBStateText(*wt)), s)
		case kindWorktreeLAN:
			port := lanPort(site, wt, inst)
			b.add(renderDetailRow(s, onOffGlyph(port > 0), "LAN share", lanShareText(port)), s)
		case kindWorktreePHP:
			b.add(renderDetailRow(s, accentStyle.Render("λ"), "PHP", worktreeVersionText(wt.PHPVersion, wt.PHPVersionOverride)), s)
		case kindWorktreeNode:
			b.add(renderDetailRow(s, accentStyle.Render("⬢"), "Node", worktreeVersionText(wt.NodeVersion, wt.NodeVersionOverride)), s)
		}
	}
	if b.empty() {
		b.plain(dimStyle.Render("  this worktree has no controls of its own"))
	}
	b.plain("")
	return b.section(ovFull)
}

// overviewTiming wraps the request-timing panel as a full-width section. It's
// read-only, so it holds no cursor.
func overviewTiming(m *Model, site *siteinfo.EnrichedSite, innerW int) []ovSection {
	lines := timingSectionLines(m, site, innerW)
	if len(lines) == 0 {
		return nil
	}
	return []ovSection{{lines: lines, span: ovFull, cursor: -1}}
}

func renderDetailRow(selected bool, glyph, label, state string) string {
	prefix := "  "
	if selected {
		prefix = " " + accentStyle.Render("▸")
	}
	// Pad short labels to a minimum of 18 cells so state columns across
	// rows line up, but do NOT truncate long labels — long values like a
	// full https URL need the whole pane width. The outer clipLine call
	// handles final truncation at innerW, so overflow is bounded.
	padded := label
	if w := len([]rune(label)); w < 18 {
		padded = label + spaces(18-w)
	}
	if selected {
		padded = selectedStyle.Render(padded)
	}
	return fmt.Sprintf("%s %s %s %s", prefix, glyph, padded, state)
}

// serviceStatesByName maps service name → live state from the current
// snapshot. Used by the detail pane's "Services used" section so each
// service the site references shows its actual running/stopped/paused
// state instead of the raw name list.
func (m *Model) serviceStatesByName() map[string]ServiceState {
	out := make(map[string]ServiceState, len(m.snap.Services))
	for _, s := range m.snap.Services {
		out[s.Name] = s.State
	}
	return out
}

// renderSiteServiceRow draws one row in the detail pane's "Services used"
// section: glyph, service name, and live state text. Missing entries (a
// service referenced by the site but not present in the snapshot, e.g. a
// removed custom service) render as dim "not configured".
func renderSiteServiceRow(name string, state ServiceState) string {
	var glyph, text string
	switch state {
	case stateRunning:
		glyph = runningStyle.Render(glyphRunning)
		text = runningStyle.Render("running")
	case statePaused:
		glyph = pausedStyle.Render(glyphPaused)
		text = pausedStyle.Render("paused")
	default:
		glyph = stoppedStyle.Render(glyphStopped)
		text = dimStyle.Render("stopped")
	}
	padded := name
	if w := len([]rune(name)); w < 18 {
		padded = name + spaces(18-w)
	}
	return "  " + glyph + " " + padded + " " + text
}

// domainRole labels a domain's position in the list. Exactly one domain is
// the primary (the first in site.Domains); the others are aliases. The web
// UI renders the same distinction, so the TUI shouldn't invent new terms.
func domainRole(s *siteinfo.EnrichedSite, domain string) string {
	role := "alias"
	if len(s.Domains) > 0 && s.Domains[0] == domain {
		role = "primary"
	}
	return role + " · e edit · x remove"
}

func worktreeWorkerGlyph(wt *siteinfo.WorktreeInfo, name string) string {
	st, glyph, _ := workerVisual(worktreeWorkerFailing(wt, name), worktreeWorkerUnreachable(wt, name), worktreeWorkerRunning(wt, name), worktreeWorkerSuspended(wt, name))
	return st.Render(glyph)
}

func worktreeWorkerStateText(wt *siteinfo.WorktreeInfo, name string) string {
	st, _, word := workerVisual(worktreeWorkerFailing(wt, name), worktreeWorkerUnreachable(wt, name), worktreeWorkerRunning(wt, name), worktreeWorkerSuspended(wt, name))
	return st.Render(word)
}

func worktreeDBStateText(wt siteinfo.WorktreeInfo) string {
	if wt.DBIsolated {
		name := wt.DBDatabase
		if name == "" {
			name = "isolated"
		}
		return runningStyle.Render(name)
	}
	return dimStyle.Render("shared with parent")
}

// worktreeVersionText shows the effective PHP/Node version with an
// "(inherited)" hint when the value comes from the parent rather than a
// .lerd.yaml override on the worktree.
func worktreeVersionText(version string, override bool) string {
	if version == "" {
		return dimStyle.Render("not set")
	}
	if override {
		return accentStyle.Render(version)
	}
	return dimStyle.Render(version + " (inherited)")
}

func workerGlyphFor(s *siteinfo.EnrichedSite, name string) string {
	st, glyph, _ := workerVisual(workerFailing(s, name), workerUnreachable(s, name), workerRunning(s, name), workerSuspended(s, name))
	return st.Render(glyph)
}

func workerStateText(s *siteinfo.EnrichedSite, name string) string {
	st, _, word := workerVisual(workerFailing(s, name), workerUnreachable(s, name), workerRunning(s, name), workerSuspended(s, name))
	return st.Render(word)
}

func onOffGlyph(on bool) string {
	if on {
		return runningStyle.Render(glyphRunning)
	}
	return stoppedStyle.Render(glyphStopped)
}

func onOffText(on bool) string {
	if on {
		return runningStyle.Render("on")
	}
	return dimStyle.Render("off")
}

func lanShareText(port int) string {
	if port <= 0 {
		return dimStyle.Render("off")
	}
	ip := primaryLANIP()
	if ip == "" {
		return runningStyle.Render(fmt.Sprintf("sharing on port %d", port))
	}
	return runningStyle.Render(fmt.Sprintf("http://%s:%d", ip, port))
}

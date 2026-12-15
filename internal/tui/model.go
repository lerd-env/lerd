package tui

import (
	"cmp"
	"context"
	"fmt"
	"github.com/geodro/lerd/internal/spxreport"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dbview"
	lerddumps "github.com/geodro/lerd/internal/dumps"
	"github.com/geodro/lerd/internal/eventbus"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/reqstats"
	"github.com/geodro/lerd/internal/sitedoctor"
	"github.com/geodro/lerd/internal/siteinfo"
	"github.com/geodro/lerd/internal/stats"
	lerdUpdate "github.com/geodro/lerd/internal/update"
	zone "github.com/lrstanley/bubblezone/v2"
)

// focusPane identifies which pane currently owns keyboard focus. Detail sits
// permanently in the right column below the services list, so it's always
// reachable via tab cycling.
type focusPane int

const (
	paneSites focusPane = iota
	paneServices
	paneDatabases
	paneDetail
)

// detailMode picks what the right-hand pane renders. Site detail is the
// default; pressing S swaps it for settings and ? swaps it for the full
// keybinding reference. Kept as a single pane, not a separate overlay,
// so the user never leaves the main dashboard.
type detailMode int

const (
	detailSite detailMode = iota
	detailSettings
	detailDumps
	detailSystem
)

// topTab identifies the active top-level screen. The tab bar switches the
// whole body between a 6-card dashboard overview, the sites screen (list +
// site detail) and the services screen (list + service detail). Clickable in
// the tab strip and cyclable with ctrl+left / ctrl+right.
type topTab int

const (
	tabDashboard topTab = iota
	tabSites
	tabServices
	tabDatabases
	// tabCore shows one of lerd's own processes (dns, nginx, the watcher). It
	// is reached from the sidebar footer and stays out of the ctrl+arrow cycle.
	tabCore
	// tabRuntimes lists the installed PHP and Node versions; also sidebar-only.
	tabRuntimes
)

func (t topTab) label() string {
	switch t {
	case tabDashboard:
		return "Dashboard"
	case tabServices:
		return "Services"
	case tabDatabases:
		return "Databases"
	default:
		return "Sites"
	}
}

// orderedTabs is the left-to-right order the tab bar renders and the order
// nextTab cycles through.
var orderedTabs = []topTab{tabDashboard, tabSites, tabServices, tabDatabases}

// Model is the bubbletea root. Panes are all projections of snap plus small
// per-pane cursor/scroll state, so every refresh cycle rebuilds from a single
// source of truth without stale data.
type Model struct {
	width, height int

	snap Snapshot

	activeTab topTab

	// Sidebar state. sideFocus says the sidebar owns the arrow keys; sideKey is
	// its selected row, kept in step with activeTab and the list cursors.
	sideFocus   bool
	sideKey     string
	sideScroll  int
	sideOverlay bool // narrow terminals show the sidebar only on demand
	collapsedWS map[string]bool

	detailMode detailMode
	focus      focusPane

	siteCursor int
	siteScroll int
	siteFilter string
	siteSort   siteSortMode

	svcCursor int
	svcScroll int
	svcFilter string
	svcSort   svcSortMode

	// Filter-input mode: when active, key runes go into the active filter
	// instead of firing actions. Which pane is being filtered is determined
	// by focus. Exited by esc or enter.
	filterActive bool

	detailCursor int // index into detail rows (workers + toggles)
	detailScroll int // vertical scroll offset for the site detail view

	// Client-tool cursor inside the service detail pane, an index into the
	// shim rows the selected service may toggle. Separate from detailCursor
	// because the two panes hold different selections at the same time.
	svcDetailCursor int

	// Entity listings per service, filled by the async listing command since
	// each declared kind runs a command inside the container. A present entry
	// (even an empty one) means "already listed"; svcEntitiesLoading names the
	// service currently in flight.
	svcEntities        map[string][]serviceEntityKind
	svcEntitiesLoading string

	// Databases tab state. The engine listing is loaded once on arrival (each
	// engine is introspected inside its container) and held until a manual
	// refresh, so navigating the pane costs nothing. dbCursor indexes the
	// database rows only; engine headers are captions.
	dbEngines   []dbview.Engine
	dbLoading   bool
	dbLoaded    bool
	dbCursor    int
	dbScroll    int
	settingsRow int // index into settings rows
	systemRow   int // index into navigable system rows
	helpScroll  int // vertical scroll offset for the help view

	// Active sub-tab within the site detail view (overview / logs / env /
	// debug / doctor). Only meaningful when detailMode == detailSite; tabs
	// other than overview are read-only views.
	siteTab siteTab

	// Doctor tab state. doctorChecks caches the last run keyed by doctorSite, so
	// switching away and back shows the result instantly while pressing 5 again
	// forces a fresh run. doctorLoading is set while the (potentially slow,
	// container-execing) checks are in flight.
	doctorChecks  []sitedoctor.Check
	doctorSite    string
	doctorLoading bool

	// Request-timing panel on the site Overview, read from the durable store the
	// watcher fills. timingKey is the site+branch+window the held figures belong
	// to, so a late read for a scope the user has left is discarded; timingRange
	// and timingScope are the cycle positions for the window and the branch.
	timingRange int
	timingScope int
	// instancePick names the instance the site view follows: its URL, worker
	// rows and log targets. A site without it follows its first instance.
	instancePick string
	// timingProfiles is the freshest SPX capture per slow route, when one exists.
	timingProfiles map[string]spxreport.Profile
	timingKey      string
	timingAt       time.Time
	timingLoaded   bool
	timingErr      error
	timing         reqstats.Analytics
	timingRecent   []reqstats.Record

	// Picker state (PHP/Node version). When active, up/down navigates
	// pickerOptions instead of detail rows and enter applies the pick.
	// pickerWorktreePath is set when the picker was opened from a per-
	// worktree row; applyPicker uses it as the cwd so the change writes
	// .php-version / .node-version inside the worktree's checkout.
	pickerKind    detailKind
	pickerOptions []string
	// pickerDisabled is parallel to pickerOptions: a true entry is shown dimmed
	// and skipped on navigation and apply. Used to reflect a framework's PHP
	// range so out-of-range versions are visible but not selectable.
	pickerDisabled     []bool
	pickerCursor       int
	pickerWorktreePath string
	pickerWorktreeName string
	// pickerSnapshotNames is parallel to pickerOptions for the keep picker,
	// holding the real snapshot name behind each annotated line.
	pickerSnapshotNames []string
	// pickerSnapshotKept is parallel to it: whether that snapshot is already
	// kept, which decides whether applying pins or releases it.
	pickerSnapshotKept    []bool
	pickerSnapshotService string
	pickerSnapshotDB      string

	// Domain-input state: when active, typing adds characters to the
	// pending domain name; enter runs `lerd domain add`, esc cancels.
	// When domainInputEditing is non-empty, the input is editing that
	// existing full domain — commit chains an add-new + remove-old.
	domainInputActive  bool
	domainInput        string
	domainInputEditing string

	showLogs  bool
	logScroll int // lines scrolled back from tail (0 = live tail)
	logTail   *logTail
	logCursor int // index into currentLogTargets() for the focused item

	status       string
	statusExpiry time.Time

	sub     *eventbus.Subscriber
	version string

	// Latest version reported by the 24h-cached update check. Non-empty
	// when a newer release is available; rendered as a banner in the
	// header so users see it without running lerd status.
	updateAvailable string

	// Buffer of recent debug events surfaced by the Debug pane (D key).
	// Holds every kind (dump, query, job, view, mail, cache, event, http)
	// raw so each lens can render its own fields; capped at dumpsBufferCap.
	// New events arrive batched via debugBatchMsg from the goroutine started by Run
	// when the program boots. Independent of the in-memory ring inside
	// lerd-ui because the TUI runs in its own process and only sees what
	// the SSE connection delivers.
	debug             []lerddumps.Event
	debugLens         int // index into debugLenses; which kind is shown
	dumpsCursor       int
	dumpsScroll       int
	dumpsFilter       string
	dumpsFilterActive bool
	dumpsExpanded     map[string]bool

	// Debug context-filter chips: when non-empty, only entries whose
	// Type matches are shown. Toggled by `1` (fpm) / `2` (cli) in
	// the Debug view; mutually exclusive — setting one clears the other.
	dumpsCtxFilter string

	// Command palette state: when paletteActive is true, all keystrokes go
	// into paletteInput until enter or esc. Press `:` to open from any
	// pane; commits as `lerd <args>` via runLerd.
	paletteActive bool
	paletteInput  string
	// ctrl+p palette: fuzzy places and reversible actions over the screen.
	quickActive bool
	quickQuery  string
	quickCursor int
	quickCache  []quickAction
	// paletteDir is where the next palette command runs; empty means the TUI's
	// own working directory. Set by shortcuts that open the palette for a site.
	paletteDir string

	// Help modal: replaces the prior detailHelp pane-swap. `?` toggles it
	// on; renders as a centered overlay so the user keeps their current
	// pane context underneath (well, would, if we composited — see modal.go).
	helpModalActive bool

	// Confirmation modal: gates destructive actions. When confirmActive is
	// true, the screen shows a y/n prompt; pressing y runs confirmAction,
	// n/esc dismisses. Used so single-key actions like `x` on a domain
	// row don't fire by accident.
	confirmActive bool
	confirmTitle  string
	confirmBody   string
	confirmAction tea.Cmd

	// Toast notifications: persistent right-aligned banners stacked above
	// the footer. Capped at maxVisibleToasts, auto-expire after toastTTL,
	// dismissible with `d`. Replaces the prior disappearing status bar as
	// the post-action feedback surface.
	toasts []toast

	// Log filter: free-text needle highlighted within the log pane. When
	// logFilterActive is true, runes feed the input instead of firing
	// actions; commit with enter, clear with esc. Severity colouring is
	// always on; the filter just dims non-matching lines.
	logFilter       string
	logFilterActive bool

	// Latest container resource snapshot used by the dashboard pane.
	// Populated by the background poller started in Run; until it ticks
	// once the snapshot is zero-valued (Available=false) and the
	// dashboard renders a "collecting…" placeholder.
	stats stats.Snapshot
	// vmMemory is the Podman VM's out-of-memory record, empty with no kills.
	vmMemory vmMemoryMsg

	svcTab     int       // service view tab: svcTabOverview or svcTabLogs
	coreName   string    // the lerd process shown on tabCore: dns, nginx or watcher
	rtCursor   int       // selected row in the PHP & Node view
	dashScroll int       // first dashboard line on screen
	dashCursor int       // selected Needs-attention card
	cpuHist    []float64 // recent total CPU samples for the dashboard sparkline

	// Activity feed: a capped ring of recent state-change events derived by
	// diffing successive snapshots, mirroring the web UI's Recent Activity.
	// prevSnap holds the last snapshot the diff ran against.
	activity []activityEvent
	prevSnap *Snapshot

	// followCursor is set by keyboard navigation so the next render scrolls
	// the focused pane to keep the selected row visible. The mouse wheel
	// leaves it false and moves the scroll offset directly, so wheeling scrolls
	// the viewport without dragging the selection along. Cleared after each
	// render.
	followCursor bool
}

// DumpEntry is a TUI-side mirror of dumps.Event with the fields rendering
// needs cached as strings so the View path doesn't allocate per frame.
type DumpEntry struct {
	ID      string
	TS      string
	Type    string
	Site    string
	Request string
	File    string
	Line    int
	Label   string
	Text    string
}

// NewModel builds an initial model. The caller is expected to call
// podman.Cache.Start before running; NewModel itself is pure.
func NewModel(version string) *Model {
	return &Model{
		width:       100,
		height:      30,
		activeTab:   tabDashboard,
		focus:       paneDetail,
		sideFocus:   true,
		sideKey:     "dash",
		logTail:     newLogTail(),
		timingRange: defaultTimingRange,
		sub:         eventbus.Default.Subscribe(),
		version:     version,
	}
}

// Init implements tea.Model. Kicks off the first snapshot load, the refresh
// ticker, the eventbus subscription, a one-shot update check, and the
// spinner tick (a perpetual 100ms heartbeat so the spinner glyph stays
// animated whenever a "…" status is showing).
func (m *Model) Init() tea.Cmd {
	return tea.Batch(
		loadCmd(),
		tickCmd(10*time.Second),
		busCmd(m.sub),
		updateCheckCmd(m.version),
		spinnerTickCmd(),
		// lipgloss v2 has no render-time adaptive colour, so ask the terminal
		// for its background and adapt the greys once it answers.
		tea.RequestBackgroundColor,
	)
}

// updateCheckMsg carries the result of the cached update lookup back into
// the model. Empty Latest means "on the latest version or check failed".
type updateCheckMsg struct{ Latest string }

// updateCheckCmd reads the 24h update cache (populated by lerd status /
// lerd doctor). We don't fire a live GitHub request ourselves — if no
// other command has run lately, the banner just stays hidden.
func updateCheckCmd(current string) tea.Cmd {
	return func() tea.Msg {
		info, _ := lerdUpdate.CachedUpdateCheck(current)
		if info == nil {
			return updateCheckMsg{}
		}
		return updateCheckMsg{Latest: info.LatestVersion}
	}
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// followCursor is a one-shot consumed by the render that follows this
	// update: clear it here, before any handler runs, so keyboard navigation
	// can re-arm it and the wheel (which doesn't) leaves the scroll offset put.
	m.followCursor = false

	switch msg := msg.(type) {
	case dumpsClearedMsg:
		m.debug = nil
		m.dumpsExpanded = nil
		m.dumpsCursor = 0
		m.dumpsScroll = 0
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		// A sidebar hidden by the new width must not keep the keys.
		if layoutFor(m.width, m.height).sideW > 0 {
			m.sideOverlay = false
		} else if m.sideFocus && !m.sideOverlay {
			m.focusMain()
		}
		return m, nil

	case tea.BackgroundColorMsg:
		applyBackground(msg.IsDark())
		applySurfaces(msg.Color)
		return m, nil

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.MouseMsg:
		return m.handleMouse(msg)

	case refreshMsg:
		return m, loadCmd()

	case busMsg:
		// Re-chain busCmd or the subscription stops draining after the
		// first publish. The snapshot reload runs in parallel.
		return m, tea.Batch(loadCmd(), busCmd(m.sub))

	case snapshotMsg:
		m.recordActivity(msg.snap, time.Now())
		m.snap = msg.snap
		m.refreshQuick()
		m.clampCursors()
		return m, tea.Batch(tickCmd(10*time.Second), m.ensureTiming())

	case timingResultMsg:
		// Discard a read that landed after the user moved to another site, branch
		// or window, so the panel never shows one scope's figures under another's.
		if msg.cacheKey == m.timingKey {
			m.timing, m.timingRecent, m.timingErr = msg.analytic, msg.recent, msg.err
			m.timingProfiles = msg.profiles
			m.timingLoaded = true
		}
		return m, nil

	case ActionResult:
		m.setStatus(formatAction(msg), 5*time.Second)
		m.enqueueToastForResult(msg)
		// A finished snapshot has to appear in the listing the Databases tab
		// holds; nothing else invalidates it until a manual refresh.
		return m, tea.Batch(loadCmd(), m.reloadDatabases())

	case logLineMsg:
		if msg.source == m.logTail.Source() {
			return m, m.logTail.Follow()
		}
		return m, nil

	case logClosedMsg:
		return m, nil

	case updateCheckMsg:
		m.updateAvailable = msg.Latest
		return m, nil

	case debugBatchMsg:
		for _, ev := range msg {
			m.appendDebug(ev)
		}
		return m, nil

	case statsMsg:
		m.stats = msg.snap
		m.recordCPU(msg.snap)
		return m, nil

	case vmMemoryMsg:
		m.vmMemory = msg
		return m, nil

	case doctorResultMsg:
		// Discard a result that landed after the user moved to another site,
		// so the panel never shows one site's checks under another.
		if msg.site == m.doctorSite {
			m.doctorChecks = msg.resp.Checks
			m.doctorLoading = false
		}
		return m, nil

	case databasesMsg:
		m.dbEngines = msg.engines
		m.dbLoading = false
		m.dbLoaded = true
		return m, nil

	case serviceEntitiesMsg:
		if m.svcEntities == nil {
			m.svcEntities = map[string][]serviceEntityKind{}
		}
		m.svcEntities[msg.service] = msg.kinds
		if m.svcEntitiesLoading == msg.service {
			m.svcEntitiesLoading = ""
		}
		// The selection may have moved while this listing was in flight; ask
		// again so the service now under the cursor gets its own.
		return m, m.ensureServiceEntities()

	case spinnerTickMsg:
		// Heartbeat: prune expired toasts, then re-arm at the fast 10Hz
		// cadence if a "…" status is currently visible (so the spinner
		// glyph advances smoothly), or at the slow 1Hz cadence
		// otherwise. This cuts idle ticks from 10/s to 1/s — enough to
		// keep the header clock current without redrawing the screen on
		// an idle TUI.
		m.pruneExpiredToasts()
		if m.statusInFlight() {
			return m, spinnerTickCmd()
		}
		return m, spinnerIdleTickCmd()
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	return m.handleMainKey(msg)
}

func (m *Model) handleMainKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// Confirmation prompt sits above every other input mode so y / n always
	// resolve the guard rail rather than firing the underlying pane action.
	if m.confirmActive {
		return m.handleConfirmKey(msg)
	}
	if m.paletteActive {
		return m.handlePaletteKey(msg)
	}
	if m.quickActive {
		return m.handleQuickKey(msg)
	}
	if m.helpModalActive {
		return m.handleHelpModalKey(msg)
	}
	// Picker is a modal overlay too — every key it doesn't own is a no-op
	// so the user explicitly commits or cancels. Without this, single-key
	// shortcuts leak behind the overlay and tab moves focus off paneDetail,
	// orphaning the picker.
	if m.pickerModalActive() {
		return m.handlePickerKey(msg)
	}
	if m.dumpsFilterActive {
		return m.handleDumpsFilterKey(msg)
	}
	if m.logFilterActive {
		return m.handleLogFilterKey(msg)
	}
	if m.filterActive {
		return m.handleFilterKey(msg)
	}
	if m.domainInputActive {
		return m.handleDomainInputKey(msg)
	}
	if msg.String() == "ctrl+p" && !m.modalActive() {
		m.openQuick()
		return m, nil
	}
	if cmd, handled := m.handleSidebarKey(msg); handled {
		return m, cmd
	}
	if cmd, handled := m.handleDashKey(msg); handled {
		return m, cmd
	}
	if cmd, handled := m.handleServiceKey(msg); handled {
		return m, cmd
	}
	if cmd, handled := m.handleCoreKey(msg); handled {
		return m, cmd
	}
	if cmd, handled := m.handleDatabaseKey(msg); handled {
		return m, cmd
	}
	if cmd, handled := m.handleRuntimeKey(msg); handled {
		return m, cmd
	}
	switch msg.String() {
	case "ctrl+c", "q":
		m.logTail.Stop()
		eventbus.Default.Unsubscribe(m.sub)
		return m, tea.Quit

	case "enter", "space":
		if m.focus == paneDetail {
			if m.pickerKind != kindInfo {
				return m, m.applyPicker()
			}
			if m.detailMode == detailSettings {
				return m, m.settingsToggle(m.settingsRows())
			}
			if m.detailMode == detailSystem {
				return m, m.systemToggle(m.systemRows())
			}
			if m.detailMode == detailDumps {
				return m, m.toggleDumpExpand()
			}
			// The Services tab's detail pane owns the client-tool rows; on the
			// Dashboard focus parks here with no list selection, so nothing is
			// toggled there.
			if m.activeTab == tabServices {
				return m, m.toggleServiceShim()
			}
			// Row toggling only applies to a site's detail; the Dashboard parks
			// focus on the detail pane with no list selection, so don't mutate
			// the carried-over site there.
			if m.activeTab != tabSites {
				return m, nil
			}
			return m, m.detailToggleSelected(m.currentSite(), m.siteRows(m.currentSite()), navigableRows(m.siteRows(m.currentSite())))
		}
		return m, nil

	case "esc":
		if m.pickerKind != kindInfo {
			m.closePicker()
			return m, nil
		}
		if m.detailMode != detailSite {
			m.detailMode = detailSite
		}
		return m, nil

	case "S":
		// Settings / system / dumps swap the Sites tab's detail pane; they
		// have no surface on the other tabs, so they no-op there.
		if m.activeTab != tabSites {
			return m, nil
		}
		if m.detailMode == detailSettings {
			m.detailMode = detailSite
		} else {
			m.detailMode = detailSettings
			m.settingsRow = 0
			// Jump focus into the detail pane so the user can move through
			// settings immediately without a separate tab press. No-op when
			// already focused there.
			m.focus = paneDetail
		}
		return m, nil

	case "?":
		// Help is now a centered modal overlay (modal.go) instead of a
		// detail-pane swap; the toggle simply flips the active flag.
		m.helpModalActive = !m.helpModalActive
		if m.helpModalActive {
			m.helpScroll = 0
		}
		return m, nil

	case "D":
		if m.activeTab != tabSites {
			return m, nil
		}
		if m.detailMode == detailDumps {
			m.detailMode = detailSite
		} else {
			m.detailMode = detailDumps
			m.debugLens = 0
			m.dumpsCursor = 0
			m.dumpsScroll = 0
			m.focus = paneDetail
		}
		return m, nil

	case "Y":
		if m.activeTab != tabSites {
			return m, nil
		}
		if m.detailMode == detailSystem {
			m.detailMode = detailSite
		} else {
			m.detailMode = detailSystem
			m.systemRow = 0
			m.detailScroll = 0
			m.focus = paneDetail
		}
		return m, nil

	case "ctrl+right":
		m.switchTab(m.nextTab(+1))
		return m, m.afterNav()

	case "ctrl+left":
		m.switchTab(m.nextTab(-1))
		return m, m.afterNav()

	case "left", "right":
		// The Overview lays Domains beside Toggles when the pane is wide enough;
		// left and right cross between those columns while up and down walk one.
		if m.timingActive() && m.focus == paneDetail {
			site := m.currentSite()
			rows := m.siteRows(site)
			m.detailCursor = hopDetailColumn(rows, navigableRows(rows), m.detailCursor, m.detailInnerWidth())
			m.followCursor = true
		}
		return m, nil

	case "tab":
		m.focus = m.nextFocus(+1)
		return m, m.afterNav()

	case "shift+tab":
		m.focus = m.nextFocus(-1)
		return m, m.afterNav()

	case "up", "k":
		m.moveCursor(-1)
		return m, m.afterNav()

	case "down", "j":
		m.moveCursor(1)
		return m, m.afterNav()

	case "pgup":
		m.moveCursor(-10)
		return m, m.afterNav()

	case "pgdown":
		m.moveCursor(10)
		return m, m.afterNav()

	case "home", "g":
		m.setCursor(0)
		return m, m.afterNav()

	case "end", "G":
		m.setCursor(1 << 30)
		return m, m.afterNav()

	case "l":
		// On the Sites tab logs are a tab, not an overlay: `l` is the shortcut to
		// it. An overlay opened on another tab still closes here, or `l` would
		// select the tab underneath and leave the pane stuck open.
		if m.activeTab == tabSites && m.detailMode == detailSite && m.currentSite() != nil && !m.showLogs {
			return m, m.selectSiteTabByID(tabSiteLogs)
		}
		return m, m.toggleLogs()

	case "t":
		return m, m.actionShell()

	case "W":
		if s := m.currentSite(); s != nil && m.activeTab == tabSites {
			m.openPaletteIn(s.Path, "worktree add ")
		}
		return m, nil

	case "E":
		if s := m.currentSite(); s != nil && m.activeTab == tabSites {
			m.setStatus("opening "+s.Name+" in your editor…", 5*time.Second)
			return m, runLerd(s.Path, "code")
		}
		return m, nil

	case "F":
		if s := m.currentSite(); s != nil && m.activeTab == tabSites && s.Path != "" {
			return m, m.openURL(s.Path)
		}
		return m, nil

	case "/":
		if m.detailMode == detailDumps {
			m.dumpsFilterActive = true
			return m, nil
		}
		if m.focus == paneSites || m.focus == paneServices {
			m.filterActive = true
		}
		return m, nil

	case "c":
		if m.detailMode == detailDumps {
			return m, m.clearDumps()
		}
		return m, nil

	case "d":
		// Dismiss the newest toast. We don't bind d to anything else in
		// the global keymap, so the action is safe regardless of focus.
		if len(m.toasts) > 0 {
			m.dismissNewestToast()
			return m, nil
		}
		return m, nil

	case "T":
		if m.detailMode == detailDumps {
			return m, m.toggleDumpsBridge()
		}
		return m, nil

	case ":":
		m.openPalette()
		return m, nil

	case "f":
		if m.showLogs {
			m.logFilterActive = true
		}
		return m, nil

	case "o":
		switch m.focus {
		case paneSites:
			m.siteSort = (m.siteSort + 1) % siteSortModes
			m.siteCursor = 0
		case paneServices:
			m.svcSort = (m.svcSort + 1) % 3
			m.svcCursor = 0
		}
		return m, nil

	case "[":
		// [ / ] cycle whatever the focused surface offers: the Debug lens, the
		// timing window on Overview, or the log target anywhere logs are showing.
		if m.inDebugView() {
			m.cycleDebugLens(-1)
			m.detailScroll = 0
			return m, nil
		}
		if m.timingActive() && !m.showLogs {
			return m, m.cycleTimingRange(-1)
		}
		return m, m.cycleLogTarget(-1)

	case "]":
		if m.inDebugView() {
			m.cycleDebugLens(1)
			m.detailScroll = 0
			return m, nil
		}
		if m.timingActive() && !m.showLogs {
			return m, m.cycleTimingRange(1)
		}
		return m, m.cycleLogTarget(1)

	case "w":
		if m.inDebugView() {
			return m, m.toggleDebugWorkers()
		}
		return m, nil

	case "{":
		if m.showLogs || m.logsInDetail() {
			m.logScroll += 10
		}
		return m, nil

	case "}":
		if m.showLogs || m.logsInDetail() {
			m.logScroll -= 10
			if m.logScroll < 0 {
				m.logScroll = 0
			}
		}
		return m, nil

	case "s":
		return m, m.actionStart()

	case "x":
		if handled, cmd := m.removeFocusedDomain(); handled {
			return m, cmd
		}
		return m, m.actionStop()

	case "a":
		if m.activeTab == tabSites && m.focus == paneDetail && m.detailMode == detailSite && m.currentSite() != nil {
			m.openDomainInput()
			return m, nil
		}
		return m, nil

	case "e":
		if m.editFocusedDomain() {
			return m, nil
		}
		return m, nil

	case "r":
		return m, m.actionRestart()

	case "p":
		return m, m.actionPauseToggle()

	case "R":
		// A manual refresh re-lists entities too; they are cached until then
		// because each listing execs in the service container.
		m.svcEntities = nil
		return m, tea.Batch(loadCmd(), m.ensureServiceEntities(), m.reloadDatabases())

	case "H":
		return m, m.actionHealWorkers()

	case "u":
		return m, m.actionServiceUpdate()

	case "i":
		// On a site with instances i walks them; the URL, the workers and the
		// logs follow the one picked.
		if m.activeTab == tabSites && m.detailMode == detailSite && len(m.siteInstances(m.currentSite())) > 0 {
			return m, m.cycleSiteInstance(1)
		}
		return m, nil

	case "b":
		// On a site b walks its checkout and worktrees, which also scopes the
		// timing panel; on the Services tab it stays the service rollback.
		if m.activeTab == tabSites && m.detailMode == detailSite && len(timingScopes(m.currentSite())) > 1 {
			return m, m.cycleSiteBranch(1)
		}
		return m, m.actionServiceRollback()

	case "n":
		// Taking a snapshot only adds a file, so it is in scope as a quick
		// action; every other database operation overwrites or destroys.
		if m.activeTab == tabDatabases {
			return m, m.actionDatabaseSnapshot()
		}
		return m, nil

	case "K":
		// Keeping a snapshot only exempts it from retention, so it belongs with
		// the other reversible quick actions.
		if m.activeTab == tabDatabases {
			m.openSnapshotKeepPicker()
			return m, nil
		}
		return m, nil

	case "O":
		return m, m.openInBrowserCmd()

	case "1":
		if m.detailMode == detailDumps {
			m.dumpsCtxFilter = toggleString(m.dumpsCtxFilter, "fpm")
			m.dumpsCursor = 0
			m.dumpsScroll = 0
			return m, nil
		}
		return m, m.selectSiteTab(1)

	case "2":
		if m.detailMode == detailDumps {
			m.dumpsCtxFilter = toggleString(m.dumpsCtxFilter, "cli")
			m.dumpsCursor = 0
			m.dumpsScroll = 0
			return m, nil
		}
		return m, m.selectSiteTab(2)

	case "3":
		return m, m.selectSiteTab(3)

	case "4":
		return m, m.selectSiteTab(4)

	case "5":
		return m, m.selectSiteTab(5)
	}
	return m, nil
}

// selectSiteTab switches to the n-th site tab (1-based) drawn from the focused
// site's available tabs — the single mapping the number-key shortcuts and the
// tab strip both derive from, so the displayed number and the working key can't
// diverge. Out-of-range numbers are no-ops.
func (m *Model) selectSiteTab(n int) tea.Cmd {
	if m.detailMode != detailSite {
		return nil
	}
	tabs := availableSiteTabs(m.currentSite())
	if n < 1 || n > len(tabs) {
		return nil
	}
	return m.selectSiteTabByID(tabs[n-1])
}

// selectSiteTabByID switches to a tab by identity, for the shortcuts that name a
// tab rather than its position (`l` for Logs). The Doctor tab routes through
// openDoctorTab so its on-demand run still fires; the Logs tab retargets the
// tail so it starts streaming on arrival rather than on the next selection move.
func (m *Model) selectSiteTabByID(tab siteTab) tea.Cmd {
	if m.detailMode != detailSite {
		return nil
	}
	if tab == tabSiteDoctor {
		return m.openDoctorTab()
	}
	m.siteTab = tab
	m.detailScroll = 0
	// Switching to a tab focuses the detail pane so arrow keys navigate the tab
	// content rather than the list pane the user came from.
	m.focus = paneDetail
	if tab == tabSiteLogs {
		m.logScroll = 0
		return m.afterNav()
	}
	return nil
}

// actionServiceUpdate runs `lerd service update <name>` for the selected
// service (no tag — applies the safe in-strategy update). Worker rows
// have no upstream image so we no-op there.
func (m *Model) actionServiceUpdate() tea.Cmd {
	if m.activeTab != tabServices {
		return nil
	}
	svc := m.currentService()
	if svc == nil || svc.WorkerKind != "" {
		return nil
	}
	m.setStatus("updating "+svc.Name+"…", 30*time.Second)
	return runLerd("", "service", "update", svc.Name)
}

// actionServiceRollback runs `lerd service rollback <name>` for the selected
// service, reverting to the previously-running image.
func (m *Model) actionServiceRollback() tea.Cmd {
	if m.activeTab != tabServices {
		return nil
	}
	svc := m.currentService()
	if svc == nil || svc.WorkerKind != "" {
		return nil
	}
	m.setStatus("rolling back "+svc.Name+"…", 30*time.Second)
	return runLerd("", "service", "rollback", svc.Name)
}

// actionHealWorkers shells out to `lerd worker heal` so every failed
// worker on the box gets reset-failed + start. The CLI command is the
// single source of heal logic; the TUI just triggers it and refreshes
// the snapshot once it returns. No site context required — heal scans
// every registered site.
func (m *Model) actionHealWorkers() tea.Cmd {
	m.setStatus("healing failed workers…", 10*time.Second)
	return tea.Sequence(runLerd("", "worker", "heal"), loadCmd())
}

// openDomainInput switches into domain-input mode for adding a new domain.
// Focus is pinned to paneDetail so the user sees the input next to the
// domains list they were just looking at.
func (m *Model) openDomainInput() {
	m.domainInputActive = true
	m.domainInput = ""
	m.domainInputEditing = ""
	m.focus = paneDetail
}

// openDomainEdit enters domain-input mode pre-filled with the short form
// of `full`. On commit the handler runs add-new + remove-old as a sequence,
// which gives rename semantics without a dedicated `lerd domain rename`
// command.
func (m *Model) openDomainEdit(full string) {
	m.domainInputActive = true
	m.domainInput = trimTLD(full)
	m.domainInputEditing = full
	m.focus = paneDetail
}

// editFocusedDomain is called from handleMainKey when `e` is pressed with
// the detail cursor on a domain row. Returns false when the focus/row
// doesn't match so other bindings keep working.
func (m *Model) editFocusedDomain() (handled bool) {
	if m.activeTab != tabSites || m.focus != paneDetail || m.detailMode != detailSite {
		return false
	}
	s := m.currentSite()
	if s == nil {
		return false
	}
	rows := m.siteRows(s)
	nav := navigableRows(rows)
	if m.detailCursor >= len(nav) {
		return false
	}
	row := rows[nav[m.detailCursor]]
	if row.kind != kindDomain {
		return false
	}
	m.openDomainEdit(row.domain)
	return true
}

// handleDomainInputKey collects characters for the new domain, commits on
// enter (running `lerd domain add <short>` from the site dir), cancels on
// esc. Unlike filter input we're not narrowing a list in real time, so no
// refresh is needed until the subprocess exits.
func (m *Model) handleDomainInputKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.domainInputActive = false
		m.domainInput = ""
		m.domainInputEditing = ""
		return m, nil
	case "enter":
		s := m.currentSite()
		value := strings.TrimSpace(m.domainInput)
		editing := m.domainInputEditing
		m.domainInputActive = false
		m.domainInput = ""
		m.domainInputEditing = ""
		if s == nil || value == "" {
			return m, nil
		}
		value = strings.ToLower(strings.TrimSuffix(value, "."+currentTLD()))
		if editing != "" {
			// No-op if the user pressed enter without changing anything.
			if value == trimTLD(editing) {
				return m, nil
			}
			oldShort := trimTLD(editing)
			m.setStatus("renaming "+editing+" → "+value+"…", 5*time.Second)
			return m, tea.Sequence(
				runLerd(s.Path, "domain", "add", value),
				runLerd(s.Path, "domain", "remove", oldShort),
			)
		}
		m.setStatus("adding domain "+value+"…", 5*time.Second)
		return m, runLerd(s.Path, "domain", "add", value)
	case "ctrl+c":
		m.logTail.Stop()
		return m, tea.Quit
	case "backspace":
		if len(m.domainInput) > 0 {
			r := []rune(m.domainInput)
			m.domainInput = string(r[:len(r)-1])
		}
	default:
		if msg.Text != "" {
			m.domainInput += msg.Text
		}
	}
	return m, nil
}

// handleLogFilterKey collects characters for the log-pane search input.
// Mirrors handleDumpsFilterKey's shape: esc clears + exits, enter commits
// + exits, backspace removes, runes append. Live filtering is cheap because
// styleLogLine runs per visible row only — typing doesn't re-process the
// entire ring buffer.
func (m *Model) handleLogFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.logFilter = ""
		m.logFilterActive = false
	case "enter":
		m.logFilterActive = false
	case "ctrl+c":
		m.logTail.Stop()
		return m, tea.Quit
	case "backspace":
		if len(m.logFilter) > 0 {
			r := []rune(m.logFilter)
			m.logFilter = string(r[:len(r)-1])
		}
	default:
		if msg.Text != "" {
			m.logFilter += msg.Text
		}
	}
	return m, nil
}

// handleDumpsFilterKey collects characters for the dumps search input,
// matches handleFilterKey's shape: typed runes append to dumpsFilter,
// backspace removes, enter commits and exits, esc clears + exits. The
// filter is applied live by dumpsContentLines so the visible list narrows
// as the user types.
func (m *Model) handleDumpsFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.dumpsFilter = ""
		m.dumpsFilterActive = false
		m.dumpsCursor = 0
		m.dumpsScroll = 0
	case "enter":
		m.dumpsFilterActive = false
	case "ctrl+c":
		m.logTail.Stop()
		return m, tea.Quit
	case "backspace":
		if len(m.dumpsFilter) > 0 {
			r := []rune(m.dumpsFilter)
			m.dumpsFilter = string(r[:len(r)-1])
			m.dumpsCursor = 0
			m.dumpsScroll = 0
		}
	default:
		if msg.Text != "" {
			m.dumpsFilter += msg.Text
			m.dumpsCursor = 0
			m.dumpsScroll = 0
		}
	}
	return m, nil
}

// handleFilterKey runs while the filter input is active. Typed runes are
// appended to the filter for the currently focused pane; backspace removes
// the last rune; enter and esc exit input mode (esc also clears the
// filter). Actions, tab, navigation are all suppressed while filter mode
// is active so the user can type freely.
func (m *Model) handleFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	target := m.filterTarget()
	switch msg.String() {
	case "esc":
		*target = ""
		m.filterActive = false
		m.resetFilteredCursor()
	case "enter":
		m.filterActive = false
	case "ctrl+c":
		m.logTail.Stop()
		return m, tea.Quit
	case "backspace":
		if len(*target) > 0 {
			r := []rune(*target)
			*target = string(r[:len(r)-1])
			m.resetFilteredCursor()
		}
	default:
		if msg.Text != "" {
			*target += msg.Text
			m.resetFilteredCursor()
		}
	}
	return m, nil
}

// filterTarget returns the pointer to the filter string for whichever list
// is currently focused, so handleFilterKey doesn't have to branch on pane.
func (m *Model) filterTarget() *string {
	if m.focus == paneServices {
		return &m.svcFilter
	}
	return &m.siteFilter
}

func (m *Model) resetFilteredCursor() {
	if m.focus == paneServices {
		m.svcCursor = 0
		m.svcScroll = 0
		return
	}
	m.siteCursor = 0
	m.siteScroll = 0
}

// afterNav retargets everything that follows the selection: the log tail and the
// request-timing panel. Every key that moves the cursor or changes focus goes
// through here, so neither surface needs the individual handlers to know about it.
func (m *Model) afterNav() tea.Cmd {
	return tea.Batch(m.syncLogs(), m.ensureTiming(), m.ensureServiceEntities(), m.ensureDatabases())
}

// syncLogs retargets the log tail to match the currently-focused item
// whenever the log pane is open. Called after every navigation or focus
// change. Resets to the first target of the new selection; previous logCursor
// doesn't transfer since target lists differ per item.
func (m *Model) syncLogs() tea.Cmd {
	// The site Logs tab and the Services detail both show the tail without the
	// manual `l` toggle, so it follows the selection there too. When no surface
	// wants logs, stop the tail rather than keep streaming a container we've
	// navigated away from.
	if !m.showLogs && !m.logsInDetail() {
		m.logTail.Stop()
		return nil
	}
	targets := m.currentLogTargets()
	if len(targets) == 0 {
		m.logTail.Stop()
		return nil
	}
	if m.logCursor >= len(targets) {
		m.logCursor = 0
	}
	next := targets[m.logCursor]
	if next.ID == m.logTail.Source() {
		return nil
	}
	m.logCursor = 0
	return m.logTail.Start(targets[0])
}

// nextTab returns the tab `dir` steps (±1) along orderedTabs, wrapping at
// both ends so ctrl+left from Dashboard lands on Services and ctrl+right
// from Services lands on Dashboard.
func (m *Model) nextTab(dir int) topTab {
	n := len(orderedTabs)
	idx := 0
	for i, t := range orderedTabs {
		if t == m.activeTab {
			idx = i
			break
		}
	}
	idx = ((idx+dir)%n + n) % n
	return orderedTabs[idx]
}

// switchTab moves to tab t and parks focus on the pane that screen leads
// with: the sites list on the Sites tab, the services list on the Services
// tab, and the (non-list) detail surface on the Dashboard so j/k scrolls the
// grid. Closes any open picker so a half-finished version pick doesn't bleed
// across screens.
func (m *Model) switchTab(t topTab) {
	if t == m.activeTab {
		return
	}
	m.activeTab = t
	m.closePicker()
	// Settings / System / Debug are Sites-only detail surfaces; leaving the mode
	// set when moving to another tab would render that stale surface there (and
	// the S/Y/D toggles are gated to Sites, so it couldn't be cleared).
	m.detailMode = detailSite
	switch t {
	case tabServices:
		m.focus = paneServices
	case tabSites:
		m.focus = paneSites
	case tabDatabases:
		m.focus = paneDatabases
		m.detailScroll = 0
	case tabDashboard:
		m.focus = paneDetail
		m.detailScroll = 0
	}
}

// handleMouse turns mouse input into tab switches, row selections, card focus
// and scrolling. The wheel scrolls whichever dashboard card it's over; a
// left-click switches tabs, selects a list row, or (on the dashboard) jumps to
// a clicked site/service's tab or focuses a card. Every clickable region is a
// bubblezone mark laid down during render, so hit-testing is a bounds check.
func (m *Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	// While a modal overlay is open, View() returns the modal frame without
	// rescanning zones, so the registered click regions are stale from the last
	// base frame. Swallow mouse input here (mirroring handleMainKey, which routes
	// through the modal handlers before any pane action) so a stray click can't
	// switch tabs, move a cursor, or silently dismiss a half-finished picker.
	if m.modalActive() || m.quickActive {
		return m, nil
	}
	if _, ok := msg.(tea.MouseWheelMsg); ok {
		if msg.Mouse().X < m.sideWidth() {
			m.followCursor = false
			delta := 3
			if msg.Mouse().Button == tea.MouseWheelUp {
				delta = -3
			}
			m.scrollOffset(&m.sideScroll, delta)
			return m, nil
		}
		return m.handleWheel(msg)
	}
	// bubbletea v2 delivers a press as its own MouseClickMsg; only left clicks
	// drive the hit-testing below.
	if _, ok := msg.(tea.MouseClickMsg); !ok || msg.Mouse().Button != tea.MouseLeft {
		return m, nil
	}
	for _, it := range m.sideItems() {
		if it.selectable() && zone.Get("side:"+it.key).InBounds(msg) {
			m.sideFocus = true
			m.sideActivateItem(it)
			return m, m.afterNav()
		}
	}
	for _, t := range orderedTabs {
		if zone.Get("tab:" + t.label()).InBounds(msg) {
			m.switchTab(t)
			return m, m.afterNav()
		}
	}
	// The Debug lens tabs (Dumps / Queries / …) are clickable wherever the
	// Debug view is showing — the per-site Debug tab or the full window.
	if m.inDebugView() {
		for i := range debugLenses {
			if zone.Get(fmt.Sprintf("debuglens:%d", i)).InBounds(msg) {
				m.debugLens = i
				m.dumpsCursor = 0
				m.dumpsScroll = 0
				m.detailScroll = 0
				return m, nil
			}
		}
	}
	switch m.activeTab {
	case tabSites:
		for i := range m.visibleSites() {
			if zone.Get(fmt.Sprintf("site:%d", i)).InBounds(msg) {
				m.focus = paneSites
				m.siteCursor = i
				m.closePicker()
				return m, m.afterNav()
			}
		}
		// The site's branch pills and section tabs are clickable.
		if m.detailMode == detailSite {
			for i := range timingScopes(m.currentSite()) {
				if zone.Get(fmt.Sprintf("sitebranch:%d", i)).InBounds(msg) {
					return m, m.cycleSiteBranch(i - m.timingScope)
				}
			}
			if site := m.currentSite(); site != nil {
				// Zone 0 is the main, picked as no instance.
				if zone.Get("siteinstance:0").InBounds(msg) {
					return m, m.pickSiteInstance("")
				}
				for i, inst := range site.Instances {
					if zone.Get(fmt.Sprintf("siteinstance:%d", i+1)).InBounds(msg) {
						return m, m.pickSiteInstance(inst.Name)
					}
				}
			}
			tabs := availableSiteTabs(m.currentSite())
			for i := range tabs {
				if zone.Get(fmt.Sprintf("sitetab:%d", i)).InBounds(msg) {
					return m, m.selectSiteTab(i + 1)
				}
			}
		}
	case tabServices:
		for i := range m.visibleServices() {
			if zone.Get(fmt.Sprintf("svc:%d", i)).InBounds(msg) {
				m.focus = paneServices
				m.svcCursor = i
				m.svcDetailCursor = 0
				return m, m.afterNav()
			}
		}
		for i := range svcTabLabels {
			if zone.Get(fmt.Sprintf("svctab:%d", i)).InBounds(msg) {
				return m, m.selectServiceTab(i)
			}
		}
	case tabRuntimes:
		for i := range m.runtimeRows() {
			if zone.Get(fmt.Sprintf("rt:%d", i)).InBounds(msg) {
				m.focusMain()
				m.rtCursor = i
				return m, nil
			}
		}
	case tabDatabases:
		for i := range navigableDBRows(m.dbRows()) {
			if zone.Get(fmt.Sprintf("db:%d", i)).InBounds(msg) {
				m.focus = paneDatabases
				m.dbCursor = i
				return m, m.afterNav()
			}
		}
	case tabDashboard:
		for i := range m.dashAlerts() {
			if zone.Get(fmt.Sprintf("dashalert:%d", i)).InBounds(msg) {
				m.dashCursor = i
				m.focusMain()
				return m, m.dashOpen(m.dashAlerts()[i])
			}
		}
	}
	return m, nil
}

// handleWheel scrolls whichever scrollable pane the cursor is over: a
// dashboard card, the app-logs / logs panes, the detail pane, or a list. Each
// pane is a bubblezone region laid down during render; if the wheel isn't over
// any known pane it falls back to scrolling the currently focused one.
func (m *Model) handleWheel(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	up := msg.Mouse().Button == tea.MouseWheelUp
	delta := 3
	if up {
		delta = -3
	}

	// The logs pane takes priority, whether it's the full-width `l` overlay or the
	// tail standing in for the detail column.
	if (m.showLogs || m.logsInDetail()) && zone.Get("pane:logs").InBounds(msg) {
		if up {
			m.logScroll += 3
		} else if m.logScroll -= 3; m.logScroll < 0 {
			m.logScroll = 0
		}
		return m, nil
	}
	if m.activeTab == tabDashboard && zone.Get("pane:dash").InBounds(msg) {
		m.scrollOffset(&m.dashScroll, delta)
		return m, nil
	}
	if zone.Get("pane:detail").InBounds(msg) {
		m.scrollOffset(&m.detailScroll, delta)
		return m, nil
	}
	if zone.Get("pane:databases").InBounds(msg) {
		m.followCursor = false
		m.scrollOffset(&m.dbScroll, delta)
		return m, nil
	}
	if zone.Get("pane:sites").InBounds(msg) {
		m.scrollOffset(&m.siteScroll, delta)
		return m, nil
	}
	if zone.Get("pane:services").InBounds(msg) {
		m.scrollOffset(&m.svcScroll, delta)
		return m, nil
	}
	// Fallback: scroll the offset of whatever pane currently holds focus.
	switch m.focus {
	case paneSites:
		m.scrollOffset(&m.siteScroll, delta)
	case paneServices:
		m.scrollOffset(&m.svcScroll, delta)
	case paneDatabases:
		m.scrollOffset(&m.dbScroll, delta)
	case paneDetail:
		m.scrollOffset(&m.detailScroll, delta)
	}
	return m, nil
}

// scrollOffset nudges a viewport scroll offset by delta, clamping the lower
// bound; the upper bound is clamped by viewport() against the content height at
// render time. It deliberately leaves the selection cursor alone, so wheeling
// moves the view without changing what's selected.
func (m *Model) scrollOffset(off *int, delta int) {
	*off += delta
	if *off < 0 {
		*off = 0
	}
}

// selectSiteByName focuses the Sites list on the site with the given name,
// matched against the current (filtered/sorted) view so the cursor lands on
// the row the user actually sees.
func (m *Model) selectSiteByName(name string) {
	if m.focusSiteIfVisible(name) {
		return
	}
	// A leftover filter on the destination tab can hide the target (e.g. when
	// jumping in from a dashboard click). Clear it and retry so the navigation
	// lands rather than silently doing nothing.
	if m.siteFilter != "" {
		m.siteFilter = ""
		m.focusSiteIfVisible(name)
	}
}

func (m *Model) focusSiteIfVisible(name string) bool {
	for i, s := range m.visibleSites() {
		if s.Name == name {
			m.focus = paneSites
			m.siteCursor = i
			m.followCursor = true // scroll the destination list to it
			return true
		}
	}
	return false
}

// selectServiceByName focuses the Services list on the service with the given
// name, matched against the current view.
func (m *Model) selectServiceByName(name string) {
	if m.focusServiceIfVisible(name) {
		return
	}
	if m.svcFilter != "" {
		m.svcFilter = ""
		m.focusServiceIfVisible(name)
	}
}

func (m *Model) focusServiceIfVisible(name string) bool {
	for i, s := range m.visibleServices() {
		if s.Name == name {
			m.focus = paneServices
			m.svcCursor = i
			m.followCursor = true // scroll the destination list to it
			return true
		}
	}
	return false
}

// nextFocus returns the focus after moving `dir` steps (±1) through the
// list of panes that are currently visible and usable. Wide-mode order is
// sites → detail → services so tab from a selected site lands on its
// detail pane (what the user is most likely to want next) rather than
// jumping sideways to the services list. Use `v` to hide the services
// pane if you never want it in the cycle. In narrow mode tab still only
// moves between the current list pane and detail.
func (m *Model) nextFocus(dir int) focusPane {
	var panes []focusPane
	switch m.activeTab {
	case tabDashboard:
		// The dashboard grid has no list panes; focus stays on detail so
		// j/k scrolls the grid.
		return paneDetail
	case tabServices:
		panes = []focusPane{paneServices}
		if m.currentService() != nil {
			panes = append(panes, paneDetail)
		}
	case tabDatabases:
		panes = []focusPane{paneDatabases, paneDetail}
	default: // tabSites
		panes = []focusPane{paneSites}
		if m.currentSite() != nil {
			panes = append(panes, paneDetail)
		}
	}
	n := len(panes)
	if n == 0 {
		return m.focus
	}
	idx := 0
	for i, p := range panes {
		if p == m.focus {
			idx = i
			break
		}
	}
	idx = ((idx+dir)%n + n) % n
	return panes[idx]
}

func (m *Model) moveCursor(delta int) {
	// Keyboard navigation should keep the moved selection on screen; the next
	// render follows the cursor for the focused pane.
	m.followCursor = true
	switch m.focus {
	case paneSites:
		m.siteCursor = clamp(m.siteCursor+delta, 0, max(0, len(m.visibleSites())-1))
		m.closePicker()
	case paneServices:
		m.svcCursor = clamp(m.svcCursor+delta, 0, max(0, len(m.visibleServices())-1))
		m.svcDetailCursor = 0
	case paneDatabases:
		m.dbCursor = clamp(m.dbCursor+delta, 0, max(0, len(navigableDBRows(m.dbRows()))-1))
	case paneDetail:
		if m.pickerKind != kindInfo {
			m.movePickerCursor(delta)
			return
		}
		// The service detail's only selectable rows are its client tools; with
		// none to walk, the pane is a plain scroll surface like the read-only
		// site tabs.
		if m.activeTab == tabServices {
			n := m.serviceShimNavCount()
			next := clamp(m.svcDetailCursor+delta, 0, max(0, n-1))
			if n == 0 || next == m.svcDetailCursor {
				// Once the cursor sits on the last toggleable row, keep
				// scrolling: the tuning and entity sections below the client
				// tools would otherwise be unreachable from the keyboard.
				m.detailScroll = max(0, m.detailScroll+delta)
				m.followCursor = false
				return
			}
			m.svcDetailCursor = next
			return
		}
		switch m.detailMode {
		case detailSettings:
			rows := m.settingsRows()
			m.settingsRow = clamp(m.settingsRow+delta, 0, max(0, len(rows)-1))
		case detailSystem:
			nav := navigableSystemRows(m.systemRows())
			m.systemRow = clamp(m.systemRow+delta, 0, max(0, len(nav)-1))
		case detailDumps:
			visible := len(m.debugVisibleEvents(""))
			m.dumpsCursor = clamp(m.dumpsCursor+delta, 0, max(0, visible-1))
		default:
			// The Logs tab is a live tail, so it scrolls its own buffer: up walks
			// back through history, down returns toward the tail.
			if m.siteTab == tabSiteLogs {
				m.logScroll -= delta
				if m.logScroll < 0 {
					m.logScroll = 0
				}
				return
			}
			// The other non-Overview site tabs (Env / Debug / Doctor) are read-only
			// scroll surfaces; advance detailScroll directly. The cursor concept
			// only applies to Overview's toggleable rows.
			if m.siteTab != tabSiteOverview {
				m.detailScroll += delta
				if m.detailScroll < 0 {
					m.detailScroll = 0
				}
				return
			}
			if s := m.currentSite(); s != nil {
				nav := navigableRows(m.siteRows(s))
				m.detailCursor = clamp(m.detailCursor+delta, 0, max(0, len(nav)-1))
			}
		}
	}
}

func (m *Model) setCursor(pos int) {
	m.followCursor = true
	switch m.focus {
	case paneSites:
		m.siteCursor = clamp(pos, 0, max(0, len(m.visibleSites())-1))
	case paneServices:
		m.svcCursor = clamp(pos, 0, max(0, len(m.visibleServices())-1))
	case paneDatabases:
		m.dbCursor = clamp(pos, 0, max(0, len(navigableDBRows(m.dbRows()))-1))
	}
}

func (m *Model) clampCursors() {
	m.siteCursor = clamp(m.siteCursor, 0, max(0, len(m.visibleSites())-1))
	m.svcCursor = clamp(m.svcCursor, 0, max(0, len(m.visibleServices())-1))
}

// visibleSites is the view-ready sites list: m.snap.Sites with the active
// filter and sort applied. Every renderer and cursor lookup goes through
// this so filtered-out rows are invisible to navigation, not just hidden
// visually.
func (m *Model) visibleSites() []siteinfo.EnrichedSite {
	sites := filteredSortedSites(m.snap.Sites, m.siteFilter, m.siteSort, m.snap.Workspaces)
	if len(m.snap.Workspaces) == 0 {
		return sites
	}
	return orderByWorkspace(sites, siteWorkspaces(sites, m.snap.Workspaces), workspaceRanks(m.snap.Workspaces))
}

func (m *Model) visibleServices() []ServiceRow {
	return filteredSortedServices(m.snap.Services, m.svcFilter, m.svcSort)
}

func (m *Model) setStatus(s string, d time.Duration) {
	m.status = s
	m.statusExpiry = time.Now().Add(d)
}

// statusInFlight reports whether the status bar currently shows an
// in-flight verb (ends with "…") that hasn't yet expired. Used by the
// spinner-tick heartbeat to pick its cadence: fast (10Hz) while in
// flight, slow (1Hz) when idle so the TUI doesn't burn CPU on a screen
// no one is looking at.
func (m *Model) statusInFlight() bool {
	if m.status == "" {
		return false
	}
	if !m.statusExpiry.IsZero() && time.Now().After(m.statusExpiry) {
		return false
	}
	return strings.HasSuffix(strings.TrimSpace(m.status), "…")
}

func (m *Model) toggleLogs() tea.Cmd {
	if m.showLogs {
		m.logTail.Stop()
		m.showLogs = false
		m.logScroll = 0
		return nil
	}
	targets := m.currentLogTargets()
	if len(targets) == 0 {
		m.setStatus("no log source for selected item", 3*time.Second)
		return nil
	}
	m.showLogs = true
	m.logCursor = 0
	return m.logTail.Start(targets[0])
}

// cycleLogTarget steps through the available log sources for the currently
// focused item (FPM → queue → schedule → …). No-op when no surface is showing
// the tail, or the item has only one source.
func (m *Model) cycleLogTarget(delta int) tea.Cmd {
	if !m.showLogs && !m.logsInDetail() {
		return nil
	}
	targets := m.currentLogTargets()
	if len(targets) <= 1 {
		return nil
	}
	n := len(targets)
	m.logCursor = ((m.logCursor+delta)%n + n) % n
	return m.logTail.Start(targets[m.logCursor])
}

// currentLogTargets returns every log source the user can switch between for
// the focused item. Sites expose their FPM/custom container plus a target
// per running-or-defined worker (each worker is a systemd user unit tailed
// via journalctl --user). Services have just the one container.
func (m *Model) currentLogTargets() []LogTarget {
	switch m.activeTab {
	case tabSites:
		s := m.currentSite()
		if s == nil {
			return nil
		}
		return logTargetsForSite(s, m.siteWorktree(s), m.siteInstance(s))
	case tabServices:
		svc := m.currentService()
		if svc == nil {
			return nil
		}
		if svc.WorkerKind != "" {
			// Worker-backed services run as systemd user units; tail the
			// journal, matching lerd-ui's handleQueueLogs / handleHorizonLogs.
			unit := config.WorkerUnit(svc.WorkerKind, svc.WorkerSite, "")
			if svc.WorkerInstance != "" {
				unit = config.InstanceWorkerUnit(svc.WorkerKind, svc.WorkerSite, svc.WorkerInstance)
			}
			return []LogTarget{{Kind: kindJournal, ID: unit, Label: svc.WorkerKind + " · " + svc.WorkerSite}}
		}
		return []LogTarget{{Kind: kindPodman, ID: "lerd-" + svc.Name, Label: svc.Name}}
	case tabCore:
		if c, ok := coreByName(m.coreName); ok {
			return []LogTarget{c.logs}
		}
	}
	return nil
}

func logTargetsForSite(s *siteinfo.EnrichedSite, wt *siteinfo.WorktreeInfo, inst *siteinfo.InstanceInfo) []LogTarget {
	var out []LogTarget
	if s.ContainerPort > 0 {
		out = append(out, LogTarget{
			Kind:  kindPodman,
			ID:    podman.CustomContainerName(s.Name),
			Label: s.Name + " · container",
		})
	} else if s.Runtime == "frankenphp" {
		out = append(out, LogTarget{
			Kind:  kindPodman,
			ID:    podman.FrankenPHPContainerName(s.Name),
			Label: s.Name + " · frankenphp " + s.PHPVersion,
		})
	} else if s.PHPVersion != "" {
		out = append(out, LogTarget{
			Kind:  kindPodman,
			ID:    "lerd-php" + strings.ReplaceAll(s.PHPVersion, ".", "") + "-fpm",
			Label: s.Name + " · fpm " + s.PHPVersion,
		})
	}

	// A worktree journals its own workers, each the picked instance's copy
	// when it runs one; a worker the picked instance does not run has none.
	if wt != nil {
		for _, fw := range wt.FrameworkWorkers {
			if !workerShown(s, wt, inst, fw.Name) {
				continue
			}
			out = append(out, LogTarget{
				Kind:  kindJournal,
				ID:    worktreeWorkerUnit(s, wt, fw.Name, inst),
				Label: wt.Branch + " · " + cmp.Or(fw.Label, fw.Name),
			})
		}
	}

	addUnit := func(present bool, unitSuffix, label string) {
		if !present || wt != nil || !workerShown(s, nil, inst, unitSuffix) {
			return
		}
		out = append(out, LogTarget{
			Kind:  kindJournal,
			ID:    siteWorkerUnit(s, unitSuffix, inst),
			Label: s.Name + " · " + label,
		})
	}
	addUnit(s.HasQueueWorker, "queue", "queue")
	addUnit(s.HasScheduleWorker, "schedule", "schedule")
	addUnit(s.HasReverb, "reverb", "reverb")
	addUnit(s.HasHorizon, "horizon", "horizon")
	for _, fw := range s.FrameworkWorkers {
		addUnit(true, fw.Name, cmp.Or(fw.Label, fw.Name))
	}
	for _, path := range appLogPathsForSite(s) {
		out = append(out, LogTarget{
			Kind:  kindFile,
			ID:    path,
			Label: s.Name + " · " + filepath.Base(path),
		})
	}
	return out
}

// appLogPathsForSite expands the framework's log-source globs against the
// site's project directory, returning absolute paths. Mirrors the web UI's
// app-logs endpoint: for Laravel that's storage/logs/*.log, other
// frameworks get whatever they declare in their definition.
func appLogPathsForSite(s *siteinfo.EnrichedSite) []string {
	fw, ok := config.GetFrameworkForDir(s.FrameworkName, s.Path)
	if !ok || fw == nil || len(fw.Logs) == 0 {
		return nil
	}
	absProject, err := filepath.Abs(s.Path)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var paths []string
	for _, src := range fw.Logs {
		matches, err := filepath.Glob(filepath.Join(absProject, src.Path))
		if err != nil {
			continue
		}
		for _, m := range matches {
			abs, err := filepath.Abs(m)
			if err != nil || !strings.HasPrefix(abs, absProject+string(filepath.Separator)) {
				continue
			}
			if seen[abs] {
				continue
			}
			if info, err := os.Stat(abs); err != nil || info.IsDir() {
				continue
			}
			seen[abs] = true
			paths = append(paths, abs)
		}
	}
	sort.Strings(paths)
	return paths
}

func (m *Model) currentSite() *siteinfo.EnrichedSite {
	sites := m.visibleSites()
	if m.siteCursor >= 0 && m.siteCursor < len(sites) {
		return &sites[m.siteCursor]
	}
	return nil
}

func (m *Model) currentService() *ServiceRow {
	svcs := m.visibleServices()
	if m.svcCursor >= 0 && m.svcCursor < len(svcs) {
		return &svcs[m.svcCursor]
	}
	return nil
}

func (m *Model) actionStart() tea.Cmd {
	switch m.activeTab {
	case tabSites:
		if s := m.currentSite(); s != nil {
			m.setStatus("starting "+s.Name+"…", 5*time.Second)
			return runLerd(s.Path, "unpause", s.Name)
		}
	case tabServices:
		if svc := m.currentService(); svc != nil {
			if cmd := m.workerActionCmd(svc, "start"); cmd != nil {
				return cmd
			}
			m.setStatus("starting "+svc.Name+"…", 5*time.Second)
			return runLerd("", "service", "start", svc.Name)
		}
	}
	return nil
}

// workerActionCmd returns a tea.Cmd for start/stop/restart on a worker-
// backed service row. Returns nil for regular service rows so the caller
// can fall through to `lerd service <verb>`.
func (m *Model) workerActionCmd(svc *ServiceRow, verb string) tea.Cmd {
	if svc.WorkerKind == "" || svc.WorkerPath == "" {
		return nil
	}
	who := svc.WorkerSite
	if svc.WorkerInstance != "" {
		who += " (" + svc.WorkerInstance + ")"
	}
	m.setStatus(verb+"ing "+svc.WorkerKind+" worker for "+who+"…", 5*time.Second)
	if verb == "restart" {
		// Worker restart = stop + start, because `lerd queue restart` doesn't
		// exist as a CLI verb on every worker.
		return tea.Sequence(
			runLerd(svc.WorkerPath, workerVerbArgs(svc, "stop")...),
			runLerd(svc.WorkerPath, workerVerbArgs(svc, "start")...),
		)
	}
	return runLerd(svc.WorkerPath, workerVerbArgs(svc, verb)...)
}

// workerVerbArgs is the lerd command line that starts or stops a worker row.
// Only `lerd worker` takes -i, so an instance's copy always goes through it.
func workerVerbArgs(svc *ServiceRow, verb string) []string {
	if svc.WorkerInstance != "" {
		return []string{"worker", verb, svc.WorkerKind, "-i", svc.WorkerInstance}
	}
	switch svc.WorkerKind {
	case "queue", "schedule", "horizon", "reverb":
		return []string{svc.WorkerKind, verb}
	}
	return []string{"worker", verb, svc.WorkerKind}
}

func (m *Model) actionStop() tea.Cmd {
	switch m.activeTab {
	case tabSites:
		if s := m.currentSite(); s != nil {
			m.setStatus("pausing "+s.Name+"…", 5*time.Second)
			return runLerd(s.Path, "pause", s.Name)
		}
	case tabServices:
		if svc := m.currentService(); svc != nil {
			if cmd := m.workerActionCmd(svc, "stop"); cmd != nil {
				return cmd
			}
			m.setStatus("stopping "+svc.Name+"…", 5*time.Second)
			return runLerd("", "service", "stop", svc.Name)
		}
	}
	return nil
}

func (m *Model) actionRestart() tea.Cmd {
	switch m.activeTab {
	case tabSites:
		if s := m.currentSite(); s != nil {
			m.setStatus("restarting "+s.Name+"…", 5*time.Second)
			return runLerd(s.Path, "restart", s.Name)
		}
	case tabServices:
		if svc := m.currentService(); svc != nil {
			if cmd := m.workerActionCmd(svc, "restart"); cmd != nil {
				return cmd
			}
			m.setStatus("restarting "+svc.Name+"…", 5*time.Second)
			return runLerd("", "service", "restart", svc.Name)
		}
	}
	return nil
}

// actionShell opens an interactive shell inside the container that backs
// whatever's currently focused: FPM / custom container for a site, the
// service's own container for a service. Setting the working dir to the
// site's project path means PHP tools (composer, artisan) run as if the
// user had cd'd into the project first.
func (m *Model) actionShell() tea.Cmd {
	switch m.activeTab {
	case tabSites:
		s := m.currentSite()
		if s == nil {
			return nil
		}
		if inst := m.siteInstance(s); inst != nil {
			return runInstanceShell(m.sitePath(s), inst.Name)
		}
		container := containerForSite(s)
		if container == "" {
			m.setStatus("no container to shell into for "+s.Name, 3*time.Second)
			return nil
		}
		if running, _ := podman.ContainerRunning(container); !running {
			m.setStatus(container+" is not running — start the site first", 4*time.Second)
			return nil
		}
		return runShellIn(container, s.Path)
	case tabServices:
		svc := m.currentService()
		if svc == nil {
			return nil
		}
		if svc.WorkerKind != "" {
			// Worker rows have no container of their own — they run inside
			// the owning site's FPM container. Find that site and shell in
			// there, which is what the user wants when they hit t on e.g.
			// queue-astrolov.
			site := m.siteByName(svc.WorkerSite)
			if site == nil {
				m.setStatus("owner site "+svc.WorkerSite+" not loaded", 3*time.Second)
				return nil
			}
			if svc.WorkerInstance != "" {
				return runInstanceShell(site.Path, svc.WorkerInstance)
			}
			container := containerForSite(site)
			if container == "" {
				m.setStatus("no container for "+svc.WorkerSite, 3*time.Second)
				return nil
			}
			if running, _ := podman.ContainerRunning(container); !running {
				m.setStatus(container+" is not running", 4*time.Second)
				return nil
			}
			return runShellIn(container, site.Path)
		}
		container := "lerd-" + svc.Name
		if running, _ := podman.ContainerRunning(container); !running {
			if svc.State != stateSuspended {
				m.setStatus(container+" is not running", 4*time.Second)
				return nil
			}
			// A sleeping service wakes for the shell, as it does for its dashboard.
			m.setStatus("waking "+svc.Name+"…", 30*time.Second)
			name := svc.Name
			return tea.Sequence(func() tea.Msg {
				if err := tuiWakeService(name); err != nil {
					return ActionResult{Summary: "wake " + name, Err: err}
				}
				return nil
			}, runShellIn(container, ""))
		}
		return runShellIn(container, "")
	}
	return nil
}

// siteByName returns the enriched site in the current snapshot with the
// given name, or nil. Used by worker-service rows that need to reach back
// to their owning site's container and path.
func (m *Model) siteByName(name string) *siteinfo.EnrichedSite {
	for i := range m.snap.Sites {
		if m.snap.Sites[i].Name == name {
			return &m.snap.Sites[i]
		}
	}
	return nil
}

func (m *Model) actionPauseToggle() tea.Cmd {
	if m.activeTab != tabSites {
		return nil
	}
	s := m.currentSite()
	if s == nil {
		return nil
	}
	if s.Paused {
		m.setStatus("resuming "+s.Name+"…", 5*time.Second)
		return runLerd(s.Path, "unpause", s.Name)
	}
	m.setStatus("pausing "+s.Name+"…", 5*time.Second)
	return runLerd(s.Path, "pause", s.Name)
}

// Run starts the bubbletea program with the shared podman cache warmed up.
// Called from cli.NewTuiCmd so the wiring lives next to the rest of the
// command registry.
func Run(version string) error {
	podman.Cache.Start(context.Background())
	zone.NewGlobal()
	m := NewModel(version)
	p := tea.NewProgram(m)

	// Wire the cache's change callback into the program so an external
	// state change (CLI mutation in another process, container crash,
	// systemctl outside lerd) shows up at the next 15s cache poll instead
	// of waiting up to 2s+15s. Cleared on exit so the package-level Cache
	// doesn't keep holding a reference to a dead program.
	podman.Cache.SetOnChange(func() {
		p.Send(refreshMsg{})
	})
	defer podman.Cache.SetOnChange(nil)

	// Background goroutine streams dumps from lerd-ui into the program. If
	// the daemon isn't running, runDumpsListener reconnects with backoff;
	// the TUI keeps working without any dumps until lerd-ui comes back.
	dumpsCtx, cancelDumps := context.WithCancel(context.Background())
	defer cancelDumps()
	go runDumpsListener(dumpsCtx, p)

	// Background goroutine polls container resource stats for the dashboard
	// pane. The poll TTL matches lerd-ui's server-side cache so users see
	// the same numbers across both surfaces.
	statsCtx, cancelStats := context.WithCancel(context.Background())
	defer cancelStats()
	go runStatsPoller(statsCtx, p)
	go runVMMemoryPoller(statsCtx, p)

	_, err := p.Run()
	return err
}

func formatAction(r ActionResult) string {
	if r.Err != nil {
		detail := r.Detail
		if detail == "" {
			detail = r.Err.Error()
		}
		detail = firstLine(detail)
		return fmt.Sprintf("✖ %s: %s", r.Summary, detail)
	}
	return "✓ " + r.Summary
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ensure lipgloss is referenced so keeping it as a named import above doesn't
// trip the linter if the render code moves around.
var _ = lipgloss.NewStyle

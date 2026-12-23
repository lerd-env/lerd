package ui

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	_ "embed"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/geodro/lerd/internal/activityping"
	"github.com/geodro/lerd/internal/applog"
	"github.com/geodro/lerd/internal/cfgedit"
	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dashboard"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/envfile"
	"github.com/geodro/lerd/internal/eventbus"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/grouping"
	"github.com/geodro/lerd/internal/lanip"
	"github.com/geodro/lerd/internal/nativephp"
	lerdNode "github.com/geodro/lerd/internal/node"
	phpPkg "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/phpsets"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/profiler"
	"github.com/geodro/lerd/internal/reqstats"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/services"
	"github.com/geodro/lerd/internal/shims"
	"github.com/geodro/lerd/internal/sitedoctor"
	"github.com/geodro/lerd/internal/siteinfo"
	"github.com/geodro/lerd/internal/siteops"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
	"github.com/geodro/lerd/internal/tools"
	lerdUpdate "github.com/geodro/lerd/internal/update"
	"github.com/geodro/lerd/internal/version"
	"github.com/geodro/lerd/internal/webserver"
	"github.com/geodro/lerd/internal/workerheal"
	"github.com/geodro/lerd/internal/xdebugops"
)

//go:embed icons/icon.svg
var iconSVG []byte

//go:embed icons/icon-dark.svg
var iconDarkSVG []byte

//go:embed icons/favicon.svg
var faviconSVG []byte

//go:embed icons/icon-maskable.svg
var iconMaskableSVG []byte

//go:embed icons/icon-192.png
var icon192PNG []byte

//go:embed icons/icon-512.png
var icon512PNG []byte

//go:embed icons/icon-maskable-192.png
var iconMaskable192PNG []byte

//go:embed icons/icon-maskable-512.png
var iconMaskable512PNG []byte

//go:embed sw.js
var swJS []byte

//go:embed offline.html
var offlineHTML []byte

// listenAddr is the TCP address lerd-ui binds to. It listens on 0.0.0.0:7073
// so browsers can hit it directly and LAN clients (gated by the remote-control
// middleware) can reach it when lan:expose is on. The gate — not the bind
// address — is the security boundary.
//
// lerd-ui ALSO listens on a unix socket at config.UISocketPath() for the
// lerd.localhost nginx vhost. Bind-mounting a socket into lerd-nginx is more
// reliable than reaching the host over TCP via host.containers.internal,
// which depends on netavark / pasta / rootless routing wiring up 169.254.1.2
// (something that differs across podman versions and breaks silently).
const listenAddr = "0.0.0.0:7073"

// ctxKeyUnixSocket marks HTTP requests that arrived over the unix socket
// listener. These are treated as loopback by isLoopbackRequest since only
// processes with filesystem access to the socket can connect.
type ctxKeyUnixSocket struct{}

// Start starts the HTTP server on listenAddr.
func Start(currentVersion string) error {
	// Every unit lifecycle change (from CLI, MCP, HTTP handlers, or the
	// file watcher) funnels through podman.StartUnit/StopUnit/RestartUnit.
	// Hook into that choke point so any mutation — regardless of which
	// surface triggered it — invalidates the systemctl unit cache and
	// pushes a fresh snapshot to every connected browser. The bus debounces,
	// so bursty mutations (e.g. restarting a set of workers) still collapse
	// into one broadcast.
	// Start the container state cache. One background goroutine polls
	// podman ps every N seconds; all hot paths (buildStatus, siteinfo,
	// IsActive) read from the cache instead of spawning per-container
	// podman inspect subprocesses.
	podman.Cache.Start(context.Background())
	// Container state arrives as events; the poll below becomes a slow resync
	// while the stream is up, and takes over again whenever it is not.
	podman.Cache.WatchEvents(context.Background())

	// Follow the desktop theme where there is one. The error is the ordinary
	// answer on a machine with no desktop to read, so it is dropped rather than
	// logged.
	d := config.CurrentDesktop()
	if d.WatchDir != "" {
		_ = watchDir(context.Background(), d.WatchDir, d.WatchNames, 300*time.Millisecond, broker.broadcastThemeList)
	}
	if d.PollFile != "" {
		pollFile(context.Background(), d.PollFile, 2*time.Second, broker.broadcastThemeList)
	}
	// Noctalia renders its file once the shell is up, often after lerd-ui
	// started at login, so a registered template is watched either way.
	if dir, names := config.NoctaliaWatch(); dir != "" {
		_ = watchDir(context.Background(), dir, names, 300*time.Millisecond, broker.broadcastThemeList)
	}
	// Theme files and their stylesheets repaint every open dashboard as they are saved.
	_ = os.MkdirAll(config.ThemesDir(), 0755)
	_ = watchDir(context.Background(), config.ThemesDir(), nil, 300*time.Millisecond, broker.broadcastThemeList)

	// Restart any LAN share proxies that were active before this process started.
	go cli.RestoreLANShareProxies()
	go cli.RestorePublicShareProxies()

	// A public tunnel must not outlive the process that owns it. Stop them on
	// the way out, and kill anything a previous run was killed too hard to
	// clean up itself.
	cli.ReapOrphanTunnels()
	// A tunnel container is invisible to the pid-based reap: conmon is
	// reparented out of the client's tree, so a killed lerd-ui leaves it
	// running and there is no pid left to recognise it by.
	go cli.ReapOrphanNgrokContainers()
	cleanUpOnShutdown()

	// Single coalescer for the two event sources that need to refresh the
	// container cache and broadcast a snapshot: in-process mutations
	// (AfterUnitChange) and CLI/MCP notifications (/api/internal/notify).
	// systemd's DBus subscription is deliberately not one of them: it wakes on
	// every unit property change on the bus, which costs more at idle than the
	// polling it would replace. A burst of state
	// transitions (e.g. a unit cycling activating→active during start) used to
	// spawn one podman ps subprocess per transition; the coalescer collapses
	// them into one poll + one publish per ~250ms quiet period.
	//
	// When no UI tab is open we don't fork podman ps — runSnapshotInvalidator
	// also skips the rebuild for the same reason, and the periodic cache poll
	// (60s while idle) catches container state on its own. An incoming WS
	// connection forces a fresh PollNow before sending the initial snapshot.
	publisher := newPollPublisher(250*time.Millisecond, func() {
		if visibleClients.Load() > 0 {
			podman.Cache.PollNow()
		}
		siteinfo.InvalidateUnitCache()
		eventbus.Default.Publish(eventbus.KindSites)
		eventbus.Default.Publish(eventbus.KindServices)
		eventbus.Default.Publish(eventbus.KindStatus)
	})

	podman.AfterUnitChange = func(unit string) {
		updates.dropFor(unit)
		publisher.trigger()
	}
	tools.OnStampWritten = func() {
		updates.dropFor("")
		publisher.trigger()
	}

	// External state changes (container crash, systemctl outside lerd-ui,
	// timer firings) are caught by the periodic podman cache poll instead
	// of a DBus PropertiesChanged subscription. The subscription used to
	// burn ~50% of one core because go-systemd's dispatch goroutine fetches
	// unit properties on every signal, and active containers emit a steady
	// stream of property updates (CPU accounting, exec status, restart
	// counters). Polling at 15s when a UI tab is focused / 60s otherwise
	// trades off-up-to-15s latency for an order-of-magnitude CPU saving.
	podman.Cache.SetOnChange(publisher.trigger)
	podman.SetOnBackgroundRead(func(unit string) {
		updates.dropFor(unit)
		publishStatus()
	})
	go watchUpdates()
	go watchPluginProcesses(10*time.Second, func() { eventbus.Default.Publish(eventbus.KindServices) })

	// Drop the cache to idle cadence whenever the desktop session is idle
	// or locked, so a focused tab on an unattended laptop still saves
	// battery. Recomputes on every transition.
	startIdleWatcher(context.Background())

	// A single goroutine subscribes to the eventbus and invalidates the
	// relevant snapshot on every mutation. The /api/ws handler broadcasts
	// the freshly rebuilt bytes to every connected browser.
	go runSnapshotInvalidator()

	// Loopback receiver for the PHP debug bridge. Bound unconditionally
	// because the listener is essentially free and lets the dashboard
	// pick up dumps the moment `lerd dump on` runs without a UI restart.
	startDumpsServer()
	openNotifyHistory()
	go runStatsHistory()

	// systemd transitions a worker to "failed" without telling lerd-ui (e.g.
	// after start-limit-hit on a crash loop). The health watcher closes
	// that gap by polling the cached detector on a slow tick and publishing
	// KindSites only when the unhealthy set actually changes.
	go runWorkerHealthWatcher()
	go runExternalDBWatcher()

	// WatchDNS lives in the lerd-watcher process; its eventbus publishes
	// don't cross over here. This in-process probe surfaces DNS transitions
	// (notably lerd-dns coming up after a boot where the dashboard opened
	// before resolver was ready) to live WebSocket clients.
	go runDNSStatusWatcher()

	mux := http.NewServeMux()

	// Gated inside the handler (marker file plus loopback), so a daemon
	// without profiling turned on answers as if the route did not exist.
	mux.HandleFunc("/debug/pprof/", handlePprof)

	mux.HandleFunc("/api/status", withCORS(handleStatus))
	mux.HandleFunc("/api/sites", withCORS(handleSites))
	mux.HandleFunc("/api/services", withCORS(handleServices))
	mux.HandleFunc("/api/ws", handleWS)
	mux.HandleFunc("/api/lsp/php", handleLSPPhp)
	mux.HandleFunc("/api/webhooks/mailpit", handleMailpitWebhook)
	mux.HandleFunc("/api/push/vapid-public-key", withCORS(handlePushVAPIDPublicKey))
	mux.HandleFunc("/api/push/subscribe", withCORS(handlePushSubscribe))
	mux.HandleFunc("/api/push/unsubscribe", withCORS(handlePushUnsubscribe))
	mux.HandleFunc("/api/push/devices", withCORS(handlePushDevices))
	mux.HandleFunc("/api/push/test", withCORS(handlePushTest))
	mux.HandleFunc("/api/notifications", withCORS(handleNotificationHistory))
	mux.HandleFunc("/api/notifications/read", withCORS(handleNotificationRead))
	mux.HandleFunc("/api/notifications/clear", withCORS(handleNotificationClear))
	mux.HandleFunc("/api/notifications/target", withCORS(handleNotifyTarget))
	mux.HandleFunc("/api/notifications/kinds", withCORS(handleNotifyKinds))
	mux.HandleFunc("/api/notifications/plugin", handlePluginMessage)
	mux.HandleFunc("/api/plugin-processes", handlePluginProcesses)
	mux.HandleFunc("/api/plugin-processes/", handlePluginProcesses)
	mux.HandleFunc("/api/lan-qr/", withCORS(handleLANQR))
	mux.HandleFunc("/api/public-qr/", withCORS(handlePublicQR))
	mux.HandleFunc("/api/share-tools", withCORS(handleShareTools))
	mux.HandleFunc("/api/tools/", withCORS(publishAfter(handleTools, eventbus.KindStatus)))
	mux.HandleFunc("/api/tunnel-qr/", withCORS(handleTunnelQR))
	mux.HandleFunc("/api/dashboard-qr", withCORS(handleDashboardQR))
	mux.HandleFunc("/api/plugins", withCORS(handlePluginsList))
	mux.HandleFunc("/api/plugin-revocations", withCORS(handlePluginRevocations))
	mux.HandleFunc("/api/plugins/", withCORS(handlePluginAPI))
	mux.HandleFunc("/plugins/", withCORS(handlePluginUI))
	mux.HandleFunc("/api/plugin-files/", withCORS(handlePluginFile))
	mux.HandleFunc("/api/plugin-manager", withCORS(handlePluginManager))
	mux.HandleFunc("/api/plugin-manager/", withCORS(handlePluginManager))
	mux.HandleFunc("/api/page-plugins", withCORS(publishAfter(handlePagePlugins, eventbus.KindSites)))
	mux.HandleFunc("/api/plugin-suggestions", withCORS(handlePluginSuggestions))

	// Cross-process notifier for CLI/MCP. It requires dashboard-control
	// authority. PollNow runs in a goroutine so the handler returns under the
	// CLI's 500 ms POST timeout while the next WebSocket broadcast refreshes.
	mux.HandleFunc("/api/internal/notify", func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRequest(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// The CLI names the unit it changed, or none for a change it cannot pin
		// to one (a tool update), which drops every cached update answer.
		updates.dropFor(r.URL.Query().Get("unit"))
		publisher.trigger()
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("/api/internal/streaming-on", func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRequest(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		broker.broadcastStreamingOn()
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("/api/image-estimate", withCORS(handleImageEstimate))
	mux.HandleFunc("/api/services/external", withCORS(publishAfter(handleExternalDB, eventbus.KindServices)))
	mux.HandleFunc("/api/services/external/test", withCORS(handleExternalDB))
	mux.HandleFunc("/api/services/external/update", withCORS(publishAfter(handleExternalDB, eventbus.KindServices)))
	mux.HandleFunc("/api/services/presets", withCORS(handleServicePresets))
	mux.HandleFunc("/api/services/icons", withCORS(handleServiceIcons))
	mux.HandleFunc("/api/frameworks/marks", withCORS(handleFrameworkMarks))
	mux.HandleFunc("/api/workers/marks", withCORS(handleWorkerMarks))
	mux.HandleFunc("/api/frameworks/catalogue", withCORS(handleFrameworkCatalogue))
	mux.HandleFunc("/api/runtimes", withCORS(handleRuntimes))
	mux.HandleFunc("/api/runtimes/check", withCORS(handleRuntimesCheck))
	mux.HandleFunc("/api/runtimes/install", withCORS(publishAfter(handleRuntimeInstall, eventbus.KindStatus)))
	mux.HandleFunc("/api/runtimes/remove", withCORS(publishAfter(handleRuntimeRemove, eventbus.KindStatus)))
	mux.HandleFunc("/api/runtimes/default", withCORS(publishAfter(handleRuntimeDefault, eventbus.KindStatus)))
	mux.HandleFunc("/api/runtimes/site-version", withCORS(publishAfter(handleSiteRuntimeVersion, eventbus.KindSites)))
	mux.HandleFunc("/api/project/questions", withCORS(handleProjectQuestions))
	mux.HandleFunc("/api/project/setup-steps", withCORS(handleProjectSetupSteps))
	mux.HandleFunc("/api/services/presets/", withCORS(publishAfter(handleServicePresetInstall, eventbus.KindServices, eventbus.KindStatus)))
	mux.HandleFunc("/api/services/", withCORS(publishAfter(handleServiceAction, eventbus.KindServices, eventbus.KindStatus, eventbus.KindSites)))
	mux.HandleFunc("/api/internal/snapshot-run", handleInternalSnapshotNotify)
	mux.HandleFunc("/api/internal/plugin-failed", handleInternalPluginFailed)
	notifyPluginFailures()
	watchPluginUpdates()
	watchPluginSchedules()
	mux.HandleFunc("/api/auto-snapshot", withCORS(handleAutoSnapshot))
	mux.HandleFunc("/api/auto-snapshot/", withCORS(handleAutoSnapshotSite))
	mux.HandleFunc("/api/databases", withCORS(handleDatabases))
	mux.HandleFunc("/api/snapshots", withCORS(handleSnapshots))
	mux.HandleFunc("/api/databases/", withCORS(handleDatabaseAction))
	mux.HandleFunc("/api/entities/", withCORS(handleEntities))
	mux.HandleFunc("/api/version", withCORS(func(w http.ResponseWriter, r *http.Request) {
		handleVersion(w, r, currentVersion)
	}))
	mux.HandleFunc("/api/nginx/", withCORS(handleNginxRoutes))
	mux.HandleFunc("/api/php-versions", withCORS(handlePHPVersions))
	mux.HandleFunc("/api/php-installable", withCORS(handlePHPInstallable))
	mux.HandleFunc("/api/php-versions/check-updates", withCORS(publishAfter(handlePHPCheckUpdates, eventbus.KindStatus)))
	mux.HandleFunc("/api/php-versions/install", withCORS(publishAfter(handlePHPInstall, eventbus.KindStatus, eventbus.KindSites)))
	mux.HandleFunc("/api/php-versions/", withCORS(publishAfter(handlePHPVersionAction, eventbus.KindStatus, eventbus.KindSites)))
	mux.HandleFunc("/api/node-versions", withCORS(handleNodeVersions))
	mux.HandleFunc("/api/node-versions/status", withCORS(handleNodeVersionStatuses))
	mux.HandleFunc("/api/node-versions/available", withCORS(handleNodeReleaseMajors))
	mux.HandleFunc("/api/node-versions/check", withCORS(handleNodeVersionCheck))
	mux.HandleFunc("/api/node-versions/install", withCORS(publishAfter(handleInstallNodeVersion, eventbus.KindStatus)))
	mux.HandleFunc("/api/node-versions/", withCORS(publishAfter(handleNodeVersionAction, eventbus.KindStatus, eventbus.KindSites)))
	mux.HandleFunc("/api/node/manage", withCORS(publishAfter(handleNodeManage, eventbus.KindStatus, eventbus.KindSites)))
	mux.HandleFunc("/api/node/unmanage", withCORS(publishAfter(handleNodeUnmanage, eventbus.KindStatus, eventbus.KindSites)))
	mux.HandleFunc("/api/node/set-manager", withCORS(publishAfter(handleNodeSetManager, eventbus.KindStatus, eventbus.KindSites)))
	mux.HandleFunc("/api/sites/reorder", withCORS(publishAfter(handleSiteReorder, eventbus.KindSites)))
	mux.HandleFunc("/api/sites/worktree-options", withCORS(handleSiteWorktreeOptions))
	mux.HandleFunc("/api/sites/git-status", withCORS(handleSiteGitStatus))
	mux.HandleFunc("/api/sites/git-diff", withCORS(handleSiteGitDiff))
	mux.HandleFunc("/api/sites/git-commit", withCORS(publishAfter(handleSiteGitCommit, eventbus.KindSites)))
	mux.HandleFunc("/api/sites/worktree-add", withCORS(publishAfter(handleSiteWorktreeAdd, eventbus.KindSites)))
	mux.HandleFunc("/api/sites/branch-plan", withCORS(handleSiteBranchPlan))
	mux.HandleFunc("/api/sites/branch-switch", withCORS(publishAfter(handleSiteBranchSwitch, eventbus.KindSites)))
	mux.HandleFunc("/api/sites/pull-plan", withCORS(handleSitePullPlan))
	mux.HandleFunc("/api/sites/pull", withCORS(publishAfter(handleSitePull, eventbus.KindSites)))
	mux.HandleFunc("/api/sites/pull-undo", withCORS(publishAfter(handleSitePullUndo, eventbus.KindSites)))
	mux.HandleFunc("/api/browse", withCORS(handleBrowse))
	mux.HandleFunc("/api/runs", withCORS(publishAfter(handleRuns, eventbus.KindSites)))
	mux.HandleFunc("/api/runs/", withCORS(handleRunStream))
	mux.HandleFunc("/api/workspaces", withCORS(publishAfter(handleWorkspaces, eventbus.KindStatus, eventbus.KindSites)))
	mux.HandleFunc("/api/workspaces/", withCORS(publishAfter(handleWorkspaceRoutes, eventbus.KindStatus, eventbus.KindSites)))
	mux.HandleFunc("/api/sites/", withCORS(publishAfter(handleSiteAction, eventbus.KindSites, eventbus.KindServices)))
	mux.HandleFunc("/api/logs/terminal", withCORS(handleLogTerminal))
	mux.HandleFunc("/api/logs/", withCORS(handleLogs))
	mux.HandleFunc("/api/dumps", withCORS(handleDumpsList))
	mux.HandleFunc("/api/queries/analyze", withCORS(handleQueriesAnalyze))
	mux.HandleFunc("/api/queries/route-timing", withCORS(handleRouteTiming))
	mux.HandleFunc("/api/queries/optimize", withCORS(handleOptimize))
	mux.HandleFunc("/api/dumps/stream", withCORS(handleDumpsStream))
	mux.HandleFunc("/api/dumps/counts", withCORS(handleDumpsCounts))
	mux.HandleFunc("/api/dumps/groups", withCORS(handleDumpsGroups))
	mux.HandleFunc("/api/dumps/groups/rows", withCORS(handleDumpsGroupRows))
	mux.HandleFunc("/api/dumps/facets", withCORS(handleDumpsFacets))
	mux.HandleFunc("/api/dumps/event", withCORS(handleDumpsEvent))
	mux.HandleFunc("/api/dumps/status", withCORS(handleDumpsStatus))
	mux.HandleFunc("/api/dumps/clear", withCORS(handleDumpsClear))
	mux.HandleFunc("/api/dumps/toggle", withCORS(publishAfter(handleDumpsToggle, eventbus.KindDumpsStatus)))
	mux.HandleFunc("/api/dumps/passthrough", withCORS(publishAfter(handleDumpsPassthrough, eventbus.KindDumpsStatus)))
	mux.HandleFunc("/api/dumps/buffer", withCORS(publishAfter(handleDumpsBuffer, eventbus.KindDumpsStatus)))
	mux.HandleFunc("/api/dumps/notify-changed", withCORS(handleDumpsNotifyChanged))
	mux.HandleFunc("/api/devtools/status", withCORS(handleDevtoolsStatus))
	mux.HandleFunc("/api/devtools/workers", withCORS(publishAfter(handleDevtoolsWorkers, eventbus.KindDevtoolsStatus)))
	mux.HandleFunc("/api/devtools/tests", withCORS(publishAfter(handleDevtoolsTests, eventbus.KindDevtoolsStatus)))
	mux.HandleFunc("/api/open-editor", withCORS(handleOpenEditor))
	mux.HandleFunc("/api/editors", withCORS(handleEditors))
	mux.HandleFunc("/api/open-folder", withCORS(handleOpenFolder))
	mux.HandleFunc("/api/profiler/toggle", withCORS(publishAfter(handleProfilerToggle, eventbus.KindProfilerStatus)))
	mux.HandleFunc("/api/profiler/status", withCORS(handleProfilerStatus))
	mux.HandleFunc("/api/profiler/captures", withCORS(handleProfilerCaptures))
	mux.HandleFunc("/api/profiler/report", withCORS(handleProfilerReport))
	mux.HandleFunc("/api/profiler/clear", withCORS(handleProfilerClear))
	mux.HandleFunc("/api/browser-logs/sites/", withCORS(handleBrowserLogsSite))
	mux.HandleFunc("/api/browser-logs/presets", withCORS(handleBrowserLogsPresets))
	mux.HandleFunc("/_spx/", handleSpxProxy)
	mux.HandleFunc("/_svc/", handleDashProxy)
	mux.HandleFunc(vhostClaimPath, handleVhostClaim)
	mux.HandleFunc("/api/dashboard/keepalive", withCORS(handleDashboardKeepAlive))
	mux.HandleFunc("/api/queue/", withCORS(handleUnitLogStream))
	mux.HandleFunc("/api/horizon/", withCORS(handleUnitLogStream))
	mux.HandleFunc("/api/stripe/", withCORS(handleUnitLogStream))
	mux.HandleFunc("/api/schedule/", withCORS(handleUnitLogStream))
	mux.HandleFunc("/api/reverb/", withCORS(handleUnitLogStream))
	mux.HandleFunc("/api/worker/", withCORS(handleUnitLogStream))
	mux.HandleFunc("/api/app-logs/", withCORS(handleAppLogs))
	mux.HandleFunc("/api/watcher/logs", withCORS(handleUnitLogStream))
	mux.HandleFunc("/api/watcher/start", withCORS(handleWatcherStart))
	mux.HandleFunc("/api/settings", withCORS(handleSettings))
	mux.HandleFunc("/api/settings/autostart", withCORS(handleSettingsAutostart))
	mux.HandleFunc("/api/settings/tray", withCORS(handleSettingsTray))
	mux.HandleFunc("/api/settings/start-on-open", withCORS(handleSettingsStartOnOpen))
	mux.HandleFunc("/api/settings/mcp", withCORS(handleSettingsMCP))
	mux.HandleFunc("/api/settings/worker-mode", withCORS(handleSettingsWorkerMode))
	mux.HandleFunc("/api/settings/php-runtime", withCORS(handleSettingsPHPRuntime))
	mux.HandleFunc("/api/settings/container-runtime", withCORS(publishAfter(handleSettingsContainerRuntime, eventbus.KindServices, eventbus.KindStatus)))
	mux.HandleFunc("/api/settings/php-ondemand", withCORS(handleSettingsPHPOnDemand))
	mux.HandleFunc("/api/settings/idle-suspend", withCORS(publishAfter(handleSettingsIdleSuspend, eventbus.KindSites)))
	mux.HandleFunc("/api/settings/dns-upstream", withCORS(handleSettingsDNSUpstream))
	mux.HandleFunc("/api/settings/theme", withCORS(handleSettingsTheme))
	mux.HandleFunc("/api/settings/setup", withCORS(handleSettingsSetup))
	mux.HandleFunc("/api/settings/streaming", withCORS(publishAfter(handleSettingsStreaming, eventbus.KindStatus, eventbus.KindSites, eventbus.KindServices)))
	mux.HandleFunc("/api/settings/streaming-enabled", withCORS(publishAfter(handleSettingsStreamingEnabled, eventbus.KindStatus, eventbus.KindSites, eventbus.KindServices)))
	mux.HandleFunc("/api/settings/beta-updates", withCORS(handleSettingsBetaUpdates))
	mux.HandleFunc("/api/settings/worktree-sibling", withCORS(handleSettingsWorktreeSibling))
	mux.HandleFunc("/api/settings/machine-auto-stop", withCORS(publishAfter(handleSettingsMachineAutoStop, eventbus.KindStatus)))
	mux.HandleFunc("/api/themes", withCORS(handleThemes))
	mux.HandleFunc("/api/theme.css", withCORS(handleUserCSS))
	mux.HandleFunc("/api/themes/", withCORS(handleThemeItem))
	mux.HandleFunc("/api/workers/health", withCORS(handleWorkersHealth))
	mux.HandleFunc("/api/workers/heal", withCORS(handleWorkersHeal))
	mux.HandleFunc("/api/workers/stop", withCORS(handleWorkersStop))
	mux.HandleFunc("/api/stats", withCORS(handleStats))
	mux.HandleFunc("/api/stats/history", withCORS(handleStatsHistory))
	mux.HandleFunc("/api/disk", withCORS(handleDisk))
	mux.HandleFunc("/api/disk/podman-vm", withCORS(handleDiskPodmanVM))
	mux.HandleFunc("/api/xdebug/", withCORS(publishAfter(handleXdebugAction, eventbus.KindStatus)))
	mux.HandleFunc("/api/lerd/start", withCORS(handleLerdStart))
	mux.HandleFunc("/api/idle/services-suggestion", withCORS(handleIdleServicesSuggestion))
	mux.HandleFunc("/api/machine/memory", withCORS(handleMachineMemory))
	mux.HandleFunc("/api/machine/size", withCORS(handleMachineSize))
	mux.HandleFunc("/api/lerd/stop", withCORS(handleLerdStop))
	mux.HandleFunc("/api/lerd/quit", withCORS(handleLerdQuit))
	mux.HandleFunc("/api/lerd/update-terminal", withCORS(handleLerdUpdateTerminal))
	// The desktop app raises lerd's notifications where lerd has no emitter of
	// its own: inside WSL and on macOS. Only the Windows one draws lerd's tray.
	mux.HandleFunc("/api/desktop/ws", handleDesktopWS)
	if platform.Current.WindowsSide {
		mux.HandleFunc("/api/tray", withCORS(handleTray))
		mux.HandleFunc("/api/tray/action", withCORS(publishAfter(handleTrayAction, eventbus.KindStatus, eventbus.KindServices, eventbus.KindSites)))
	}
	mux.HandleFunc("/api/remote-control", withCORS(handleRemoteControl))
	mux.HandleFunc("/api/access-mode", withCORS(handleAccessMode))
	mux.HandleFunc("/api/lan/status", withCORS(handleLANStatus))
	mux.HandleFunc("/api/remote-setup/generate", withCORS(handleRemoteSetupGenerate))
	mux.HandleFunc("/api/remote-setup", handleRemoteSetup) // intentional: no CORS, no withCORS, served as plain script
	mux.HandleFunc("/docs/index.json", withCORS(handleDocsIndex))
	mux.HandleFunc("/docs/search", withCORS(handleDocsSearch))
	mux.HandleFunc("/docs/page/", withCORS(handleDocsPage))
	mux.HandleFunc("/docs/", handleDocsAsset)
	mux.HandleFunc("/manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json")
		base := "http://" + r.Host
		// The dashboard appends its theme's tones so an install picks up the
		// colours in use rather than the brand default. The browser reads these
		// once at install, which is why they arrive on the URL rather than being
		// looked up: the choice lives in the browser, not on this side.
		theme := manifestColor(r.URL.Query().Get("theme_color"), "#161616")
		background := manifestColor(r.URL.Query().Get("background_color"), "#0d0d0d")
		w.Write([]byte(`{"name":"Lerd","short_name":"Lerd","description":"Local Laravel development environment","start_url":"` + base + `/","display":"standalone","background_color":"` + background + `","theme_color":"` + theme + `","protocol_handlers":[{"protocol":"web+lerd","url":"` + base + `/?lerd=%s"}],"icons":[{"src":"` + base + `/icons/icon-192.png","sizes":"192x192","type":"image/png","purpose":"any"},{"src":"` + base + `/icons/icon-512.png","sizes":"512x512","type":"image/png","purpose":"any"},{"src":"` + base + `/icons/icon-maskable-192.png","sizes":"192x192","type":"image/png","purpose":"maskable"},{"src":"` + base + `/icons/icon-maskable-512.png","sizes":"512x512","type":"image/png","purpose":"maskable"},{"src":"` + base + `/icons/icon.svg","sizes":"any","type":"image/svg+xml","purpose":"any"}]}`)) //nolint:errcheck
	})
	mux.HandleFunc("/icons/icon.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Write(iconSVG) //nolint:errcheck
	})
	mux.HandleFunc("/icons/icon-dark.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Write(iconDarkSVG) //nolint:errcheck
	})
	mux.HandleFunc("/icons/favicon.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Write(faviconSVG) //nolint:errcheck
	})
	mux.HandleFunc("/icons/icon-maskable.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Write(iconMaskableSVG) //nolint:errcheck
	})
	mux.HandleFunc("/icons/icon-192.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(icon192PNG) //nolint:errcheck
	})
	mux.HandleFunc("/icons/icon-512.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(icon512PNG) //nolint:errcheck
	})
	mux.HandleFunc("/icons/icon-maskable-192.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(iconMaskable192PNG) //nolint:errcheck
	})
	mux.HandleFunc("/icons/icon-maskable-512.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(iconMaskable512PNG) //nolint:errcheck
	})
	swHash := sha256.Sum256(swJS)
	swVersion := version.Version + "-" + version.Commit + "-" + hex.EncodeToString(swHash[:6])
	swBody := bytes.ReplaceAll(swJS, []byte("{{LERD_VERSION}}"), []byte(swVersion))
	mux.HandleFunc("/sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Service-Worker-Allowed", "/")
		w.Write(swBody) //nolint:errcheck
	})
	mux.HandleFunc("/offline.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(offlineHTML) //nolint:errcheck
	})
	mux.Handle("/", serveSvelte())

	handler := withWakeHold(withBuildPage(withVhostClaim(withBrowserLogs(withPluginPages(withDashboardMounts(withRemoteControlGate(mux)))))))

	// Unix socket listener for the lerd.localhost nginx vhost. Linux only:
	// on macOS, lerd-nginx runs inside the podman-machine VM and unix
	// sockets don't traverse virtio-fs as functional sockets, so the
	// vhost falls back to TCP via host.containers.internal there.
	// Errors are non-fatal — direct http://localhost:7073 access still
	// works even if the socket can't be created.
	if !platform.Current.UsesMachineVM {
		if err := os.MkdirAll(config.RunDir(), 0755); err != nil {
			fmt.Printf("[WARN] creating %s: %v — lerd.localhost vhost will not work\n", config.RunDir(), err)
		} else {
			sockPath := config.UISocketPath()
			_ = os.Remove(sockPath)
			unixLn, err := net.Listen("unix", sockPath)
			if err != nil {
				fmt.Printf("[WARN] binding %s: %v — lerd.localhost vhost will not work\n", sockPath, err)
			} else {
				if err := os.Chmod(sockPath, 0660); err != nil {
					fmt.Printf("[WARN] chmod %s: %v\n", sockPath, err)
				}
				unixSrv := &http.Server{
					Handler: handler,
					ConnContext: func(ctx context.Context, _ net.Conn) context.Context {
						return context.WithValue(ctx, ctxKeyUnixSocket{}, true)
					},
				}
				go func() {
					fmt.Printf("Lerd UI listening on unix:%s\n", sockPath)
					if err := unixSrv.Serve(unixLn); err != nil && err != http.ErrServerClosed {
						fmt.Printf("[WARN] unix socket server exited: %v\n", err)
					}
				}()
			}
		}
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", listenAddr, err)
	}
	fmt.Printf("Lerd UI listening on http://%s\n", listenAddr)
	// Notify systemd we're ready only after the listener is accepting, so
	// Type=notify units make systemctl start block until the UI can serve.
	lerdSystemd.NotifyReady()
	return http.Serve(ln, handler)
}

// siteURLPort is the port a site's address names, 0 when it is the scheme's own.
func siteURLPort(secured bool) int {
	port := config.PublicPort(secured)
	if (secured && port == 443) || (!secured && port == 80) {
		return 0
	}
	return port
}

// isDashboardOrigin reports whether origin is one the dashboard is served on:
// its vhost on nginx's ports, or lerd-ui's own port on loopback.
func isDashboardOrigin(origin string) bool {
	switch origin {
	case "":
		return false
	case "http://localhost:7073", dashboard.DirectURL:
		return true
	}
	return origin == dashboard.VhostURL() || origin == config.SiteURL(dashboard.Host, true)
}

// isOwnPausedPage reports whether a resume comes from the paused page of the site
// it names, which may read that one answer to know when to reload.
func isOwnPausedPage(r *http.Request, origin string) bool {
	rest, inSites := strings.CutPrefix(r.URL.Path, "/api/sites/")
	domain, isUnpause := strings.CutSuffix(rest, "/unpause")
	if !inSites || !isUnpause || r.Method != http.MethodPost || strings.Contains(domain, "/") {
		return false
	}
	return origin == config.SiteURL(domain, true) || origin == config.SiteURL(domain, false)
}

func withCORS(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if isDashboardOrigin(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, "+csrfHeader)
		} else if isOwnPausedPage(r, origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h(w, r)
	}
}

// terminalCmd is a terminal emulator binary and the args that open it at a dir.
type terminalCmd struct {
	bin  string
	args []string
}

// terminalDirCandidates returns the ordered emulator candidates for opening a
// new terminal at dir. $TERMINAL leads, then a fixed fallback list.
func terminalDirCandidates(dir string) []terminalCmd {
	candidates := []terminalCmd{}

	if t := os.Getenv("TERMINAL"); t != "" {
		candidates = append(candidates, namedTerminal(t, dir))
	}

	// A terminal the user picked in the desktop's settings outranks one that
	// merely happens to be on PATH, so it goes ahead of the list.
	candidates = append(candidates, osDefaultDirTerminal(dir)...)
	candidates = append(candidates, knownTerminals(dir)...)
	return append(candidates, osFallbackDirTerminals(dir)...)
}

// namedTerminal builds the invocation for a terminal named by the user or the
// desktop. Its own flags are used when lerd knows them, since the generic
// `-e sh -c` form several emulators do not accept: kitty and ghostty take the
// program directly, and a chosen kitty would otherwise fail and fall through to
// whatever happened to be next on PATH.
func namedTerminal(name, dir string) terminalCmd {
	for _, t := range knownTerminals(dir) {
		if t.bin == filepath.Base(name) {
			return terminalCmd{name, t.args}
		}
	}
	return terminalCmd{name, []string{"-e", "sh", "-c", `cd "$0" && exec "$SHELL"`, dir}}
}

// knownTerminals is the fallback list, and the source of the flags namedTerminal
// reuses when the chosen terminal is one of them.
func knownTerminals(dir string) []terminalCmd {
	return []terminalCmd{
		terminalCmd{"kitty", []string{"--directory", dir}},
		terminalCmd{"foot", []string{"--working-directory", dir}},
		terminalCmd{"alacritty", []string{"--working-directory", dir}},
		terminalCmd{"wezterm", []string{"start", "--cwd", dir}},
		terminalCmd{"ghostty", []string{"--working-directory=" + dir}},
		// ptyxis is single-instance: --working-directory is honoured only
		// alongside --new-window/--tab/-x, so a bare launch lands in $HOME.
		terminalCmd{"ptyxis", []string{"--new-window", "--working-directory", dir}},
		terminalCmd{"konsole", []string{"--separate", "--workdir", dir}},
		terminalCmd{"gnome-terminal", []string{"--working-directory", dir}},
		terminalCmd{"xfce4-terminal", []string{"--working-directory", dir}},
		terminalCmd{"tilix", []string{"--working-directory", dir}},
		terminalCmd{"terminator", []string{"--working-directory", dir}},
		terminalCmd{"xterm", []string{"-e", "sh", "-c", `cd "$0" && exec "$SHELL"`, dir}},
	}
}

// openTerminalAt opens the user's preferred terminal emulator in dir.
// It checks $TERMINAL first, then falls back to a list of common emulators.
func openTerminalAt(dir string) error {
	for _, t := range terminalDirCandidates(dir) {
		bin, err := exec.LookPath(t.bin)
		if err != nil {
			continue
		}
		cmd := exec.Command(bin, t.args...)
		cmd.Dir = dir
		cmd.Env = terminalBaseEnv()
		if err := cmd.Start(); err != nil {
			return err
		}
		// Reap the child so we don't leave a zombie behind for every click.
		go func() { _ = cmd.Wait() }()
		return nil
	}
	return fmt.Errorf("no terminal emulator found; set $TERMINAL or install kitty, foot, alacritty, wezterm, ghostty, ptyxis, konsole, or gnome-terminal")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}

// writeJSONRevalidated is writeJSON for what rarely changes between loads: the
// browser keeps its copy and asks whether it still holds, and gets an empty 304
// when it does rather than the whole body again.
func writeJSONRevalidated(w http.ResponseWriter, r *http.Request, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256(b)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v) //nolint:errcheck
	return string(b)
}

// StatusResponse is the response for GET /api/status.
type StatusResponse struct {
	DNS               DNSStatus    `json:"dns"`
	Nginx             ServiceCheck `json:"nginx"`
	PHPFPMs           []PHPStatus  `json:"php_fpms"`
	PHPDefault        string       `json:"php_default"`
	NodeDefault       string       `json:"node_default"`
	NodeManagedByLerd bool         `json:"node_managed_by_lerd"`
	// NodeManager is the active Node version manager lerd drives: "mise", "fnm"
	// or "nvm".
	NodeManager string `json:"node_manager"`
	// NvmAvailable is true when a user-installed nvm is present (nvm.sh found),
	// so the dashboard can disable the nvm switch rather than error on click.
	NvmAvailable bool `json:"nvm_available"`
	// FnmAvailable is true on an install that still has the retired fnm, the
	// only kind the dashboard offers it to.
	FnmAvailable bool `json:"fnm_available"`
	// BunAvailable is true when a bun binary is installed on the host;
	// BunVersion carries its version for an at-a-glance reference.
	// UsingSystemBun is true when lerd isn't managing Node and there's no system
	// Node, so bun is what actually runs JS host workers (Vite, installs).
	BunAvailable   bool   `json:"bun_available"`
	BunVersion     string `json:"bun_version"`
	UsingSystemBun bool   `json:"using_system_bun"`
	WatcherRunning bool   `json:"watcher_running"`
	// Stopped is true after a `lerd stop` from any surface until the next start,
	// so an open dashboard leaves the stack down instead of auto-starting it.
	Stopped bool `json:"stopped"`
	// FrankenPHPVersions are the PHP versions dunglas/frankenphp publishes an
	// image for, so the UI can limit a FrankenPHP site's version dropdown to
	// the ones it can actually run (intersected client-side with installed).
	FrankenPHPVersions []string `json:"frankenphp_php_versions"`
	// PrereleasePHPVersions are the supported versions upstream has not released
	// yet, so every picker can label them rather than offering a beta as an
	// ordinary choice.
	PrereleasePHPVersions []string `json:"prerelease_php_versions"`
	// Home is the user's home directory, so the UI can shorten displayed paths
	// under it to a leading ~ without shipping the absolute path in the label.
	Home string `json:"home"`
	// Workspaces are the configured workspace names in display order, empty
	// ones included, so the sidebar can render a section the user just created.
	Workspaces []string `json:"workspaces"`
	// StreamingEnabled shows the streaming controls at all; StreamingMode is
	// on while private workspaces and their sites are hidden.
	StreamingEnabled bool `json:"streaming_enabled"`
	StreamingMode    bool `json:"streaming_mode"`
	// PrivateWorkspaces are the listed workspaces streaming mode would hide.
	PrivateWorkspaces []string `json:"private_workspaces"`
	// Instance identifies this lerd-ui process. An open dashboard reloads when
	// it changes, so a restarted server never leaves a stale page behind.
	Instance string `json:"instance"`
	// Tools reports the managed host binaries (composer, mise, fnm) against
	// their pinned versions; fnm is omitted unless it drives Node, where its
	// absence is deliberate.
	Tools []tools.ToolStatus `json:"tools"`
	// MachineStoppedByChoice is true while auto-stop keeps the Podman Machine
	// down, so the dashboard offers nothing that would need it.
	MachineStoppedByChoice bool `json:"machine_stopped_by_choice"`
}

// serverInstance identifies this lerd-ui process for the lifetime of the run.
var serverInstance = strconv.FormatInt(time.Now().UnixNano(), 36)

type DNSStatus struct {
	OK      bool   `json:"ok"`
	Status  string `json:"status"` // ok | degraded | down
	VPN     bool   `json:"vpn"`    // a VPN tunnel is up; degraded is then expected
	Enabled bool   `json:"enabled"`
	TLD     string `json:"tld"`
}

type ServiceCheck struct {
	Running bool `json:"running"`
	// UpdateAvailable is true when lerd-nginx runs an older image than its tag
	// now serves. Read from caches, never from the network.
	UpdateAvailable bool `json:"update_available,omitempty"`
}

type PHPStatus struct {
	Version       string   `json:"version"`
	Patch         string   `json:"patch,omitempty"`
	Running       bool     `json:"running"`
	XdebugEnabled bool     `json:"xdebug_enabled"`
	XdebugMode    string   `json:"xdebug_mode,omitempty"`
	Ports         []string `json:"ports,omitempty"`
	// UpdateAvailable is true when the prebuilt base this version's image was
	// built from has been republished since, so a rebuild picks up whatever
	// upstream shipped. Read from the digest cache, never from the network.
	UpdateAvailable bool `json:"update_available,omitempty"`
}

func handleStatus(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(snapshots.Status())
}

func buildStatus() StatusResponse {
	cfg, _ := config.LoadGlobal()
	tld := dns.ConfiguredTLD()
	dnsEnabled := true
	if cfg != nil {
		dnsEnabled = cfg.DNS.Enabled
	}

	dnsStatus := dns.CheckStatus(tld)
	nginxRunning := webserver.Up()
	watcherRunning := services.Mgr.IsActive("lerd-watcher")

	versions, _ := phpPkg.InstalledForRuntime()
	// Never nil: the UI reads php_fpms as a list, and a nil slice encodes as null.
	phpStatuses := []PHPStatus{}
	native := nativeRuntimeActive()
	for _, v := range versions {
		short := strings.ReplaceAll(v, ".", "")
		running := phpVersionRunning(v, native,
			func(string) bool { return podman.Cache.Running("lerd-php" + short + "-fpm") },
			nativeListenerRunning)
		xdebugMode := ""
		var ports []string
		if cfg != nil {
			xdebugMode = cfg.GetXdebugMode(v)
			ports = cfg.PHP.FPMPorts[v]
		}
		st := phpState(v, native)
		patch, updateAvailable := st.Patch, st.Update
		phpStatuses = append(phpStatuses, PHPStatus{Version: v, Patch: patch, Running: running, XdebugEnabled: xdebugMode != "", XdebugMode: xdebugMode, Ports: ports, UpdateAvailable: updateAvailable})
	}

	phpDefault := ""
	nodeDefault := ""
	nodeManager := "mise"
	if cfg != nil {
		phpDefault = cfg.PHP.DefaultVersion
		nodeDefault = cfg.Node.DefaultVersion
		nodeManager = cfg.NodeManager()
	}
	nodeManagedByLerd := lerdNode.Managed()
	bunAvailable := lerdNode.BunPath() != ""
	bunVersion := ""
	if bunAvailable {
		bunVersion = lerdNode.BunVersion()
	}
	usingSystemBun := bunAvailable && !nodeManagedByLerd && !lerdNode.SystemNodeAvailable()
	toolStatuses := []tools.ToolStatus{}
	for _, s := range cachedToolStatus(nodeManager) {
		toolStatuses = append(toolStatuses, s)
	}
	homeDir, _ := os.UserHomeDir()
	workspaces := cfg.VisibleWorkspaceNames()
	if workspaces == nil {
		workspaces = []string{}
	}
	return StatusResponse{
		DNS:                   DNSStatus{OK: dnsStatus == dns.StatusOK, Status: string(dnsStatus), VPN: dns.VPNActive(), Enabled: dnsEnabled, TLD: tld},
		Nginx:                 ServiceCheck{Running: nginxRunning, UpdateAvailable: nginxRunning && !webserver.OnHost() && cachedUpdate(updates, podman.WebServerUnit, podman.NginxUpdateAvailable)},
		PHPFPMs:               phpStatuses,
		PHPDefault:            phpDefault,
		NodeDefault:           nodeDefault,
		NodeManagedByLerd:     nodeManagedByLerd,
		NodeManager:           nodeManager,
		NvmAvailable:          lerdNode.ManagerByName("nvm").Available(),
		FnmAvailable:          lerdNode.ManagerByName("fnm").Available(),
		BunAvailable:          bunAvailable,
		BunVersion:            bunVersion,
		UsingSystemBun:        usingSystemBun,
		WatcherRunning:        watcherRunning,
		Stopped:               config.IsStopped(),
		FrankenPHPVersions:    config.FrankenPHPVersions(),
		PrereleasePHPVersions: config.PrereleasePHPVersions,
		Home:                  homeDir,
		Workspaces:            workspaces,
		StreamingEnabled:      cfg != nil && cfg.UI.StreamingEnabled,
		StreamingMode:         cfg.Streaming(),
		PrivateWorkspaces:     privateWorkspaceNames(cfg),
		Instance:              serverInstance,
		Tools:                 toolStatuses,
		// Config and unit files only, no VM query, so it costs a status tick nothing.
		MachineStoppedByChoice: machineStoppedByChoiceFn(),
	}
}

func buildStatusJSON() ([]byte, error) { return []byte(mustJSON(buildStatus())), nil }

// WorktreeResponse is embedded in SiteResponse for each git worktree.
// PHP/NodeVersion are the effective values; *Override flags signal whether
// the worktree's .lerd.yaml set them explicitly or it's inherited.
type WorktreeResponse struct {
	Branch              string `json:"branch"`
	GitBranch           string `json:"git_branch,omitempty"`
	Domain              string `json:"domain"`
	Path                string `json:"path"`
	PHPVersion          string `json:"php_version,omitempty"`
	PHPMin              string `json:"php_min,omitempty"`
	PHPMax              string `json:"php_max,omitempty"`
	NodeVersion         string `json:"node_version,omitempty"`
	PHPVersionOverride  bool   `json:"php_version_override,omitempty"`
	NodeVersionOverride bool   `json:"node_version_override,omitempty"`
	FrameworkVersion    string `json:"framework_version,omitempty"`
	FrameworkLabel      string `json:"framework_label,omitempty"`
	DBIsolated          bool   `json:"db_isolated,omitempty"`
	HasDatabase         bool   `json:"has_database,omitempty"`
	DBDatabase          string `json:"db_database,omitempty"`
	LANPort             int    `json:"lan_port,omitempty"`
	LANShareURL         string `json:"lan_share_url,omitempty"`
	// PublicShared reports the site's public (reverse-proxy) share is running;
	// PublicShareURL is the "<site>.<base>" it is reached at.
	PublicShared     bool           `json:"public_shared,omitempty"`
	PublicShareURL   string         `json:"public_share_url,omitempty"`
	TunnelURL        string         `json:"tunnel_url,omitempty"`
	TunnelTool       string         `json:"tunnel_tool,omitempty"`
	TunnelExternal   bool           `json:"tunnel_external,omitempty"`
	FrameworkWorkers []WorkerStatus `json:"framework_workers,omitempty"`
	// InstanceWorkers is each instance's copy of the workers the worktree runs
	// per instance, keyed by instance.
	InstanceWorkers map[string][]WorkerStatus `json:"instance_workers,omitempty"`
	// UnitSlug is the checkout folder as worker unit names spell it, for the
	// log routes that name a worktree's unit.
	UnitSlug string `json:"unit_slug,omitempty"`
	// InstancesLeftOut says the worktree serves none of the site's instances.
	InstancesLeftOut bool `json:"instances_left_out,omitempty"`
	// Idle-suspend state for the worktree, which idles on its own timer.
	LastActive           int64    `json:"last_active,omitempty"`
	Idle                 bool     `json:"idle,omitempty"`
	IdleSuspendedWorkers []string `json:"idle_suspended_workers,omitempty"`
	// IdleFreed is what those workers held when they went to sleep.
	IdleFreed *config.IdleFreedTotal `json:"idle_freed,omitempty"`
}

// WorkerStatus represents a single framework worker and its running state.
type WorkerStatus struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Running bool   `json:"running"`
	Failing bool   `json:"failing,omitempty"`
	// Unreachable: the unit is active but its server isn't accepting connections.
	// Distinct from Failing (systemd failed) so the row shows its own state.
	Unreachable bool `json:"unreachable,omitempty"`
}

// siteWorkerDef finds a worker in the site's framework, or in the project's
// custom_workers when it has none, as on a custom container site.
func siteWorkerDef(framework, path, name string) (config.FrameworkWorker, bool) {
	if fw, ok := config.GetFrameworkForDir(framework, path); ok {
		w, ok := fw.Workers[name]
		return w, ok
	}
	proj, err := config.LoadProjectConfig(path)
	if err != nil || proj == nil {
		return config.FrameworkWorker{}, false
	}
	w, ok := proj.CustomWorkers[name]
	// It is the project's, so a host: true command still asks for approval.
	w.ProjectOrigin = true
	return w, ok
}

// CustomWorkerDef is what the dashboard edits of a project's own worker.
type CustomWorkerDef struct {
	Label   string `json:"label,omitempty"`
	Command string `json:"command"`
}

func customWorkerDefs(sitePath string) map[string]CustomWorkerDef {
	proj, err := config.LoadProjectConfig(sitePath)
	if err != nil || proj == nil || len(proj.CustomWorkers) == 0 {
		return nil
	}
	out := make(map[string]CustomWorkerDef, len(proj.CustomWorkers))
	for name, w := range proj.CustomWorkers {
		// The dashboard edits only what .lerd.yaml owns and what has no other
		// gear: a tunable worker's gear opens its options.
		if siteinfo.HasOwnControl(name) || w.TuneCommand != "" || config.LocalOwnsCustomWorker(sitePath, name) {
			continue
		}
		out[name] = CustomWorkerDef{Label: w.Label, Command: w.Command}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// workerStatuses maps siteinfo's worker states to their JSON form.
func workerStatuses(workers []siteinfo.WorkerInfo) []WorkerStatus {
	var out []WorkerStatus
	for _, w := range workers {
		out = append(out, WorkerStatus{Name: w.Name, Label: w.Label, Running: w.Running, Failing: w.Failing, Unreachable: w.Unreachable})
	}
	return out
}

// InstanceResponse is one instance of a site: where it answers, its database,
// and its own copies of the site's workers.
type InstanceResponse struct {
	Name   string `json:"name"`
	Domain string `json:"domain"`
	// Domains is every domain it answers on, sent when there is more than one.
	Domains  []string       `json:"domains,omitempty"`
	Database string         `json:"database,omitempty"`
	Workers  []WorkerStatus `json:"workers,omitempty"`
}

// ShareResponse is how one instance is reachable from outside this machine.
type ShareResponse struct {
	LANPort        int    `json:"lan_port,omitempty"`
	LANShareURL    string `json:"lan_share_url,omitempty"`
	PublicShared   bool   `json:"public_shared,omitempty"`
	PublicShareURL string `json:"public_share_url,omitempty"`
	TunnelURL      string `json:"tunnel_url,omitempty"`
	TunnelTool     string `json:"tunnel_tool,omitempty"`
	TunnelExternal bool   `json:"tunnel_external,omitempty"`
}

// instanceShares is the share state of each instance, on the main checkout and
// in every worktree that serves them.
func instanceShares(e siteinfo.EnrichedSite, publicBase string) map[string]ShareResponse {
	if len(e.Instances) == 0 {
		return nil
	}
	branches := []string{""}
	for _, wt := range e.Worktrees {
		if !wt.InstancesLeftOut {
			branches = append(branches, wt.Branch)
		}
	}
	out := map[string]ShareResponse{}
	for _, branch := range branches {
		for _, inst := range e.Instances {
			key := config.CheckoutKey(branch, inst.Name)
			tunnel, _ := cli.TunnelStatus(e.Name, key)
			share := ShareResponse{
				LANPort:        e.InstanceLANPorts[key],
				PublicShared:   cli.PublicShareWorktreeRunning(e.Name, key),
				PublicShareURL: cli.PublicCheckoutURL(e.Name, key, inst.Domain, publicBase),
				TunnelURL:      tunnel.URL,
				TunnelTool:     tunnel.Tool,
				TunnelExternal: tunnel.External,
			}
			if share.LANPort != 0 {
				share.LANShareURL = cli.LANShareURL(share.LANPort)
			}
			out[key] = share
		}
	}
	return out
}

// ConflictingDomain describes a domain declared in .lerd.yaml that wasn't
// registered for the site because another site on this machine already owns
// it. Surfaced to the UI so the domain modal can render a warning icon next
// to the entry with the owning site name.
type ConflictingDomain struct {
	Domain  string `json:"domain"`
	OwnedBy string `json:"owned_by"`
}

// SiteResponse is the response for GET /api/sites.
type SiteResponse struct {
	Name               string              `json:"name"`
	AppName            string              `json:"app_name,omitempty"`
	Domain             string              `json:"domain"`
	Domains            []string            `json:"domains"`
	ConflictingDomains []ConflictingDomain `json:"conflicting_domains,omitempty"`
	Path               string              `json:"path"`
	PHPVersion         string              `json:"php_version"`
	// PHPMin/PHPMax are the framework's supported PHP range. The dashboard
	// disables out-of-range versions in the picker. Empty when there is no
	// framework or its version was guessed (clamped), so nothing is disabled.
	PHPMin             string         `json:"php_min,omitempty"`
	PHPMax             string         `json:"php_max,omitempty"`
	UsesPHP            bool           `json:"uses_php"`
	NodeVersion        string         `json:"node_version"`
	JSRuntime          string         `json:"js_runtime,omitempty"`
	TLS                bool           `json:"tls"`
	URLPort            int            `json:"url_port,omitempty"` // the port in the site's address when nginx is off 80 and 443
	Framework          string         `json:"framework"`
	FPMRunning         bool           `json:"fpm_running"`
	IsLaravel          bool           `json:"is_laravel"`
	FrameworkLabel     string         `json:"framework_label"`
	FrameworkVersion   string         `json:"framework_version,omitempty"`
	QueueRunning       bool           `json:"queue_running"`
	QueueFailing       bool           `json:"queue_failing,omitempty"`
	StripeRunning      bool           `json:"stripe_running"`
	StripeSecretSet    bool           `json:"stripe_secret_set"`
	StripeWebhookPath  string         `json:"stripe_webhook_path,omitempty"`
	StripeSecretEnvKey string         `json:"stripe_secret_env_key,omitempty"`
	StripeProjectName  string         `json:"stripe_project_name,omitempty"`
	StripeThinEvents   []string       `json:"stripe_thin_events,omitempty"`
	StripeThinPath     string         `json:"stripe_thin_path,omitempty"`
	ScheduleRunning    bool           `json:"schedule_running"`
	ScheduleFailing    bool           `json:"schedule_failing,omitempty"`
	ReverbRunning      bool           `json:"reverb_running"`
	ReverbFailing      bool           `json:"reverb_failing,omitempty"`
	HasReverb          bool           `json:"has_reverb"`
	HasHorizon         bool           `json:"has_horizon"`
	HorizonRunning     bool           `json:"horizon_running"`
	HorizonFailing     bool           `json:"horizon_failing,omitempty"`
	HorizonReload      bool           `json:"horizon_reload,omitempty"`       // horizon runs via horizon:listen (auto-reload)
	HorizonReloadReady bool           `json:"horizon_reload_ready,omitempty"` // chokidar present, so auto-reload can be enabled without installing it
	OctaneReload       bool           `json:"octane_reload,omitempty"`        // FrankenPHP worker serves via octane:frankenphp --watch (auto-reload)
	OctaneReloadReady  bool           `json:"octane_reload_ready,omitempty"`  // FrankenPHP worker mode + chokidar present, so auto-reload can be enabled
	HasQueueWorker     bool           `json:"has_queue_worker"`
	HasScheduleWorker  bool           `json:"has_schedule_worker"`
	FrameworkWorkers   []WorkerStatus `json:"framework_workers,omitempty"`
	// PluginProcesses are the plugin processes run for the site, read only.
	PluginProcesses []WorkerStatus `json:"plugin_processes,omitempty"`
	// WorkerOptions maps a worker name to the values its framework definition
	// lets a project change, so the dashboard can offer the same knobs the
	// `lerd <worker>:start` flags expose. Only tunable workers appear.
	WorkerOptions map[string][]config.WorkerTuneOption `json:"worker_options,omitempty"`
	// CustomWorkers are the workers the project added in .lerd.yaml, which the
	// dashboard can edit and remove; framework workers are not in it.
	CustomWorkers map[string]CustomWorkerDef `json:"custom_workers,omitempty"`
	HasAppLogs    bool                       `json:"has_app_logs"`
	HasFavicon    bool                       `json:"has_favicon"`
	HasEnv        bool                       `json:"has_env"`
	Paused        bool                       `json:"paused"`
	// Pinned excludes the site from idle-suspend (kept always-warm).
	Pinned bool `json:"pinned,omitempty"`
	// HiddenWhileStreaming marks a site hidden through its workspace or group
	// main, so the dashboard can hide it the instant streaming turns on
	// and not report its disappearance as an unlink.
	HiddenWhileStreaming bool `json:"hidden_while_streaming,omitempty"`
	// LastActive is the unix-seconds time the site last saw a request, from the
	// idle-suspend activity feed. Zero (omitted) means no activity recorded yet
	// this lerd-ui session.
	LastActive int64 `json:"last_active,omitempty"`
	// LastRequestAt (unix milliseconds) and RequestCount are the site's traffic
	// over the request store's retention window, worktrees included, filtered to
	// the requests the app actually served. The sites list orders by them.
	LastRequestAt int64 `json:"last_request_at,omitempty"`
	RequestCount  int   `json:"request_count,omitempty"`
	// IdleSuspended is true when the idle engine has gracefully stopped this
	// site's workers (a subset of Idle: only sites that had workers to stop).
	IdleSuspended bool `json:"idle_suspended,omitempty"`
	// Idle is true when the site has gone past the idle timeout (and isn't
	// paused), whether or not it had any workers to suspend. Drives the
	// dashboard sleep (Zz) indicator, which marks every idle site.
	Idle bool `json:"idle,omitempty"`
	// IdleSuspendedWorkers names the workers the engine stopped while idle, so
	// the dashboard can still show their (dimmed) dots — a sleeping site keeps
	// its worker dots rather than losing them when the units stop.
	IdleSuspendedWorkers []string           `json:"idle_suspended_workers,omitempty"`
	Branch               string             `json:"branch"`
	Worktrees            []WorktreeResponse `json:"worktrees"`
	Instances            []InstanceResponse `json:"instances,omitempty"`
	// IdleFreed is what the idle-suspended workers held when they went to sleep.
	IdleFreed *config.IdleFreedTotal `json:"idle_freed,omitempty"`
	// InstanceShares is how each instance is shared, by its config.CheckoutKey,
	// in the fields the site and a worktree carry for themselves.
	InstanceShares map[string]ShareResponse `json:"instance_shares,omitempty"`
	// Services lists the service names this site uses, sourced from the
	// project's .lerd.yaml. Used by the dashboard to render service badges
	// on the site detail panel.
	Services []string `json:"services,omitempty"`
	// OverviewCards are the plugins whose card the Overview shows, sent with
	// the site so a switch made anywhere reaches an Overview already open.
	OverviewCards []string `json:"overview_cards,omitempty"`
	// HiddenTabs are the plugins whose tab the site hides, sent the same way.
	HiddenTabs []string `json:"hidden_tabs,omitempty"`
	// HasDatabase drops the tabs of plugins that show only on sites with one.
	HasDatabase bool `json:"has_database,omitempty"`
	// HasServerDatabase says a server holds the main's database, so a new
	// instance can start on a copy of it.
	HasServerDatabase bool `json:"has_server_database,omitempty"`
	// Databases are the server databases the site points at, for plugins.
	Databases []siteDatabase `json:"databases,omitempty"`
	// DeclaredServices are the Services listed in .lerd.yaml, which the site
	// overview offers to remove.
	DeclaredServices []string `json:"declared_services,omitempty"`
	// SuggestedServices are presets the site's packages suggest that it does
	// not use yet and the user has not dismissed.
	SuggestedServices []config.ServiceSuggestion `json:"suggested_services,omitempty"`
	// DBDatabase is the site's DB_DATABASE, so the overview's database card can
	// open the admin tool straight to this site's database.
	DBDatabase string `json:"db_database,omitempty"`
	// ExternalDB names the external database service the site chose.
	ExternalDB           string `json:"external_db,omitempty"`
	LANPort              int    `json:"lan_port,omitempty"`
	LANShareURL          string `json:"lan_share_url,omitempty"`
	PublicShared         bool   `json:"public_shared,omitempty"`
	PublicShareURL       string `json:"public_share_url,omitempty"`
	TunnelURL            string `json:"tunnel_url,omitempty"`
	TunnelTool           string `json:"tunnel_tool,omitempty"`
	TunnelExternal       bool   `json:"tunnel_external,omitempty"`
	CustomContainer      bool   `json:"custom_container,omitempty"`
	ContainerPort        int    `json:"container_port,omitempty"`
	ContainerImage       string `json:"container_image,omitempty"`
	ContainerBuildFailed bool   `json:"container_build_failed,omitempty"`
	Runtime              string `json:"runtime,omitempty"`
	// PHPLogUnit is the unit the site's PHP log tab streams. Under the native
	// runtime that is the host listener's launchd log, not a container.
	PHPLogUnit       string `json:"php_log_unit,omitempty"`
	RuntimeWorker    bool   `json:"runtime_worker,omitempty"`
	HostProxy        bool   `json:"host_proxy,omitempty"`
	HostPort         int    `json:"host_port,omitempty"`
	HostHasDevServer bool   `json:"host_has_dev_server,omitempty"`
	// DoctorApplicable is false when no doctor check can apply (a host-proxy
	// Python/Ruby/Go site with no framework and no composer/package manifest), so
	// the dashboard hides the button rather than opening an empty modal. Not
	// omitempty: the dashboard keys on the explicit false to hide.
	DoctorApplicable bool `json:"doctor_applicable"`
	// CanProfile is false when SPX cannot profile the site's requests (no PHP,
	// or PHP served by something other than FPM), so the dashboard's timing
	// panel offers no profile action. Not omitempty: the dashboard keys on the
	// explicit false.
	CanProfile bool `json:"can_profile"`
	// Grouping — Group is the group key (main site's name); GroupSubdomain is the
	// label a secondary occupies; GroupMainDomain is the group main's base domain.
	// MultiTenant flags a main whose project declares env_overrides (wildcard
	// tenant subdomains) so the UI can warn that a secondary carves out a label.
	Group           string `json:"group,omitempty"`
	GroupSubdomain  string `json:"group_subdomain,omitempty"`
	GroupMainDomain string `json:"group_main_domain,omitempty"`
	GroupSharedDB   bool   `json:"group_shared_db,omitempty"`
	MultiTenant     bool   `json:"multi_tenant,omitempty"`
	// Project names the project whose root .lerd.yaml sets the site's group,
	// so the group controls point there instead of editing it.
	Project string `json:"project,omitempty"`
	// Workspace is the display-only grouping the site belongs to, if any. A
	// group secondary reports its main's workspace so a group renders whole.
	Workspace string `json:"workspace,omitempty"`
}

func handleSites(w http.ResponseWriter, _ *http.Request) {
	// A nil snapshot means the registry could not be read and there is nothing
	// cached to fall back on. Saying so beats writing a zero-byte body the
	// dashboard would render as "you have no sites".
	body := snapshots.Sites()
	if body == nil {
		http.Error(w, "sites are temporarily unavailable, the registry could not be read", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func buildSitesJSON() ([]byte, error) {
	sites, err := buildSites()
	if err != nil {
		return nil, err
	}
	return []byte(mustJSON(sites)), nil
}

func buildSites() ([]SiteResponse, error) {
	enriched, err := siteinfo.LoadAll(siteinfo.EnrichUI)
	if err != nil {
		return nil, fmt.Errorf("loading sites: %w", err)
	}
	_ = siteinfo.PersistVersionChanges(enriched)
	cli.RefreshTunnelStates()

	// Resolve the global idle policy once so each site can report whether it is
	// currently idle (drives the dashboard sleep indicator).
	idleCfg, _ := config.LoadGlobal()
	publicBase := cli.PublicBaseDomain()
	idleOn := idleCfg != nil && idleCfg.IdleSuspend.Enabled
	idleTimeout := config.DefaultIdleSuspendTimeout
	if idleCfg != nil {
		idleTimeout = idleCfg.IdleSuspendTimeout()
	}
	idleNow := time.Now()
	// Last-active times live in the lerd-watcher process and are persisted to a
	// file we read once per snapshot; suspended state comes from the site config.
	idleActivity := loadIdleActivity()
	// Traffic per site key, read once per snapshot, so the sites list can order by
	// what has actually been used rather than by log-file mtime.
	siteUsage := loadSiteUsage()
	// Read once rather than per site: it is an install-wide setting.
	nativeRuntime := nativeRuntimeActive()

	// Per-site list of workers the engine suspended, so the dashboard can keep
	// showing their dots dimmed instead of dropping them.
	suspendedWorkers := map[string][]string{}
	wtSuspendedWorkers := map[string][]string{}
	idleFreed := config.LoadIdleFreed()
	pinnedSites := map[string]bool{}
	streamingHidden := map[string]bool{}
	hiddenWhileStreaming := map[string]bool{}
	if reg, err := config.LoadSites(); err == nil {
		streamingHidden = idleCfg.StreamingHidden(reg)
		hiddenWhileStreaming = idleCfg.PrivateSites(reg)
		for _, s := range reg.Sites {
			if len(s.IdleSuspendedWorkers) > 0 {
				suspendedWorkers[s.Name] = s.IdleSuspendedWorkers
			}
			for wtBase, workers := range s.WorktreeIdleSuspended {
				if len(workers) > 0 {
					wtSuspendedWorkers[wtKey(s.Name, wtBase)] = workers
				}
			}
			if s.Pinned {
				pinnedSites[s.Name] = true
			}
		}
	}

	// Map each group key to its main site's base domain so secondaries can
	// report group_main_domain without a second lookup.
	groupMainDomain := map[string]string{}
	groupMainName := map[string]string{}
	for _, e := range enriched {
		if e.Group != "" && e.GroupSubdomain == "" {
			groupMainDomain[e.Group] = e.PrimaryDomain()
			groupMainName[e.Group] = e.Name
		}
	}

	// Workspace membership is display-only and lives in the global config.
	siteWorkspace := idleCfg.SiteWorkspaceMap()

	sites := make([]SiteResponse, 0, len(enriched))
	for _, e := range enriched {
		if streamingHidden[e.Name] {
			continue
		}
		fwWorkers := workerStatuses(e.FrameworkWorkers)
		var instances []InstanceResponse
		for _, inst := range e.Instances {
			instances = append(instances, InstanceResponse{Name: inst.Name, Domain: inst.Domain, Domains: inst.Domains, Database: inst.Database, Workers: workerStatuses(inst.Workers)})
		}
		var pluginProcs []WorkerStatus
		for _, p := range e.PluginProcesses {
			pluginProcs = append(pluginProcs, WorkerStatus{Name: p.Name, Label: p.Label, Running: p.Running, Failing: p.Failing})
		}

		var conflicting []ConflictingDomain
		for _, cd := range e.ConflictingDomains {
			conflicting = append(conflicting, ConflictingDomain{
				Domain:  cd.Domain,
				OwnedBy: cd.OwnedBy,
			})
		}

		usage := siteUsage[e.Name]

		// Pinned and proxy-only sites are exempt from suspension, so they never
		// report idle either.
		idleExempt := pinnedSites[e.Name] || e.IsProxyOnly()

		var worktreeResponses []WorktreeResponse
		for _, wt := range e.Worktrees {
			lanPort := 0
			lanURL := ""
			if entry, ok, err := config.FindWorktreeLAN(e.Name, wt.Branch); err == nil && ok {
				lanPort = entry.Port
				lanURL = cli.LANShareURL(entry.Port)
			}
			wtWorkers := workerStatuses(wt.FrameworkWorkers)
			var wtInstanceWorkers map[string][]WorkerStatus
			for inst, ws := range wt.InstanceWorkers {
				if wtInstanceWorkers == nil {
					wtInstanceWorkers = map[string][]WorkerStatus{}
				}
				wtInstanceWorkers[inst] = workerStatuses(ws)
			}
			// Idle state keys a worktree by its checkout dir (what the worker units
			// are named after), request traffic by its branch (what the store and the
			// timing API share). Same worktree, two key schemes.
			wtKeyStr := wtKey(e.Name, config.WorktreeUnitSlug(filepath.Base(wt.Path)))
			usage = addUsage(usage, siteUsage[reqstats.Key(e.Name, wt.Branch)])
			wtTunnel, _ := cli.TunnelStatus(e.Name, wt.Branch)
			worktreeResponses = append(worktreeResponses, WorktreeResponse{
				Branch:               wt.Branch,
				GitBranch:            wt.GitBranch,
				Domain:               wt.Domain,
				Path:                 wt.Path,
				PHPVersion:           wt.PHPVersion,
				PHPMin:               e.FrameworkPHPMin,
				PHPMax:               e.FrameworkPHPMax,
				NodeVersion:          wt.NodeVersion,
				PHPVersionOverride:   wt.PHPVersionOverride,
				NodeVersionOverride:  wt.NodeVersionOverride,
				FrameworkVersion:     wt.FrameworkVersion,
				FrameworkLabel:       wt.FrameworkLabel,
				DBIsolated:           wt.DBIsolated,
				HasDatabase:          wt.HasDatabase,
				DBDatabase:           wt.DBDatabase,
				LANPort:              lanPort,
				LANShareURL:          lanURL,
				PublicShared:         cli.PublicShareWorktreeRunning(e.Name, wt.Branch),
				PublicShareURL:       cli.PublicCheckoutURL(e.Name, wt.Branch, wt.Domain, publicBase),
				TunnelURL:            wtTunnel.URL,
				TunnelTool:           wtTunnel.Tool,
				TunnelExternal:       wtTunnel.External,
				FrameworkWorkers:     wtWorkers,
				InstanceWorkers:      wtInstanceWorkers,
				UnitSlug:             config.WorktreeUnitSlug(filepath.Base(wt.Path)),
				InstancesLeftOut:     wt.InstancesLeftOut,
				LastActive:           idleActivity[wtKeyStr],
				Idle:                 idleSiteIsIdle(idleActivity, wtKeyStr, e.Paused, idleExempt, idleOn, idleTimeout, idleNow),
				IdleSuspendedWorkers: wtSuspendedWorkers[wtKeyStr],
				IdleFreed:            idleFreedFor(len(wtSuspendedWorkers[wtKeyStr]) > 0, idleFreed, config.IdleFreedWorktree(e.Name, config.WorktreeUnitSlug(filepath.Base(wt.Path)))),
			})
		}
		if worktreeResponses == nil {
			worktreeResponses = []WorktreeResponse{}
		}

		tunnel, _ := cli.TunnelStatus(e.Name, "")

		sites = append(sites, SiteResponse{
			Name:                 e.Name,
			AppName:              siteAppName(e.FrameworkName, e.Path),
			Domain:               e.PrimaryDomain(),
			Domains:              e.Domains,
			ConflictingDomains:   conflicting,
			Path:                 e.Path,
			PHPVersion:           e.PHPVersion,
			PHPMin:               e.FrameworkPHPMin,
			PHPMax:               e.FrameworkPHPMax,
			UsesPHP:              e.UsesPHP,
			NodeVersion:          e.NodeVersion,
			JSRuntime:            projectJSRuntime(e.Path),
			TLS:                  e.Secured,
			URLPort:              siteURLPort(e.Secured),
			Framework:            e.FrameworkName,
			IsLaravel:            e.FrameworkName == "laravel",
			FrameworkLabel:       e.FrameworkLabel,
			FrameworkVersion:     e.FrameworkVersion,
			FPMRunning:           e.FPMRunning,
			QueueRunning:         e.QueueRunning,
			QueueFailing:         e.QueueFailing,
			StripeRunning:        e.StripeRunning,
			StripeSecretSet:      e.StripeSecretSet,
			StripeWebhookPath:    e.StripeWebhookPath,
			StripeSecretEnvKey:   e.StripeSecretEnvKey,
			StripeProjectName:    e.StripeProjectName,
			StripeThinEvents:     e.StripeThinEvents,
			StripeThinPath:       e.StripeThinPath,
			ScheduleRunning:      e.ScheduleRunning,
			ScheduleFailing:      e.ScheduleFailing,
			ReverbRunning:        e.ReverbRunning,
			ReverbFailing:        e.ReverbFailing,
			HasReverb:            e.HasReverb,
			HasHorizon:           e.HasHorizon,
			HorizonRunning:       e.HorizonRunning,
			HorizonFailing:       e.HorizonFailing,
			HorizonReload:        e.HasHorizon && config.ProjectReloadsWorker(e.Path, "horizon"),
			HorizonReloadReady:   e.HasHorizon && cli.ProjectHasChokidar(e.Path),
			OctaneReload:         e.Runtime == "frankenphp" && e.RuntimeWorker && config.ProjectReloadsWorker(e.Path, "octane"),
			OctaneReloadReady:    e.Runtime == "frankenphp" && e.RuntimeWorker && cli.SiteHasOctane(e.Path) && cli.ProjectHasChokidar(e.Path),
			HasQueueWorker:       e.HasQueueWorker,
			HasScheduleWorker:    e.HasScheduleWorker,
			FrameworkWorkers:     fwWorkers,
			PluginProcesses:      pluginProcs,
			WorkerOptions:        e.WorkerOptions,
			CustomWorkers:        customWorkerDefs(e.Path),
			HasAppLogs:           e.HasAppLogs,
			HasFavicon:           e.HasFavicon,
			HasEnv:               siteHasEnv(e.FrameworkName, e.Path),
			Paused:               e.Paused,
			LastActive:           idleActivity[e.Name],
			LastRequestAt:        unixMilliOrZero(usage.LastAt),
			RequestCount:         usage.Count,
			IdleSuspended:        len(suspendedWorkers[e.Name]) > 0,
			Idle:                 idleSiteIsIdle(idleActivity, e.Name, e.Paused, idleExempt, idleOn, idleTimeout, idleNow),
			IdleSuspendedWorkers: suspendedWorkers[e.Name],
			IdleFreed:            idleFreedFor(len(suspendedWorkers[e.Name]) > 0, idleFreed, config.IdleFreedSite(e.Name)),
			Pinned:               pinnedSites[e.Name],
			HiddenWhileStreaming: hiddenWhileStreaming[e.Name],
			Branch:               e.Branch,
			Worktrees:            worktreeResponses,
			Instances:            instances,
			InstanceShares:       instanceShares(e, publicBase),
			Services:             e.Services,
			ExternalDB:           e.ExternalDB,
			OverviewCards:        e.OverviewCards,
			HiddenTabs:           e.HiddenTabs,
			HasDatabase:          e.HasDatabase,
			HasServerDatabase:    e.HasServerDatabase,
			Databases:            siteDatabases(e.Databases),

			DeclaredServices:     e.DeclaredServices,
			SuggestedServices:    e.SuggestedServices,
			DBDatabase:           envfile.ReadKey(filepath.Join(e.Path, ".env"), "DB_DATABASE"),
			LANPort:              e.LANPort,
			LANShareURL:          cli.LANShareURL(e.LANPort),
			PublicShared:         cli.PublicShareRunning(e.Name),
			PublicShareURL:       config.PublicShareURL(config.PublicShareHost(e.Name, publicBase)),
			TunnelURL:            tunnel.URL,
			TunnelTool:           tunnel.Tool,
			TunnelExternal:       tunnel.External,
			CustomContainer:      e.ContainerPort > 0,
			ContainerPort:        e.ContainerPort,
			ContainerImage:       e.ContainerImage,
			ContainerBuildFailed: e.ContainerBuildFailed,
			Runtime:              reportedRuntime(e.Runtime, nativeRuntime, e.ContainerPort, e.HostPort),
			PHPLogUnit: phpLogUnit(
				config.Site{Name: e.Name, Runtime: e.Runtime, ContainerPort: e.ContainerPort, HostPort: e.HostPort},
				e.PHPVersion,
				nativeRuntime,
			),
			RuntimeWorker:    e.RuntimeWorker,
			HostProxy:        e.HostPort > 0,
			HostPort:         e.HostPort,
			HostHasDevServer: e.HostPort > 0 && e.HostCommand != "",
			DoctorApplicable: sitedoctor.AppliesForPath(e.Path, e.FrameworkName),
			CanProfile: profiler.ProfilableSite(config.Site{
				Runtime: e.Runtime, ContainerPort: e.ContainerPort, HostPort: e.HostPort,
			}, e.UsesPHP),
			Group:           e.Group,
			GroupSubdomain:  e.GroupSubdomain,
			GroupMainDomain: groupMainDomain[e.Group],
			GroupSharedDB:   e.GroupSharedDB,
			Project:         e.Project,
			MultiTenant:     e.Group != "" && e.GroupSubdomain == "" && siteHasEnvOverrides(e.Path),
			Workspace:       resolveSiteWorkspace(e, groupMainName, siteWorkspace),
		})
	}
	return sites, nil
}

// ServicePortMapping describes one published port of a service: its
// container-internal port, its preset-default host port, and the current host
// override (0 = on the default). The ports modal renders and edits these.
type ServicePortMapping struct {
	Container int `json:"container"`
	Default   int `json:"default"`
	Published int `json:"published,omitempty"`
}

// secondaryPortMappings returns a service's published mappings past the primary
// (index 0), pairing each with its current host override from the config.
func secondaryPortMappings(defaultPorts []string, sc config.ServiceConfig) []ServicePortMapping {
	var out []ServicePortMapping
	for i, spec := range defaultPorts {
		if i == 0 {
			continue
		}
		c := podman.ContainerPort(spec)
		if c == 0 {
			continue
		}
		out = append(out, ServicePortMapping{
			Container: c,
			Default:   podman.PrimaryHostPort([]string{spec}),
			Published: sc.PublishedPorts[c],
		})
	}
	return out
}

// ServiceResponse is the response for GET /api/services.
type ServiceResponse struct {
	Name              string            `json:"name"`
	External          string            `json:"external,omitempty"`
	ExternalTools     string            `json:"external_tools,omitempty"`
	Family            string            `json:"family,omitempty"`
	Label             string            `json:"label,omitempty"`
	Status            string            `json:"status"`
	Version           string            `json:"version,omitempty"`
	EnvVars           map[string]string `json:"env_vars"`
	Dashboard         string            `json:"dashboard,omitempty"`
	DashboardExternal bool              `json:"dashboard_external,omitempty"`
	ConnectionURL     string            `json:"connection_url,omitempty"`
	Category          string            `json:"category,omitempty"`
	Icon              string            `json:"icon,omitempty"`
	Color             string            `json:"color,omitempty"`
	AdminFor          []string          `json:"admin_for,omitempty"`
	AdminRank         int               `json:"admin_rank,omitempty"`
	// Preset this service was installed from ("mariadb" for "mariadb-11-8"), so
	// the UI can match it against another preset's admin_for without guessing.
	Preset string `json:"preset,omitempty"`
	// Port is the host (published) port the service is exposed on: the
	// published-port override when set, else the preset/version default. 0 when
	// the service publishes no host port (e.g. a worker). The UI shows it in the
	// status pill so a moved port reads at a glance.
	Port int `json:"port,omitempty"`
	// Domain is the hostname nginx serves the service on, empty when it has none.
	Domain string `json:"domain,omitempty"`
	// PublishedPort is the user's published-port override (0 when unset, i.e.
	// using the default). DefaultPort is the preset/version default host port.
	// ExtraPorts are the extra published mappings. The ports modal reads these
	// to show the current state and a reset-to-default affordance.
	PublishedPort int      `json:"published_port,omitempty"`
	DefaultPort   int      `json:"default_port,omitempty"`
	ExtraPorts    []string `json:"extra_ports,omitempty"`
	// SecondaryPorts are the service's published mappings past the primary (a
	// multi-port service like mailpit or rustfs), each with its container-internal
	// port, preset-default host port, and current override. The ports modal renders
	// one editable host-port field per entry so every published port is movable.
	SecondaryPorts []ServicePortMapping `json:"secondary_ports,omitempty"`
	Custom         bool                 `json:"custom,omitempty"`
	IsDefault      bool                 `json:"is_default,omitempty"`
	// PresetOwned is true when lerd ships this service as a bundled preset
	// (default-stack or optional like gotenberg). The ports modal keys the
	// extra-ports affordance off this, not is_default, so every service we
	// provide can publish extra ports while genuinely custom services can't.
	PresetOwned bool `json:"preset_owned,omitempty"`
	// Plugin is the plugin the service was installed from, which removing
	// takes the service with it.
	Plugin string `json:"plugin,omitempty"`
	// Tunable is true when the service exposes a user-editable runtime config
	// override (see config.ServiceTuningMount), so the UI can show a Tuning tab.
	Tunable bool `json:"tunable,omitempty"`
	// IsDatabase is true for a database engine, whether it is a wired family
	// (mysql/mariadb/postgres/mongo) or a store engine that declares databases
	// of its own, so the detail view can show its Databases tab. Excludes sqlite
	// and admin UIs, which are not queryable engines.
	IsDatabase bool `json:"is_database,omitempty"`
	// EntityKinds are the non-database entity kinds this service declares
	// (buckets, keyspaces…), so the detail view can show a generic overview tab.
	EntityKinds []string `json:"entity_kinds,omitempty"`
	SiteCount   int      `json:"site_count"`
	SiteDomains []string `json:"site_domains,omitempty"`
	Pinned      bool     `json:"pinned"`
	// KeptAwakeBy names the pinned sites that keep the service from sleeping.
	KeptAwakeBy []string `json:"kept_awake_by,omitempty"`
	// IdleSuspended marks a service idle-suspend stopped; it wakes on its own.
	IdleSuspended      bool     `json:"idle_suspended,omitempty"`
	Paused             bool     `json:"paused,omitempty"`
	DependsOn          []string `json:"depends_on,omitempty"`
	QueueSite          string   `json:"queue_site,omitempty"`
	StripeListenerSite string   `json:"stripe_listener_site,omitempty"`
	ScheduleWorkerSite string   `json:"schedule_worker_site,omitempty"`
	ReverbSite         string   `json:"reverb_site,omitempty"`
	HorizonSite        string   `json:"horizon_site,omitempty"`
	WorkerSite         string   `json:"worker_site,omitempty"`
	WorkerName         string   `json:"worker_name,omitempty"`
	WorkerLabel        string   `json:"worker_label,omitempty"`
	// IdleFreed is what the service held when idle-suspend put it to sleep.
	IdleFreed *config.IdleFreedTotal `json:"idle_freed,omitempty"`
	// PluginProcess is <plugin>/<process> for a plugin's long-lived process.
	PluginProcess string `json:"plugin_process,omitempty"`
	// Set when this worker entry is for a per-worktree unit
	// (lerd-<wname>-<site>-<wt>); empty for parent-site workers.
	WorkerWorktree       string `json:"worker_worktree,omitempty"`
	WorkerWorktreeDomain string `json:"worker_worktree_domain,omitempty"`
	UpdateStrategy       string `json:"update_strategy,omitempty"`
	UpdateAvailable      bool   `json:"update_available,omitempty"`
	LatestVersion        string `json:"latest_version,omitempty"`
	UpgradeVersion       string `json:"upgrade_version,omitempty"`
	PreviousVersion      string `json:"previous_version,omitempty"`
	// MigrationSupported and CanRollback intentionally drop omitempty so the
	// false case still appears in the JSON. The UI uses === to distinguish
	// "field missing" (no avail check ran) from "explicitly false".
	MigrationSupported bool           `json:"migration_supported"`
	CanRollback        bool           `json:"can_rollback"`
	PortConflicts      []PortConflict `json:"port_conflicts,omitempty"`
	// ClientShims are the client tools this service exposes as host shims
	// (mysqldump, pg_dump…), each with whether the host already has the tool and
	// the user's current decision. The service card renders a toggle per tool.
	ClientShims []shims.Info `json:"client_shims,omitempty"`
}

// PortConflict reports a host port lerd wants to bind that is already taken
// by another process. Surfaced for inactive services so the user sees the
// blocker before clicking Start.
type PortConflict struct {
	Port  string `json:"port"`
	Label string `json:"label,omitempty"`
}

// portConflictsFor returns conflicts for a single unit using a pre-fetched
// listening-port listing. ssOutput is shared across the whole snapshot
// rebuild so we never spawn ss/lsof more than once per refresh.
func portConflictsFor(unit, ssOutput string) []PortConflict {
	if ssOutput == "" {
		return nil
	}
	checks := cli.CollectPortChecks([]string{unit})
	if len(checks) == 0 {
		return nil
	}
	var out []PortConflict
	for _, c := range checks {
		if cli.PortInUseIn(c.Port, ssOutput) {
			out = append(out, PortConflict{Port: c.Port, Label: c.Label})
		}
	}
	return out
}

// effectiveHostPort returns the host port a service is exposed on, mirroring the
// precedence CollectPortChecks uses so the pill, the boot-time check and the
// connection URL all agree: the published-port override, else the configured
// port (which a non-canonical preset version seeds to its own host port, e.g.
// postgres 18 → 5418), else the primary host port from the default mappings.
// 0 when none applies (no host port published, e.g. a worker). services is the
// caller's already-loaded cfg.Services map so a full services-list rebuild loads
// (and deep-clones) the global config once rather than once per service.
func effectiveHostPort(services map[string]config.ServiceConfig, name string, defaultPorts []string) int {
	if sc, ok := services[name]; ok {
		if sc.PublishedPort > 0 {
			return sc.PublishedPort
		}
		if sc.Port > 0 {
			return sc.Port
		}
	}
	return podman.PrimaryHostPort(defaultPorts)
}

// loadServicesMap returns cfg.Services, or nil when the global config can't be
// loaded — the single load behind a one-off buildServiceResponse.
func loadServicesMap() map[string]config.ServiceConfig {
	if cfg, err := config.LoadGlobal(); err == nil && cfg != nil {
		return cfg.Services
	}
	return nil
}

func buildServiceResponse(name string) ServiceResponse {
	return buildServiceResponseWithPortList(loadServicesMap(), config.LoadServiceUsage(), name, "", nil)
}

// buildServiceResponseWithPortList is the single builder for a service's UI
// response, covering both built-in default presets and custom/add-on services.
// The definition source differs (bundled preset helpers vs the stored YAML), so
// it is resolved once up front; every response field is then set in this one
// place. Do not add a second builder for a service kind — a field set here must
// never be silently missing for the other kind (that is exactly how client_shims
// went missing for add-ons).
// custom is the already-loaded definition for an add-on service (passed by the
// presetNameOf returns the preset a service was installed from, falling back to
// the service name for default-stack services that are their own preset.
func presetNameOf(name string, custom *config.CustomService) string {
	if custom != nil && custom.Preset != "" {
		return custom.Preset
	}
	if config.PresetExists(name) {
		return name
	}
	return ""
}

// servicePresentation is a service's discovery metadata as the dashboard needs
// it: the name it is shown under, the section it groups under, the glyph and
// brand colour it draws with, and the services its UI administers.
type presentation struct {
	Label     string
	Category  string
	Icon      string
	Color     string
	AdminFor  []string
	AdminRank int
}

// resolvePresentation reads that metadata from the service's preset, so a
// service installed before these fields existed still renders correctly. A
// genuinely user-defined service falls back to its own stored YAML.
func resolvePresentation(name string, custom *config.CustomService) presentation {
	presetName := name
	if custom != nil && custom.Preset != "" {
		presetName = custom.Preset
	}
	if p, err := config.LoadPreset(presetName); err == nil {
		pres := presentation{p.Label, p.Category, p.Icon, config.NormalizeBrandColor(p.Color), p.AdminFor, p.AdminRank}
		// A service the user wrote under a preset's name keeps the name it gives itself.
		if custom != nil && custom.Preset == "" && custom.Label != "" {
			pres.Label = custom.Label
		}
		return pres
	}
	if custom != nil {
		return presentation{custom.Label, custom.Category, custom.Icon, config.NormalizeBrandColor(custom.Color), custom.AdminFor, custom.AdminRank}
	}
	return presentation{}
}

// list rebuild so it is not re-read and an error cannot blank the card); pass
// nil for a default preset or to have it loaded by name.
// serviceVersion comes from the image, or from the server for one with no image.
func serviceVersion(image string, custom *config.CustomService) string {
	if custom != nil && custom.External != nil {
		return custom.External.VersionLabel()
	}
	return podman.ServiceVersionLabel(image)
}

func buildServiceResponseWithPortList(services map[string]config.ServiceConfig, usage *config.ServiceUsage, name, ssOutput string, custom *config.CustomService) ServiceResponse {
	unit := "lerd-" + name
	status, _ := podman.UnitStatus(unit)
	var external, externalFamily, externalTools string
	if ext, err := config.LoadCustomService(name); err == nil && ext.External != nil {
		external = ext.External.Address()
		externalFamily = ext.Family
		externalTools = ext.External.Tools
		status = serviceops.ExternalDBStatus(*ext.External)
	}
	if status == "" {
		status = "inactive"
	}

	// Resolve the definition source once: a default preset reads from the
	// bundled preset helpers, a custom/add-on service from its stored YAML.
	isDefault := config.IsDefaultPreset(name)
	if !isDefault && custom == nil {
		custom, _ = config.LoadCustomService(name)
	}

	var (
		envKVs       []string
		presetPorts  []string
		dashboardRaw string
		dashExternal bool
		connURL      string
		dependsOn    []string
	)
	switch {
	case isDefault:
		envKVs = config.DefaultPresetEnvVars(name)
		presetPorts = config.PresetPorts(name)
		dashboardRaw = config.DefaultPresetDashboard(name)
		connURL = config.DefaultPresetConnectionURL(name)
		// A default service's dashboard is proxied on the same terms as a
		// bundled preset's, so the overlay can reach into it.
		if svc := config.DefaultPresetService(name); dashProxyEligible(svc) {
			dashboardRaw = config.DashboardMountPath(svc)
		}
	case custom != nil:
		envKVs = custom.EnvVars
		presetPorts = custom.Ports
		// Resolved rather than read straight off the record: a service installed
		// before its preset carried a dashboard has none of its own.
		dashboardRaw = config.ServiceDashboard(custom)
		dashExternal = custom.DashboardExternal
		connURL = custom.ConnectionURL
		dependsOn = custom.DependsOn
		// Bundled dashboards that asked to open externally (cross-origin cookie
		// trouble) are proxied same-origin under /_svc/<name>/ so they embed in
		// the iframe overlay; user custom services keep the new tab.
		if dashProxyEligible(custom) {
			dashboardRaw, dashExternal = config.DashboardMountPath(custom), false
		} else if dashboardHandedOn(custom) {
			dashboardRaw = config.DashboardProxyPath(name)
		}
		// One that logs in through its API is opened through /_svc/<name>/ too,
		// which signs it in and hands the frame on to the dashboard itself.
		if login, _ := dashTokenLoginFor(custom); login != nil {
			dashboardRaw, dashExternal = config.DashboardProxyPath(name), false
		}
	}

	handle := "lerd-" + name
	envMap := map[string]string{}
	for _, kv := range envKVs {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) == 2 {
			v := strings.ReplaceAll(parts[1], "{{site}}", handle)
			v = strings.ReplaceAll(v, "{{site_testing}}", handle+config.TestingDBSuffix)
			envMap[parts[0]] = v
		}
	}

	// Native PHP serves every site from the host, so the env a site gets names
	// 127.0.0.1 and the published port, not the container's name and port.
	if cfg, err := config.LoadGlobal(); err == nil && cfg.PHPRuntimeMode() == config.PHPRuntimeNative {
		loopbackServiceEnvFn(envMap, name)
	}

	hostPort := effectiveHostPort(services, name, presetPorts)
	defaultPort := podman.PrimaryHostPort(presetPorts)
	if sc, ok := services[name]; ok && sc.Port > 0 {
		defaultPort = sc.Port
	}
	// Prefer the installed quadlet's image; fall back to the stored definition so
	// a custom service whose quadlet is momentarily absent keeps its version.
	image := podman.InstalledImage(unit)
	if image == "" && custom != nil {
		image = custom.Image
	}
	pres := resolvePresentation(name, custom)
	users := usage.Sites(name)
	resp := ServiceResponse{
		External:          external,
		ExternalTools:     externalTools,
		Family:            externalFamily,
		Name:              name,
		Label:             pres.Label,
		Status:            status,
		Version:           serviceVersion(image, custom),
		EnvVars:           envMap,
		Dashboard:         serviceops.WithDashboardPort(dashboardRaw, presetPorts, services[name]),
		DashboardExternal: dashExternal,
		ConnectionURL:     serviceops.WithURLPort(connURL, hostPort),
		Category:          pres.Category,
		Icon:              pres.Icon,
		Color:             pres.Color,
		AdminFor:          pres.AdminFor,
		AdminRank:         pres.AdminRank,
		Preset:            presetNameOf(name, custom),
		Port:              hostPort,
		Domain:            services[name].Domain,
		SiteCount:         len(users),
		SiteDomains:       primaryDomains(users),
		Pinned:            config.ServiceIsPinned(name),
		KeptAwakeBy:       cli.IdleServicePinnedSites(name),
		Paused:            config.ServiceIsPaused(name),
		IdleSuspended:     config.ServiceIsIdleSuspended(name),
		IsDefault:         isDefault,
		IsDatabase:        name != "sqlite" && isDatabaseEngine(name),
		EntityKinds:       serviceops.EntityKinds(name),
		Custom:            custom != nil,
		PresetOwned:       config.PresetExists(name),
		Plugin:            serviceRecordPlugin(custom),
		DefaultPort:       defaultPort,
		DependsOn:         serviceops.DependencyDisplayNames(dependsOn),
	}
	resp.SecondaryPorts = secondaryPortMappings(presetPorts, services[name])
	if resp.IdleSuspended {
		resp.IdleFreed = idleFreedFor(true, config.LoadIdleFreed(), config.IdleFreedService(name))
	}
	if sc, ok := services[name]; ok {
		resp.PublishedPort = sc.PublishedPort
		resp.ExtraPorts = sc.ExtraPorts
	}
	// Only advertise Tunable when the service is actually installed.
	// ResolveServiceForTuning resolves built-in default presets even when
	// the user has explicitly `lerd service remove`d them, so without the
	// ServiceInstalled gate the UI would render a Tuning tab on a removed
	// service — and clicking through would silently reinstall via the
	// materialise + quadlet regen + restart path (closed at the handler
	// level by the same guard, but the tab shouldn't appear in the first
	// place).
	if serviceops.ServiceInstalled(name) {
		if svc, err := config.ResolveServiceForTuning(name); err == nil {
			if _, ok := config.ServiceTuningMount(svc); ok {
				resp.Tunable = true
			}
		}
		resp.ClientShims = shims.ServiceShims(name)
	}
	// Default-preset services advertise update availability so the dashboard
	// can show an "→ v8.4.3" badge. Stopped services also run the check so the
	// user can pull a newer image without first starting the unit; the registry
	// layer's 6h disk cache absorbs repeated lookups.
	if avail := serviceUpdate(name); avail != nil {
		resp.UpdateStrategy = avail.Strategy
		resp.UpdateAvailable = avail.Available
		resp.LatestVersion = avail.LatestTag
		resp.UpgradeVersion = avail.UpgradeTag
		resp.PreviousVersion = avail.PreviousImage
		resp.MigrationSupported = serviceops.SupportsMigration(name)
		resp.CanRollback = avail.CanRollback
	}
	if status != "active" {
		resp.PortConflicts = portConflictsFor(unit, ssOutput)
	}
	return resp
}

// listActiveQueueWorkers returns the site names of active lerd-queue-* systemd units.
func listActiveQueueWorkers() []string {
	return listActiveUnitsBySuffix("lerd-queue-*.service", "lerd-queue-")
}

// listActiveScheduleWorkers returns site names of active lerd-schedule-* units.
// Includes timer-driven schedulers whose .service is static between firings.
func listActiveScheduleWorkers() []string {
	svc := listActiveUnitsBySuffix("lerd-schedule-*.service", "lerd-schedule-")
	timer := listActiveUnitsBySuffix("lerd-schedule-*.timer", "lerd-schedule-")
	seen := map[string]bool{}
	out := make([]string, 0, len(svc)+len(timer))
	for _, n := range append(svc, timer...) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// listActiveReverbServers returns site names of active lerd-reverb-* units.
func listActiveReverbServers() []string {
	return listActiveUnitsBySuffix("lerd-reverb-*.service", "lerd-reverb-")
}

// listActiveHorizonWorkers returns site names of active lerd-horizon-* units.
func listActiveHorizonWorkers() []string {
	return listActiveUnitsBySuffix("lerd-horizon-*.service", "lerd-horizon-")
}

func handleServices(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(snapshots.Services())
}

func buildServicesJSON() ([]byte, error) { return []byte(mustJSON(buildServicesList())), nil }

func buildServicesList() []ServiceResponse {
	// One ss/lsof call shared across all installed-but-stopped services in
	// this rebuild; portConflictsFor is a no-op when ssOutput is empty.
	ssOutput := cli.PortListOutput()

	// Load the global config once for the whole rebuild; effectiveHostPort reads
	// the shared Services map instead of re-loading (and deep-cloning) it per service.
	svcCfg := loadServicesMap()
	// Read every site's files once too, rather than once per service.
	usage := config.LoadServiceUsage()

	defaultNames := siteinfo.KnownServices()
	services := make([]ServiceResponse, 0, len(defaultNames))
	for _, name := range defaultNames {
		// A removed default preset (no unit) is not installed, so it belongs in
		// the preset picker as installable, not lingering here as "inactive".
		// ServiceInstalled is the #678 single source of truth.
		if !serviceops.ServiceInstalled(name) {
			continue
		}
		services = append(services, buildServiceResponseWithPortList(svcCfg, usage, name, ssOutput, nil))
	}
	// Optional presets (gotenberg, mongo, …) and user services materialise as
	// custom services; they go through the SAME builder as the default presets
	// so every field is populated identically for both kinds.
	customs, _ := config.ListCustomServices()
	for _, svc := range customs {
		services = append(services, buildServiceResponseWithPortList(svcCfg, usage, svc.Name, ssOutput, svc))
	}
	for _, siteName := range listActiveQueueWorkers() {
		services = append(services, ServiceResponse{
			Name:      "queue-" + siteName,
			Status:    "active",
			EnvVars:   map[string]string{},
			QueueSite: siteName,
		})
	}
	for _, siteName := range listActiveStripeListeners() {
		services = append(services, ServiceResponse{
			Name:               "stripe-" + siteName,
			Status:             "active",
			EnvVars:            map[string]string{},
			StripeListenerSite: siteName,
		})
	}
	for _, siteName := range listActiveScheduleWorkers() {
		services = append(services, ServiceResponse{
			Name:               "schedule-" + siteName,
			Status:             "active",
			EnvVars:            map[string]string{},
			ScheduleWorkerSite: siteName,
		})
	}
	for _, siteName := range listActiveReverbServers() {
		services = append(services, ServiceResponse{
			Name:       "reverb-" + siteName,
			Status:     "active",
			EnvVars:    map[string]string{},
			ReverbSite: siteName,
		})
	}
	for _, siteName := range listActiveHorizonWorkers() {
		services = append(services, ServiceResponse{
			Name:        "horizon-" + siteName,
			Status:      "active",
			EnvVars:     map[string]string{},
			HorizonSite: siteName,
		})
	}
	// GetFrameworkForDir reads the versioned store YAML; plain GetFramework
	// returns the built-in skeleton and misses store-defined workers like vite.
	if reg2, err2 := config.LoadSites(); err2 == nil {
		for _, s := range reg2.Sites {
			if s.Ignored {
				continue
			}
			fwN := s.Framework
			fw2, ok2 := config.GetFrameworkForDir(fwN, s.Path)
			if !ok2 || fw2.Workers == nil {
				continue
			}
			services = append(services, frameworkWorkerServicesForSite(s, fw2, frameworkUnitStatus, gitpkg.DetectWorktrees)...)
		}
	}
	services = append(services, pluginProcessServices()...)
	hidden, domains := streamingHiddenNow()
	return hideStreamingServices(services, hidden, domains)
}

// frameworkUnitStatus is the production status lookup; tests swap this with a
// fake to drive the framework worker enumeration without systemd.
var frameworkUnitStatus = podman.UnitStatus

// frameworkWorkerTarget describes one (parent or worktree) target the worker
// enumeration walks. wtBase is the worktree directory basename, empty for the
// parent. domain is the worktree's full FQDN, empty for the parent.
type frameworkWorkerTarget struct {
	wtBase string
	domain string
}

// frameworkWorkerServicesForSite enumerates active framework workers for one
// site (parent + worktrees), excluding queue/schedule/reverb which surface
// through their own loops. statusFn/detectWorktrees are injected for tests.
func frameworkWorkerServicesForSite(
	s config.Site,
	fw *config.Framework,
	statusFn func(string) (string, error),
	detectWorktrees func(string, string) ([]gitpkg.Worktree, error),
) []ServiceResponse {
	if fw == nil || fw.Workers == nil {
		return nil
	}
	// Worktree units follow lerd-<wname>-<site>-<wtBase>; parent uses wtBase="".
	targets := []frameworkWorkerTarget{{}}
	if wts, _ := detectWorktrees(s.Path, s.PrimaryDomain()); len(wts) > 0 {
		for _, wt := range wts {
			targets = append(targets, frameworkWorkerTarget{
				wtBase: filepath.Base(wt.Path),
				domain: wt.Domain,
			})
		}
	}
	var out []ServiceResponse
	for wname, w := range fw.Workers {
		switch wname {
		case "queue", "schedule", "reverb":
			continue
		}
		perWT := w.IsPerWorktree()
		label := w.Label
		if label == "" {
			label = wname
		}
		for _, t := range targets {
			if t.wtBase != "" && !perWT {
				continue
			}
			unitName := config.WorkerUnit(wname, s.Name, "")
			respName := wname + "-" + s.Name
			if t.wtBase != "" {
				unitName += "-" + t.wtBase
				respName += "-" + t.wtBase
			}
			unitStatus, _ := statusFn(unitName)
			if unitStatus != "active" {
				continue
			}
			resp := ServiceResponse{
				Name:        respName,
				Status:      "active",
				EnvVars:     map[string]string{},
				WorkerSite:  s.Name,
				WorkerName:  wname,
				WorkerLabel: label,
			}
			if t.wtBase != "" {
				resp.WorkerWorktree = t.wtBase
				resp.WorkerWorktreeDomain = t.domain
			}
			out = append(out, resp)
		}
	}
	return out
}

// PresetResponse describes a bundled service preset for the web UI.
type PresetResponse struct {
	Name           string                 `json:"name"`
	Label          string                 `json:"label,omitempty"`
	Description    string                 `json:"description"`
	Image          string                 `json:"image,omitempty"`
	Dashboard      string                 `json:"dashboard,omitempty"`
	DependsOn      []string               `json:"depends_on,omitempty"`
	MissingDeps    []string               `json:"missing_deps,omitempty"`
	Installed      bool                   `json:"installed"`
	Versions       []config.PresetVersion `json:"versions,omitempty"`
	DefaultVersion string                 `json:"default_version,omitempty"`
	InstalledTags  []string               `json:"installed_tags,omitempty"`
	Category       string                 `json:"category,omitempty"`
	Family         string                 `json:"family,omitempty"`
	EnvRole        string                 `json:"env_role,omitempty"`
	Icon           string                 `json:"icon,omitempty"`
	Color          string                 `json:"color,omitempty"`
	AdminFor       []string               `json:"admin_for,omitempty"`
	AdminRank      int                    `json:"admin_rank,omitempty"`
	SuggestFor     []string               `json:"suggest_for,omitempty"`
}

// handleServicePresets returns the list of bundled presets and whether each is
// already installed as a custom service.
func handleServicePresets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	presets, err := cli.ListInstallablePresets()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := make([]PresetResponse, 0, len(presets))
	for _, p := range presets {
		var missing []string
		var resolvedSvc *config.CustomService
		if loaded, err := config.LoadPreset(p.Name); err == nil {
			if svc, rerr := loaded.Resolve(""); rerr == nil {
				resolvedSvc = svc
				missing = cli.MissingPresetDependencies(svc)
			}
		}
		// For single-version presets installed reflects "is the canonical
		// service installed". For multi-version presets it reflects "are any
		// instances installed" (canonical at the bare preset name OR alternates
		// at the suffixed name), and InstalledTags lists them.
		installed := false
		var installedTags []string
		if len(p.Versions) == 0 {
			if serviceops.ServiceInstalled(p.Name) {
				installed = true
			}
		} else {
			for _, v := range p.Versions {
				if serviceops.ServiceInstalled(config.PresetVersionServiceName(p.Name, v)) {
					installed = true
					installedTags = append(installedTags, v.Tag)
				}
			}
		}
		image := p.Image
		if resolvedSvc != nil && len(p.Versions) == 0 {
			image = resolvedSvc.Image
		}
		out = append(out, PresetResponse{
			Name:           p.Name,
			Label:          p.Label,
			Description:    p.Description,
			Image:          image,
			Dashboard:      p.Dashboard,
			DependsOn:      p.DependsOn,
			MissingDeps:    missing,
			Installed:      installed,
			Versions:       p.Versions,
			DefaultVersion: p.DefaultVersion,
			InstalledTags:  installedTags,
			Category:       p.Category,
			Family:         p.Family,
			EnvRole:        p.EnvRole,
			Icon:           p.Icon,
			Color:          p.Color,
			AdminFor:       p.AdminFor,
			AdminRank:      p.AdminRank,
			SuggestFor:     p.SuggestFor,
		})
	}
	writeJSON(w, out)
}

// handleServiceIcons returns every store icon lerd has cached, keyed by preset
// name. The dashboard reads the marks from here rather than from the store
// origin, so they keep rendering offline and over remote access, and the markup
// it inlines is the sanitized copy this binary wrote.
func handleServiceIcons(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	icons := config.PresetIcons()
	if icons == nil {
		icons = map[string]string{}
	}
	writeJSONRevalidated(w, r, icons)
}

// handleFrameworkMarks returns the mark and brand colour of every framework
// this install has a definition for, keyed by framework name. The dashboard
// reads them from here rather than from the store origin, so a site's framework
// keeps drawing offline and over remote access, and the markup it inlines is the
// sanitized copy this binary wrote.
func handleFrameworkMarks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	marks := config.FrameworkMarks()
	if marks == nil {
		marks = map[string]config.FrameworkMark{}
	}
	writeJSONRevalidated(w, r, marks)
}

// handleWorkerMarks returns how each cached framework's workers ask to be
// drawn, and the marks themselves keyed by icon name. Split that way because a
// mark belongs to the worker rather than to the framework running it: Laravel
// and Tempest both run Vite and share one drawing, while the tone comes from
// whichever of the two declared it.
func handleWorkerMarks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSONRevalidated(w, r, config.WorkerMarks())
}

// handleImageEstimate reports what a service or PHP operation would download,
// so the
// dashboard can disclose the size and let the user decline before any bytes
// move. An operation that downloads nothing answers with an empty image.
func handleImageEstimate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	var (
		out podman.PendingDownload
		err error
	)
	switch {
	case q.Get("preset") != "":
		out, err = serviceops.PresetDownload(q.Get("preset"), q.Get("version"))
	case q.Get("service") != "":
		out, err = serviceops.ActionDownload(q.Get("service"), q.Get("action"), q.Get("tag"))
	case q.Get("php") != "":
		out = podman.PHPDownload(q.Get("php"))
	default:
		http.Error(w, "preset, service or php is required", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, out)
}

// handleServicePresetInstall installs a bundled preset and streams per-phase
// progress as NDJSON so the UI can show what step is active and surface the
// podman pull output instead of one opaque spinner.
func handleServicePresetInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/services/presets/")
	name = strings.Trim(name, "/")
	if name == "" || strings.Contains(name, "/") {
		http.NotFound(w, r)
		return
	}
	version := r.URL.Query().Get("version")

	writeLine, _ := startNDJSONStream(w, r)
	start := time.Now()

	svc, err := serviceops.InstallPresetStreaming(name, version, func(ev serviceops.PhaseEvent) {
		writeLine(ev)
	})
	if err != nil {
		writeLine(map[string]any{"phase": "error", "error": err.Error()})
		dispatchNotification(notificationForServiceOp("install", name, start, err))
		return
	}
	writeLine(map[string]any{
		"phase":      "done",
		"name":       svc.Name,
		"dashboard":  svc.Dashboard,
		"depends_on": svc.DependsOn,
	})
	dispatchNotification(notificationForServiceOp("install", svc.Name, start, nil))
}

// startNDJSONStream writes the streaming-response headers and returns a
// writeLine that stops after the first failed write or when the client
// disconnects, so a refreshed browser tab can't drive the server to keep
// writing into a broken connection.
func startNDJSONStream(w http.ResponseWriter, r *http.Request) (writeLine func(payload any), alive func() bool) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	dead := false
	ctx := r.Context()
	writeLine = func(payload any) {
		if dead {
			return
		}
		if ctx.Err() != nil {
			dead = true
			return
		}
		data, err := json.Marshal(payload)
		if err != nil {
			dead = true
			return
		}
		if _, err := w.Write(append(data, '\n')); err != nil {
			dead = true
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	alive = func() bool { return !dead && ctx.Err() == nil }
	return writeLine, alive
}

// ServiceActionResponse wraps the service state plus any error details.
type ServiceActionResponse struct {
	ServiceResponse
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Logs  string `json:"logs,omitempty"`
}

// ServiceTuningReadResponse is the JSON returned by GET /api/services/{name}/config.
// Exists distinguishes a real saved override from the seeded template the
// handler hands back when the file is missing — the frontend uses this
// to hide the "back up the current file first" checkbox on first save
// since there's nothing on disk yet to protect.
type ServiceTuningReadResponse struct {
	Supported bool   `json:"supported"`
	Target    string `json:"target"`
	Content   string `json:"content"`
	Exists    bool   `json:"exists"`
}

// ServiceTuningWriteRequest is the JSON body for POST /api/services/{name}/config.
type ServiceTuningWriteRequest struct {
	Content string `json:"content"`
	Backup  bool   `json:"backup"`
}

// ServiceTuningWriteResponse mirrors SiteNginxWriteResponse so the
// frontend can share refresh logic between the two editors. Content +
// Exists round-trip the canonical post-write state (whether or not
// the restart succeeded) so the client can refresh its baseline even
// on the auto-rollback path.
type ServiceTuningWriteResponse struct {
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	BackupName string `json:"backup_name,omitempty"`
	Content    string `json:"content,omitempty"`
	Exists     bool   `json:"exists,omitempty"`
	// RolledBack is true when the restart failed and the handler
	// successfully restored the previous bytes; the editor uses this
	// to refresh `original` back to the rolled-back state instead of
	// staying perpetually-dirty against bytes that never landed.
	RolledBack bool `json:"rolled_back,omitempty"`
}

// ServiceTuningRestoreRequest carries the exact backup name the frontend
// previewed in the diff modal. Empty means "newest" for tooling that has
// no preview UI.
type ServiceTuningRestoreRequest struct {
	Name string `json:"name"`
}

// ServiceTuningRestoreResponse is the JSON response for POST /api/services/{name}/config/restore.
// RolledBack is true when the restored bytes themselves crashed the
// service and the handler auto-reverted to the pre-restore content;
// the modal uses this to distinguish "restore succeeded" from
// "restore reverted, service is back on its prior config".
type ServiceTuningRestoreResponse struct {
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	Restored   string `json:"restored,omitempty"`
	Content    string `json:"content,omitempty"`
	RolledBack bool   `json:"rolled_back,omitempty"`
}

// ServiceTuningResetResponse is the JSON returned by POST /api/services/{name}/config/reset.
// AutoBackupName surfaces the implicit recovery snapshot Reset always
// stages of the pre-reset content (separate from the user-opted-in
// backup flag on Save); the modal can show "your previous config is
// kept as <name>, restore it any time" so users don't fear the action.
type ServiceTuningResetResponse struct {
	OK             bool   `json:"ok"`
	Error          string `json:"error,omitempty"`
	RolledBack     bool   `json:"rolled_back,omitempty"`
	AutoBackupName string `json:"auto_backup_name,omitempty"`
	Content        string `json:"content,omitempty"`
	Exists         bool   `json:"exists,omitempty"`
}

// handleServiceTuning reads (GET) or saves (POST) a service's user
// tuning override. The save path optionally stages a timestamped
// backup, writes the new bytes, regenerates the quadlet so the mount
// is present, restarts the unit, and waits for the service to come
// ready — if it doesn't, the previous bytes are restored and the
// service is restarted again so the user only loses their unsaved
// edits, not the running service.
func handleServiceTuning(w http.ResponseWriter, r *http.Request, name string) {
	if !serviceops.ServiceInstalled(name) {
		http.Error(w, "service is not installed", http.StatusNotFound)
		return
	}
	svc, err := config.ResolveServiceForTuning(name)
	if err != nil {
		http.Error(w, "service not installed", http.StatusNotFound)
		return
	}
	target, ok := config.ServiceTuningMount(svc)
	if !ok {
		http.Error(w, "service does not support tuning", http.StatusBadRequest)
		return
	}
	if err := config.MaterializeServiceTuning(svc); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	path := config.ServiceTuningFile(name)
	if r.Method == http.MethodGet {
		body, err := os.ReadFile(path)
		exists := err == nil
		if err != nil && !os.IsNotExist(err) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, ServiceTuningReadResponse{Supported: true, Target: target, Content: string(body), Exists: exists})
		return
	}
	var req ServiceTuningWriteRequest
	// Cap the POST body so a multi-gigabyte payload can't be streamed
	// straight to disk via os.WriteFile. 64 KiB matches the tinker /
	// php.ini / nginx endpoints in this file.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, ServiceTuningWriteResponse{OK: false, Error: "invalid body: " + err.Error()})
		return
	}
	saveRes, err := serviceops.SaveTuningOverride(name, req.Content, req.Backup)
	if err != nil {
		// Auto-rollback path: the file is back to its pre-save bytes
		// and the service was restarted against those bytes. We still
		// return ok:false so the modal stays open with the error, but
		// the response carries the rolled-back content/exists so the
		// editor can update its baseline.
		switch {
		case errors.Is(err, serviceops.ErrTuningServiceNotInstalled):
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		case errors.Is(err, serviceops.ErrTuningFamilyUnsupported):
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, ServiceTuningWriteResponse{
			OK:         false,
			Error:      err.Error(),
			BackupName: saveRes.BackupName,
			Content:    saveRes.ContentOnDisk,
			Exists:     saveRes.Exists,
			RolledBack: saveRes.RolledBack,
		})
		return
	}
	writeJSON(w, ServiceTuningWriteResponse{
		OK:         true,
		BackupName: saveRes.BackupName,
		Content:    saveRes.ContentOnDisk,
		Exists:     saveRes.Exists,
	})
}

func handleServiceTuningBackups(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !serviceops.ServiceInstalled(name) {
		http.NotFound(w, r)
		return
	}
	list, err := serviceops.ListTuningBackups(name)
	if err != nil {
		http.Error(w, "listing backups: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []serviceops.TuningBackup{}
	}
	writeJSON(w, list)
}

func handleServiceTuningBackupContent(w http.ResponseWriter, r *http.Request, name, backupName string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !serviceops.ServiceInstalled(name) {
		http.NotFound(w, r)
		return
	}
	data, err := serviceops.ReadTuningBackupContent(name, backupName)
	writeBackupContent(w, r, data, err)
}

func handleServiceTuningRestore(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !serviceops.ServiceInstalled(name) {
		http.NotFound(w, r)
		return
	}
	var req ServiceTuningRestoreRequest
	// Always attempt decode regardless of ContentLength. Chunked
	// Transfer-Encoding sets ContentLength to -1, so the previous
	// `> 0` guard silently dropped the backup name and served the
	// newest backup instead of the one the user previewed. An empty
	// body still parses as the zero value via io.EOF, which we
	// accept as "no name, restore newest".
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	if err := dec.Decode(&req); err != nil && err != io.EOF {
		writeJSON(w, ServiceTuningRestoreResponse{OK: false, Error: "invalid body: " + err.Error()})
		return
	}
	list, err := serviceops.ListTuningBackups(name)
	if err != nil {
		writeJSON(w, ServiceTuningRestoreResponse{OK: false, Error: err.Error()})
		return
	}
	if len(list) == 0 {
		writeJSON(w, ServiceTuningRestoreResponse{OK: false, Error: "no backup available"})
		return
	}
	backupName := req.Name
	if backupName == "" {
		backupName = list[0].Name
	} else {
		found := false
		for _, b := range list {
			if b.Name == backupName {
				found = true
				break
			}
		}
		if !found {
			writeJSON(w, ServiceTuningRestoreResponse{OK: false, Error: "backup not found: " + backupName})
			return
		}
	}
	res, err := serviceops.RestoreTuningFromBackup(name, backupName)
	if err != nil {
		// On failure RestoreTuningFromBackup may have auto-rolled
		// back to the pre-restore bytes; the response surfaces both
		// the canonical on-disk content (so the editor refreshes its
		// baseline) and the RolledBack flag so the modal can render
		// a recovery-aware message.
		writeJSON(w, ServiceTuningRestoreResponse{
			OK:         false,
			Error:      err.Error(),
			Restored:   backupName,
			Content:    res.ContentOnDisk,
			RolledBack: res.RolledBack,
		})
		return
	}
	writeJSON(w, ServiceTuningRestoreResponse{
		OK:       true,
		Restored: backupName,
		Content:  res.Content,
	})
}

func handleServiceTuningReset(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	res, err := serviceops.ResetTuningOverride(name)
	if err != nil {
		switch {
		case errors.Is(err, serviceops.ErrTuningServiceNotInstalled):
			http.Error(w, err.Error(), http.StatusNotFound)
		case errors.Is(err, serviceops.ErrTuningFamilyUnsupported):
			http.Error(w, err.Error(), http.StatusBadRequest)
		default:
			writeJSON(w, ServiceTuningResetResponse{
				OK:             false,
				Error:          err.Error(),
				RolledBack:     res.RolledBack,
				AutoBackupName: res.AutoBackupName,
				Content:        res.ContentOnDisk,
				Exists:         res.Exists,
			})
		}
		return
	}
	writeJSON(w, ServiceTuningResetResponse{
		OK:             true,
		AutoBackupName: res.AutoBackupName,
		Content:        res.ContentOnDisk,
		Exists:         res.Exists,
	})
}

func handleServiceAction(w http.ResponseWriter, r *http.Request) {
	// path: /api/services/{name}/start or /api/services/{name}/stop
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/services/"), "/")
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}

	// /config subroutes (backups, restore, reset) sit alongside the
	// existing GET/POST on /config. Domain validation inside each
	// handler keeps the {name} segment from leaking path traversal.
	if len(parts) >= 3 && parts[1] == "config" {
		name := parts[0]
		switch parts[2] {
		case "backups":
			if len(parts) == 3 {
				handleServiceTuningBackups(w, r, name)
				return
			}
			if len(parts) == 4 {
				handleServiceTuningBackupContent(w, r, name, parts[3])
				return
			}
		case "restore":
			if len(parts) == 3 {
				handleServiceTuningRestore(w, r, name)
				return
			}
		case "reset":
			if len(parts) == 3 {
				handleServiceTuningReset(w, r, name)
				return
			}
		}
		http.NotFound(w, r)
		return
	}

	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	name, action := parts[0], parts[1]

	// Allow GET for logs sub-resource
	if action == "logs" {
		writeJSON(w, map[string]string{"logs": serviceRecentLogs("lerd-" + name)})
		return
	}

	// Read-only update-availability check. POST forces a fresh registry
	// fetch (used by the manual "Check for updates" button); GET uses the
	// cached value so snapshot rebuilds stay cheap.
	if action == "updates" {
		var (
			avail *serviceops.UpdateAvailability
			err   error
		)
		if r.Method == http.MethodPost {
			avail, err = refreshServiceUpdateFn(name)
			updates.dropFor("lerd-" + name)
		} else {
			avail, err = checkServiceUpdateFn(name)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, avail)
		return
	}

	// Streaming migration: dump current data, swap data dir, start new image,
	// restore dump. Backups land in ~/.local/share/lerd/backups.
	if action == "migrate" && r.Method == http.MethodPost {
		targetTag := r.URL.Query().Get("tag")
		if targetTag == "" {
			http.Error(w, "tag query parameter required", http.StatusBadRequest)
			return
		}
		avail, err := serviceops.CheckUpdateAvailable(name)
		if err != nil || avail.CurrentImage == "" {
			http.Error(w, "could not resolve current image", http.StatusBadRequest)
			return
		}
		targetImage, err := serviceops.ResolveMigrateTarget(name, avail.CurrentImage, targetTag)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeLine, _ := startNDJSONStream(w, r)
		start := time.Now()
		err = serviceops.MigrateService(name, targetImage, func(ev serviceops.PhaseEvent) { writeLine(ev) })
		if err != nil {
			writeLine(map[string]any{"phase": "error", "error": err.Error()})
		}
		dispatchNotification(notificationForServiceOp("migrate", name, start, err))
		return
	}

	// Streaming rollback: pull the previously-running image and restart.
	if action == "rollback" && r.Method == http.MethodPost {
		writeLine, _ := startNDJSONStream(w, r)
		start := time.Now()
		err := serviceops.RollbackService(name, func(ev serviceops.PhaseEvent) { writeLine(ev) })
		if err != nil {
			writeLine(map[string]any{"phase": "error", "error": err.Error()})
		}
		dispatchNotification(notificationForServiceOp("rollback", name, start, err))
		return
	}

	if action == "reinstall" && r.Method == http.MethodPost {
		resetData := r.URL.Query().Get("resetData") == "true"
		writeLine, _ := startNDJSONStream(w, r)
		start := time.Now()
		err := serviceops.ReinstallService(name, serviceops.ReinstallOptions{ResetData: resetData}, func(ev serviceops.PhaseEvent) { writeLine(ev) })
		if err != nil {
			writeLine(map[string]any{"phase": "error", "error": err.Error()})
		}
		dispatchNotification(notificationForServiceOp("reinstall", name, start, err))
		return
	}

	if action == "ports" && r.Method == http.MethodPost {
		handleServicePorts(w, r, name)
		return
	}

	if action == "shims" && r.Method == http.MethodPost {
		handleServiceShims(w, r, name)
		return
	}

	if action == "update" && r.Method == http.MethodPost {
		targetTag := r.URL.Query().Get("tag")
		var targetImage string
		if targetTag != "" {
			if avail, err := serviceops.CheckUpdateAvailable(name); err == nil && avail.CurrentImage != "" {
				targetImage = serviceops.RetagImage(avail.CurrentImage, targetTag)
			}
		}
		writeLine, _ := startNDJSONStream(w, r)
		start := time.Now()
		err := serviceops.UpdateServiceStreaming(name, targetImage, func(ev serviceops.PhaseEvent) {
			writeLine(ev)
		})
		if err != nil {
			writeLine(map[string]any{"phase": "error", "error": err.Error()})
		}
		dispatchNotification(notificationForServiceOp("update", name, start, err))
		return
	}

	// Tuning override: GET reads the user-editable config file (seeding it on
	// first access), POST saves it and restarts the service so it re-reads.
	if action == "config" && (r.Method == http.MethodGet || r.Method == http.MethodPost) {
		handleServiceTuning(w, r, name)
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// If the name matches a registered custom service, skip the prefix-based
	// per-site routes below — otherwise a custom service named e.g. "stripe-mock"
	// would be routed as a per-site stripe listener and fail with
	// "unsupported action for stripe listener".
	_, customLoadErr := config.LoadCustomService(name)
	isCustom := customLoadErr == nil

	// Handle queue worker services (queue-{sitename})
	if !isCustom && strings.HasPrefix(name, "queue-") {
		siteName := strings.TrimPrefix(name, "queue-")
		if action == "stop" {
			opErr := podman.StopUnit("lerd-queue-" + siteName)
			resp := ServiceActionResponse{
				ServiceResponse: ServiceResponse{Name: name, Status: "inactive", EnvVars: map[string]string{}, QueueSite: siteName},
				OK:              opErr == nil,
			}
			if opErr != nil {
				resp.Error = opErr.Error()
				resp.Status = "active"
			}
			writeJSON(w, resp)
		} else {
			http.Error(w, "unsupported action for queue worker", http.StatusBadRequest)
		}
		return
	}

	// Handle stripe listener services (stripe-{sitename})
	if !isCustom && strings.HasPrefix(name, "stripe-") {
		siteName := strings.TrimPrefix(name, "stripe-")
		if action == "stop" {
			opErr := cli.StripeStopForSite(siteName)
			resp := ServiceActionResponse{
				ServiceResponse: ServiceResponse{Name: name, Status: "inactive", EnvVars: map[string]string{}, StripeListenerSite: siteName},
				OK:              opErr == nil,
			}
			if opErr != nil {
				resp.Error = opErr.Error()
				resp.Status = "active"
			}
			writeJSON(w, resp)
		} else {
			writeJSON(w, ServiceActionResponse{OK: false, Error: "unsupported action for stripe listener"})
		}
		return
	}

	// Handle schedule worker services (schedule-{sitename})
	if !isCustom && strings.HasPrefix(name, "schedule-") {
		siteName := strings.TrimPrefix(name, "schedule-")
		if action == "stop" {
			opErr := cli.StopFrameworkWorker(siteName, "schedule")
			resp := ServiceActionResponse{
				ServiceResponse: ServiceResponse{Name: name, Status: "inactive", EnvVars: map[string]string{}, ScheduleWorkerSite: siteName},
				OK:              opErr == nil,
			}
			if opErr != nil {
				resp.Error = opErr.Error()
				resp.Status = "active"
			}
			writeJSON(w, resp)
		} else {
			writeJSON(w, ServiceActionResponse{OK: false, Error: "unsupported action for schedule worker"})
		}
		return
	}

	// Handle horizon worker services (horizon-{sitename})
	if !isCustom && strings.HasPrefix(name, "horizon-") {
		siteName := strings.TrimPrefix(name, "horizon-")
		if action == "stop" {
			opErr := cli.StopFrameworkWorker(siteName, "horizon")
			resp := ServiceActionResponse{
				ServiceResponse: ServiceResponse{Name: name, Status: "inactive", EnvVars: map[string]string{}, HorizonSite: siteName},
				OK:              opErr == nil,
			}
			if opErr != nil {
				resp.Error = opErr.Error()
				resp.Status = "active"
			}
			writeJSON(w, resp)
		} else {
			writeJSON(w, ServiceActionResponse{OK: false, Error: "unsupported action for horizon worker"})
		}
		return
	}

	// Handle reverb server services (reverb-{sitename})
	if !isCustom && strings.HasPrefix(name, "reverb-") {
		siteName := strings.TrimPrefix(name, "reverb-")
		if action == "stop" {
			opErr := cli.StopFrameworkWorker(siteName, "reverb")
			resp := ServiceActionResponse{
				ServiceResponse: ServiceResponse{Name: name, Status: "inactive", EnvVars: map[string]string{}, ReverbSite: siteName},
				OK:              opErr == nil,
			}
			if opErr != nil {
				resp.Error = opErr.Error()
				resp.Status = "active"
			}
			writeJSON(w, resp)
		} else {
			writeJSON(w, ServiceActionResponse{OK: false, Error: "unsupported action for reverb server"})
		}
		return
	}

	// Custom framework workers: {workerName}-{siteName} or
	// {workerName}-{siteName}-{wtBase} for the worktree variant.
	if action == "stop" {
		if reg3, err3 := config.LoadSites(); err3 == nil {
			for _, s := range reg3.Sites {
				if s.Ignored {
					continue
				}
				fwN3 := s.Framework
				fw3, ok3 := config.GetFrameworkForDir(fwN3, s.Path)
				if !ok3 || fw3.Workers == nil {
					continue
				}
				for wname := range fw3.Workers {
					switch wname {
					case "queue", "schedule", "reverb":
						continue
					}
					prefix := wname + "-" + s.Name
					if name == prefix {
						opErr := cli.WorkerStopForSite(s.Name, s.Path, wname)
						resp := ServiceActionResponse{
							ServiceResponse: ServiceResponse{Name: name, Status: "inactive", EnvVars: map[string]string{}, WorkerSite: s.Name, WorkerName: wname},
							OK:              opErr == nil,
						}
						if opErr != nil {
							resp.Error = opErr.Error()
							resp.Status = "active"
						}
						writeJSON(w, resp)
						return
					}
					if !strings.HasPrefix(name, prefix+"-") {
						continue
					}
					wtBase := strings.TrimPrefix(name, prefix+"-")
					wts, _ := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
					var wtPath string
					for _, wt := range wts {
						if filepath.Base(wt.Path) == wtBase {
							wtPath = wt.Path
							break
						}
					}
					if wtPath == "" {
						continue
					}
					opErr := cli.WorkerStopForSite(s.Name, wtPath, wname)
					resp := ServiceActionResponse{
						ServiceResponse: ServiceResponse{
							Name: name, Status: "inactive", EnvVars: map[string]string{},
							WorkerSite: s.Name, WorkerName: wname, WorkerWorktree: wtBase,
						},
						OK: opErr == nil,
					}
					if opErr != nil {
						resp.Error = opErr.Error()
						resp.Status = "active"
					}
					writeJSON(w, resp)
					return
				}
			}
		}
	}

	// Validate service name — built-in or custom, or an orphan being removed
	if !config.IsDefaultPreset(name) && !(action == "remove" && serviceops.ServiceOrphaned(name)) {
		if _, loadErr := config.LoadCustomService(name); loadErr != nil {
			http.Error(w, "unknown service", http.StatusNotFound)
			return
		}
	}

	unit := "lerd-" + name
	var opErr error

	switch action {
	case "start":
		opErr = serviceops.StartService(name)
	case "stop":
		opErr = serviceops.StopService(name)
	case "restart":
		opErr = serviceops.RestartService(name)
	case "remove":
		removeData := r.URL.Query().Get("removeData") == "true"
		if err := serviceops.RemoveService(name, serviceops.RemoveOptions{RemoveData: removeData}, nil); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
		return
	case "pin":
		if opErr = config.SetServicePinned(name, true); opErr == nil {
			status, _ := podman.UnitStatus(unit)
			if status != "active" {
				opErr = serviceops.StartService(name)
			}
		}
	case "unpin":
		opErr = config.SetServicePinned(name, false)
	default:
		http.NotFound(w, r)
		return
	}

	if opErr != nil {
		writeJSON(w, ServiceActionResponse{
			ServiceResponse: buildServiceResponse(name),
			OK:              false,
			Error:           opErr.Error(),
			Logs:            serviceRecentLogs(unit),
		})
		return
	}

	writeJSON(w, ServiceActionResponse{
		ServiceResponse: buildServiceResponse(name),
		OK:              true,
	})
}

// handleServicePorts sets a service's published host port and (for built-in
// services) its extra published ports in one request, routing both through the
// shared serviceops layer so the Web UI enforces the same validation, guard and
// host-proxy refresh as the CLI and MCP. A nil/zero published_port resets to the
// preset default.
// servicePortsMu serializes port-modal saves so their snapshot/apply/restore
// sequences can't interleave across concurrent requests.
var servicePortsMu sync.Mutex

func handleServicePorts(w http.ResponseWriter, r *http.Request, name string) {
	var body struct {
		PublishedPort  *int           `json:"published_port"`
		PublishedPorts map[string]int `json:"published_ports"`
		ExtraPorts     []string       `json:"extra_ports"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	fail := func(err error) {
		writeJSON(w, ServiceActionResponse{
			ServiceResponse: buildServiceResponse(name),
			OK:              false,
			Error:           err.Error(),
		})
	}
	port := 0
	if body.PublishedPort != nil {
		port = *body.PublishedPort
	}
	apply := func() error {
		if _, err := serviceops.SetPublishedPort(name, port); err != nil {
			return err
		}
		// Secondary published ports keyed by container-internal port (a multi-port
		// service's UI/console mapping). Each moves through the same shared gate.
		for cs, hp := range body.PublishedPorts {
			c, err := strconv.Atoi(cs)
			if err != nil {
				continue
			}
			if _, err := serviceops.SetPublishedPortFor(name, c, hp); err != nil {
				return err
			}
		}
		// Extra ports apply to any preset lerd ships; genuinely custom services
		// declare their ports in their own YAML.
		if config.PresetExists(name) {
			if err := serviceops.SetExtraPorts(name, body.ExtraPorts); err != nil {
				return err
			}
		}
		return nil
	}
	// A modal save applies the primary, secondaries, and extras in sequence.
	// Snapshot first so a failure partway through rolls the whole save back to a
	// consistent state. The lock spans snapshot, apply and restore so two
	// concurrent saves can't interleave and restore each other's wrong baseline.
	servicePortsMu.Lock()
	snapshot, canRestore := serviceops.SnapshotPublishedPorts(name)
	err := apply()
	if err != nil && canRestore {
		_ = serviceops.RestorePublishedPorts(name, snapshot)
	}
	servicePortsMu.Unlock()
	if err != nil {
		fail(err)
		return
	}
	writeJSON(w, ServiceActionResponse{
		ServiceResponse: buildServiceResponse(name),
		OK:              true,
	})
}

// handleServiceShims records the user's decision for one client-tool shim and
// reconciles the shim dir so it takes effect immediately. Mirrors the ports
// handler's request/response shape so the frontend refreshes off the returned
// service state.
func handleServiceShims(w http.ResponseWriter, r *http.Request, name string) {
	var body struct {
		Tool    string `json:"tool"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Tool == "" {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	// A shared same-family tool is managed only from its owning service, so a
	// toggle from a non-owner is rejected (its toggle is disabled in the UI).
	if owner := shims.ToolOwner(body.Tool); owner != "" && owner != name {
		writeJSON(w, ServiceActionResponse{
			ServiceResponse: buildServiceResponse(name),
			OK:              false,
			Error:           fmt.Sprintf("%s is provided by %s; manage it there", body.Tool, owner),
		})
		return
	}
	if err := shims.Set(body.Tool, body.Enabled); err != nil {
		writeJSON(w, ServiceActionResponse{
			ServiceResponse: buildServiceResponse(name),
			OK:              false,
			Error:           err.Error(),
		})
		return
	}
	writeJSON(w, ServiceActionResponse{
		ServiceResponse: buildServiceResponse(name),
		OK:              true,
	})
}

// ensureServiceQuadlet writes the unit file for a default-preset service.
// Delegates to serviceops so install + runtime + MCP all generate the same
// quadlet (and re-materialise file mounts like mysql's lerd.cnf).
func ensureServiceQuadlet(name string) error {
	return serviceops.EnsureDefaultPresetQuadlet(name)
}

// ensureCustomServiceQuadlet writes the quadlet for a custom service and reloads systemd.
func ensureCustomServiceQuadlet(svc *config.CustomService) error {
	return serviceops.EnsureCustomServiceQuadlet(svc)
}

func primaryDomains(sites []config.Site) []string {
	var out []string
	for _, s := range sites {
		out = append(out, s.PrimaryDomain())
	}
	return out
}

// serviceRecentLogs is implemented per-platform in logs_linux.go / logs_darwin.go.

// VersionResponse is the response for GET /api/version.
type VersionResponse struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	HasUpdate bool   `json:"has_update"`
	Changelog string `json:"changelog,omitempty"`
}

func handleVersion(w http.ResponseWriter, r *http.Request, currentVersion string) {
	check := lerdUpdate.CachedUpdateCheck
	if r.URL.Query().Get("refresh") != "" {
		// An explicit user-initiated check bypasses the 24h cache for a live answer.
		check = lerdUpdate.ForceUpdateCheck
	}
	info, _ := check(currentVersion)
	writeJSON(w, buildVersionResponse(currentVersion, info))
}

// buildVersionResponse builds the wire payload for /api/version. The
// dashboard banner template already prepends "v" so the Latest field
// must be stripped of any leading v from the GitHub tag, otherwise
// users see "vv1.20.0" in the banner.
func buildVersionResponse(currentVersion string, info *lerdUpdate.UpdateInfo) VersionResponse {
	resp := VersionResponse{Current: currentVersion}
	if info != nil {
		resp.Latest = lerdUpdate.StripV(info.LatestVersion)
		resp.HasUpdate = true
		resp.Changelog = info.Changelog
	}
	return resp
}

func handlePHPVersions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, installedPHPVersionsFor(nativeRuntimeActive()))
}

func installedPHPVersionsFor(native bool) []string {
	return installedPHPVersions(native,
		func() []string { v, _ := phpPkg.ListInstalled(); return v },
		nativephp.ListInstalled)
}

func handleNodeVersions(w http.ResponseWriter, _ *http.Request) {
	versions := lerdNode.ListInstalled()
	if versions == nil {
		versions = []string{}
	}
	writeJSON(w, versions)
}

func handleSiteFavicon(w http.ResponseWriter, r *http.Request) {
	// path: /api/sites/{domain}/favicon
	domain := strings.TrimPrefix(r.URL.Path, "/api/sites/")
	domain = strings.TrimSuffix(domain, "/favicon")

	site, err := config.FindSiteByDomain(domain)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	path := siteinfo.DetectFavicon(site.Path, site.PublicDir, site.Framework, nil, false)
	if path == "" {
		http.NotFound(w, r)
		return
	}

	http.ServeFile(w, r, path)
}

// handleSiteEnv dispatches the per-site .env endpoint. GET returns the raw
// contents (or empty body for missing files), PUT replaces them with an
// optional pre-overwrite backup. POST and other methods are rejected so
// future shared dispatch does not accidentally widen the contract.
//
//	GET /api/sites/{domain}/env[?branch=<sanitized>]
//	PUT /api/sites/{domain}/env[?branch=<sanitized>]
func handleSiteEnv(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleSiteEnvRead(w, r)
	case http.MethodPut:
		handleSiteEnvWrite(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func handleSiteEnvRead(w http.ResponseWriter, r *http.Request) {
	domain := strings.TrimPrefix(r.URL.Path, "/api/sites/")
	domain = strings.TrimSuffix(domain, "/env")

	site, err := config.FindSiteByDomain(domain)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	dir, envFile, ok := resolveEnvTarget(w, r, site)
	if !ok {
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	data, err := os.ReadFile(filepath.Join(dir, envFile))
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		http.Error(w, "reading "+envFile+": "+err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(data)
}

// SiteEnvWriteRequest is the JSON body for PUT /api/sites/{domain}/env.
type SiteEnvWriteRequest struct {
	Content string `json:"content"`
	Backup  bool   `json:"backup"`
}

// SiteEnvWriteResponse is the JSON response for PUT /api/sites/{domain}/env.
type SiteEnvWriteResponse struct {
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	BackupPath string `json:"backup_path,omitempty"`
}

func handleSiteEnvWrite(w http.ResponseWriter, r *http.Request) {
	domain := strings.TrimPrefix(r.URL.Path, "/api/sites/")
	domain = strings.TrimSuffix(domain, "/env")

	site, err := config.FindSiteByDomain(domain)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	dir, envFile, ok := resolveEnvTarget(w, r, site)
	if !ok {
		return
	}

	var body SiteEnvWriteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		writeJSON(w, SiteEnvWriteResponse{OK: false, Error: "invalid body: " + err.Error()})
		return
	}

	res, err := envCfgFile(dir, envFile).Save(body.Content, cfgedit.SaveOpts{Backup: body.Backup})
	if err != nil {
		writeJSON(w, SiteEnvWriteResponse{OK: false, Error: err.Error()})
		return
	}
	if !res.OK {
		writeJSON(w, SiteEnvWriteResponse{OK: false, Error: res.Error})
		return
	}
	writeJSON(w, SiteEnvWriteResponse{OK: true, BackupPath: res.BackupName})
}

// envCfgFile builds the cfgedit.File for one of a site's env files. Env files
// are not behind any include glob, so backups and write-staging share the
// project dir; backups are named "{envFile}.bkp.{ts}".
func envCfgFile(dir, envFile string) cfgedit.File {
	// envFile may be nested (CakePHP config/.env), so the backup dir is the
	// file's own dir and the name is its base. Keying BkpDir/BkpName off the
	// joined path keeps backups next to the file and listable; a root .env
	// still resolves to BkpDir=dir, BkpName=.env as before.
	full := filepath.Join(dir, envFile)
	return cfgedit.File{
		Path:    full,
		BkpDir:  filepath.Dir(full),
		BkpName: filepath.Base(full),
	}
}

// envFileRe matches the names of env files the UI is willing to expose for
// editing. The user-facing dropdown also runs filenames through this regex.
// Backup files like ".env.20260528-103045" never match because the suffix
// must start with a letter, and lerd's own ".env.before_lerd" is explicitly
// excluded so it stays out of the editor.
var envFileRe = regexp.MustCompile(`^\.env(\.[A-Za-z][A-Za-z0-9_-]*)?$`)

var envExcludedFiles = map[string]bool{
	".env.before_lerd": true,
}

// envFileFromQuery extracts the ?file= parameter and validates it. An empty
// ?file= defaults to the framework's declared env file. That file is always
// allowed even when it lives in a subdirectory (CakePHP config/.env), which
// envFileRe rejects; every other name must be a root dotenv variant.
func envFileFromQuery(r *http.Request, defaultFile string) (string, bool) {
	f := r.URL.Query().Get("file")
	if f == "" {
		return defaultFile, true
	}
	if f == defaultFile {
		return f, true
	}
	if envExcludedFiles[f] || !envFileRe.MatchString(f) {
		return "", false
	}
	return f, true
}

// resolveEnvTarget resolves the branch directory and the target env file for a
// site env request, shared by all five /env endpoints so they agree on the file
// set. It writes the error and returns ok=false when the branch dir is unknown
// (404) or the framework has no editable dotenv / the file is invalid (400).
func resolveEnvTarget(w http.ResponseWriter, r *http.Request, site *config.Site) (dir, envFile string, ok bool) {
	branch := r.URL.Query().Get("branch")
	ensureWorktreeEnvIfBranch(site, branch)
	dir = resolveSitePath(site, branch)
	if dir == "" {
		http.NotFound(w, r)
		return "", "", false
	}
	def, has := frameworkEnvFile(site.Framework, dir)
	if !has {
		http.Error(w, "invalid file", http.StatusBadRequest)
		return "", "", false
	}
	envFile, ok = envFileFromQuery(r, def)
	if !ok {
		http.Error(w, "invalid file", http.StatusBadRequest)
		return "", "", false
	}
	return dir, envFile, true
}

// listEnvFiles enumerates the project's editable env files in dir. The
// framework's declared file appears first; the rest are alphabetical.
func listEnvFiles(frameworkName, dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := []string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if envExcludedFiles[name] || !envFileRe.MatchString(name) {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)

	primary, ok := frameworkEnvFile(frameworkName, dir)
	if !ok {
		// Framework has no editable dotenv (WordPress, Magento): read/write/
		// backup all 400, so /env/files must not list root dotenvs either.
		return nil, nil
	}
	// The root scan only sees names envFileRe accepts, so it misses a declared
	// file that is nested (CakePHP config/.env) or simply named something else.
	// Surface it whenever it is on disk, then hoist it: the file the framework
	// actually reads is the one to pre-select, and the rest stay alphabetical.
	scanned := false
	for i, n := range out {
		if n == primary {
			out = append(out[:i], out[i+1:]...)
			scanned = true
			break
		}
	}
	if !scanned {
		if info, statErr := os.Stat(filepath.Join(dir, primary)); statErr != nil || info.IsDir() {
			return out, nil
		}
	}
	return append([]string{primary}, out...), nil
}

// SiteEnvBackup is one row in the GET /api/sites/{domain}/env/backups list.
// It aliases cfgedit.Backup so the env editor shares the edit service's shape.
type SiteEnvBackup = cfgedit.Backup

func handleSiteEnvBackupContent(w http.ResponseWriter, r *http.Request, site *config.Site, name string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dir, envFile, ok := resolveEnvTarget(w, r, site)
	if !ok {
		return
	}
	data, err := envCfgFile(dir, envFile).ReadBackup(name)
	writeBackupContent(w, r, data, err)
}

func handleSiteEnvBackups(w http.ResponseWriter, r *http.Request, site *config.Site) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dir, envFile, ok := resolveEnvTarget(w, r, site)
	if !ok {
		return
	}
	list, err := envCfgFile(dir, envFile).ListBackups()
	if err != nil {
		http.Error(w, "listing backups: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []cfgedit.Backup{}
	}
	writeJSON(w, list)
}

func handleSiteEnvFiles(w http.ResponseWriter, r *http.Request, site *config.Site) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	branch := r.URL.Query().Get("branch")
	ensureWorktreeEnvIfBranch(site, branch)
	dir := resolveSitePath(site, branch)
	if dir == "" {
		http.NotFound(w, r)
		return
	}
	files, err := listEnvFiles(site.Framework, dir)
	if err != nil {
		http.Error(w, "listing env files: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if files == nil {
		files = []string{}
	}
	writeJSON(w, files)
}

// SiteEnvProposeResponse previews inserting the .env.example keys a site's env
// file is missing. Current and Merged feed a diff editor; Added lists the keys
// the merge inserts, Required/Optional the doctor's classification so the UI can
// offer to also pull in the optional (has-a-code-default) keys. Every slice is
// non-nil so the client can render without null guards.
type SiteEnvProposeResponse struct {
	File       string                `json:"file"`
	Current    string                `json:"current"`
	Merged     string                `json:"merged"`
	Added      []string              `json:"added"`
	AddedLines []int                 `json:"addedLines"`
	Required   []string              `json:"required"`
	Optional   []string              `json:"optional"`
	Entries    []SiteEnvProposeEntry `json:"entries"`
}

// SiteEnvProposeEntry is one missing example key with the value that would be
// written for it (verbatim from .env.example) and whether the app requires it,
// so the UI can list every candidate key with its value for the user to pick.
type SiteEnvProposeEntry struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	Required bool   `json:"required"`
}

// handleSiteEnvPropose returns a proposed .env that inserts the framework env
// file's missing example keys next to their neighbours. It targets the
// framework-resolved env file (the same one the env_drift check inspects), so
// ?file is not honoured; ?branch selects a worktree, ?optional=1 also pulls in
// the keys the app reads with a code default.
func handleSiteEnvPropose(w http.ResponseWriter, r *http.Request, site *config.Site) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	branch := r.URL.Query().Get("branch")
	ensureWorktreeEnvIfBranch(site, branch)
	dir := resolveSitePath(site, branch)
	if dir == "" {
		http.NotFound(w, r)
		return
	}

	// GetFrameworkForDir, like the Env tab's own resolver: GetFramework returns
	// the Go built-in and ignores the versioned store yaml, so it would propose
	// against a different file than the one the tab has open and the banner
	// (gated on the two agreeing) could never appear.
	var fw *config.Framework
	if f, ok := config.GetFrameworkForDir(site.Framework, dir); ok {
		fw = f
	}
	prop, ok := sitedoctor.ProposeEnvMerge(dir, fw)
	if !ok {
		writeJSON(w, SiteEnvProposeResponse{File: ".env", Added: []string{}, AddedLines: []int{}, Required: []string{}, Optional: []string{}, Entries: []SiteEnvProposeEntry{}})
		return
	}

	values := envfile.ExampleValues(prop.ExampleContent)
	entries := make([]SiteEnvProposeEntry, 0, len(prop.Required)+len(prop.Optional))
	for _, k := range prop.Required {
		entries = append(entries, SiteEnvProposeEntry{Key: k, Value: values[k], Required: true})
	}
	for _, k := range prop.Optional {
		entries = append(entries, SiteEnvProposeEntry{Key: k, Value: values[k], Required: false})
	}

	// ?keys=A,B stages exactly the picked keys (intersected with the missing
	// set so the caller can't inject arbitrary example lines); without it we
	// fall back to all required keys, plus the optional ones when ?optional=1.
	include := make(map[string]bool, len(prop.Required)+len(prop.Optional))
	if sel := r.URL.Query().Get("keys"); sel != "" {
		missing := make(map[string]bool, len(entries))
		for _, e := range entries {
			missing[e.Key] = true
		}
		for _, k := range strings.Split(sel, ",") {
			if k = strings.TrimSpace(k); missing[k] {
				include[k] = true
			}
		}
	} else {
		for _, k := range prop.Required {
			include[k] = true
		}
		if r.URL.Query().Get("optional") == "1" {
			for _, k := range prop.Optional {
				include[k] = true
			}
		}
	}
	res := envfile.MergeMissing(prop.ExampleContent, prop.EnvContent, include)

	addedLines := res.AddedLines
	if addedLines == nil {
		addedLines = []int{}
	}
	writeJSON(w, SiteEnvProposeResponse{
		File:       prop.EnvFile,
		Current:    prop.EnvContent,
		Merged:     res.Merged,
		Added:      nonNilStrings(res.Added),
		AddedLines: addedLines,
		Required:   nonNilStrings(prop.Required),
		Optional:   nonNilStrings(prop.Optional),
		Entries:    entries,
	})
}

// nonNilStrings returns s unchanged unless it is nil, in which case it returns
// an empty slice so JSON encodes [] rather than null.
func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// SiteEnvRestoreRequest carries the previewed backup name so the restore
// applies the exact bytes the user saw, not whatever is newest at accept time.
type SiteEnvRestoreRequest struct {
	Name string `json:"name"`
}

// SiteEnvRestoreResponse is the JSON body returned by POST /env/restore.
type SiteEnvRestoreResponse struct {
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	Restored string `json:"restored,omitempty"`
	Content  string `json:"content,omitempty"`
}

func handleSiteEnvRestore(w http.ResponseWriter, r *http.Request, site *config.Site) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dir, envFile, ok := resolveEnvTarget(w, r, site)
	if !ok {
		return
	}
	// Always attempt the decode: an empty body parses as the zero value via
	// io.EOF, which Restore treats as "restore newest". A previewed name is
	// validated against the live backup list inside Restore.
	var req SiteEnvRestoreRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	if err := dec.Decode(&req); err != nil && err != io.EOF {
		writeJSON(w, SiteEnvRestoreResponse{OK: false, Error: "invalid body: " + err.Error()})
		return
	}
	res, err := envCfgFile(dir, envFile).Restore(req.Name, nil)
	if err != nil {
		writeJSON(w, SiteEnvRestoreResponse{OK: false, Error: err.Error()})
		return
	}
	writeJSON(w, SiteEnvRestoreResponse(res))
}

// handleLANQR serves a QR code PNG for the LAN share URL of a site or one
// of its worktrees.
// Path: /api/lan-qr/{domain}[?branch=<sanitized>]
func handleLANQR(w http.ResponseWriter, r *http.Request) {
	domain := strings.TrimPrefix(r.URL.Path, "/api/lan-qr/")
	site, err := config.FindSiteByDomain(domain)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	port := site.LANPort
	if branch := r.URL.Query().Get("branch"); branch != "" {
		entry, found, err := config.FindWorktreeLAN(site.Name, branch)
		if err != nil || !found {
			http.NotFound(w, r)
			return
		}
		port = entry.Port
	}
	if port == 0 {
		http.NotFound(w, r)
		return
	}
	shareURL := cli.LANShareURL(port)
	if shareURL == "" {
		http.NotFound(w, r)
		return
	}
	png, err := qrcode.Encode(shareURL, qrcode.Medium, 160)
	if err != nil {
		http.Error(w, "qr encode: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "qr.png", time.Time{}, bytes.NewReader(png))
}

// handlePublicQR serves a QR code PNG for the public (reverse-proxy) share URL
// of a site or one of its worktrees.
// Path: /api/public-qr/{domain}[?branch=<branch>]
func handlePublicQR(w http.ResponseWriter, r *http.Request) {
	domain := strings.TrimPrefix(r.URL.Path, "/api/public-qr/")
	site, err := config.FindSiteByDomain(domain)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	base := cli.PublicBaseDomain()
	if base == "" {
		http.NotFound(w, r)
		return
	}
	var shareURL string
	if branch := r.URL.Query().Get("branch"); branch != "" {
		domain, err := siteops.CheckoutDomain(site, branch)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		shareURL = cli.PublicCheckoutURL(site.Name, branch, domain, base)
	} else {
		shareURL = config.PublicShareURL(config.PublicShareHost(site.Name, base))
	}
	if shareURL == "" {
		http.NotFound(w, r)
		return
	}
	png, err := qrcode.Encode(shareURL, qrcode.Medium, 160)
	if err != nil {
		http.Error(w, "qr encode: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "qr.png", time.Time{}, bytes.NewReader(png))
}

// handleShareTools reports the supported tunnel tools, which are installed,
// and what the auto pick would use, so the share menu can render its entries.
// A POST records the answer to the base-domain question.
func handleShareTools(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var body struct {
			BaseDomain string `json:"base_domain"`
			Remember   bool   `json:"remember"`
			// NgrokToken is only present when the token form was submitted, so
			// a base-domain save cannot clear a stored token by omitting it.
			NgrokToken *string `json:"ngrok_token"`
			// NgrokArgs rides along with the token form, and is optional in the
			// same way: absent means "leave the stored flags alone".
			NgrokArgs *string `json:"ngrok_args"`
			// PublicBaseDomain is only present when the public-share base form
			// was submitted, for the same reason.
			PublicBaseDomain *string `json:"public_base_domain"`
			// Tool and Options save the settings of a plugin's share tool; a
			// key left out of Options keeps its stored value.
			Tool    string            `json:"tool"`
			Options map[string]string `json:"options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, SiteActionResponse{Error: "invalid request body"})
			return
		}
		if body.Options != nil {
			if err := cli.SetShareToolOptions(body.Tool, body.Options); err != nil {
				writeJSON(w, SiteActionResponse{Error: err.Error()})
				return
			}
			writeJSON(w, SiteActionResponse{OK: true})
			return
		}
		if body.PublicBaseDomain != nil {
			if _, err := cli.SetPublicBaseDomain(*body.PublicBaseDomain); err != nil {
				writeJSON(w, SiteActionResponse{Error: err.Error()})
				return
			}
			writeJSON(w, SiteActionResponse{OK: true})
			return
		}
		if body.NgrokArgs != nil {
			if err := cli.SetShareNgrokArgs(*body.NgrokArgs); err != nil {
				writeJSON(w, SiteActionResponse{Error: err.Error()})
				return
			}
			if body.NgrokToken == nil {
				writeJSON(w, SiteActionResponse{OK: true})
				return
			}
		}
		if body.NgrokToken != nil {
			if err := cli.SetShareNgrokToken(*body.NgrokToken); err != nil {
				writeJSON(w, SiteActionResponse{Error: err.Error()})
				return
			}
			writeJSON(w, SiteActionResponse{OK: true})
			return
		}
		if err := cli.SetShareBaseDomain(body.BaseDomain, body.Remember); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	}
	writeJSON(w, cli.ShareTools())
}

// handleTunnelQR serves a QR code PNG of the site's public tunnel URL, the
// tunnel twin of handleLANQR.
func handleTunnelQR(w http.ResponseWriter, r *http.Request) {
	domain := strings.TrimPrefix(r.URL.Path, "/api/tunnel-qr/")
	site, err := config.FindSiteByDomain(domain)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	tunnel, ok := cli.TunnelStatus(site.Name, r.URL.Query().Get("branch"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	png, err := qrcode.Encode(tunnel.URL, qrcode.Medium, 160)
	if err != nil {
		http.Error(w, "qr encode: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "qr.png", time.Time{}, bytes.NewReader(png))
}

// handleDashboardQR serves a QR code PNG encoding the dashboard's own LAN URL
// (http://<lan-ip>:7073) so a phone can scan straight into the remote
// dashboard. Only meaningful while LAN exposure is on; 404 otherwise.
func handleDashboardQR(w http.ResponseWriter, r *http.Request) {
	cfg, _ := config.LoadGlobal()
	if cfg == nil || !cfg.LAN.Exposed {
		http.NotFound(w, r)
		return
	}
	ip := lanip.Primary()
	if ip == "" {
		http.NotFound(w, r)
		return
	}
	png, err := qrcode.Encode("http://"+ip+":7073", qrcode.Medium, 160)
	if err != nil {
		http.Error(w, "qr encode: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "qr.png", time.Time{}, bytes.NewReader(png))
}

// SiteNginxBackup is the backup metadata the frontend's restore dropdown
// consumes. It aliases cfgedit.Backup so the site, global-nginx, and php.ini
// editors all surface the same shape from the shared edit service.
type SiteNginxBackup = cfgedit.Backup

// SiteNginxReadResponse is the JSON returned by GET /api/sites/{domain}/nginx.
// Exists distinguishes a real saved override from the seeded template the
// handler hands back when the file is missing; the frontend uses this to
// hide the "back up the current file first" checkbox on first save since
// there's nothing on disk yet to protect.
type SiteNginxReadResponse struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Exists  bool   `json:"exists"`
}

// SiteNginxWriteRequest is the JSON body for POST /api/sites/{domain}/nginx.
type SiteNginxWriteRequest struct {
	Content string `json:"content"`
	Backup  bool   `json:"backup"`
}

// SiteNginxWriteResponse is the JSON response for POST /api/sites/{domain}/nginx.
// ValidationOutput carries the captured `nginx -t` stdout+stderr when the
// pre-flight validation step ran (whether it passed or failed) so the modal
// can show the user exactly which directive / line nginx complained about.
// Content/Exists round-trip the canonical post-write state so the client
// can refresh its `original` baseline even on the reload-failure path
// (file already landed on disk, just the runtime reload step failed).
type SiteNginxWriteResponse struct {
	OK               bool   `json:"ok"`
	Error            string `json:"error,omitempty"`
	BackupName       string `json:"backup_name,omitempty"`
	ValidationOutput string `json:"validation_output,omitempty"`
	Content          string `json:"content,omitempty"`
	Exists           bool   `json:"exists,omitempty"`
}

// SiteNginxRestoreRequest is the JSON body for POST /api/sites/{d}/nginx/restore.
// The frontend always loads a specific backup and previews its diff before
// the user accepts, so we require the caller to name the backup it
// rendered; otherwise a concurrent save creating a NEWER backup between
// modal-open and accept would silently swap the live file with bytes the
// user never saw and consume the wrong file. Empty name means "newest"
// for tooling that doesn't have a preview UI.
type SiteNginxRestoreRequest struct {
	Name string `json:"name"`
}

// SiteNginxRestoreResponse is the JSON response for POST /api/sites/{domain}/nginx/restore.
type SiteNginxRestoreResponse struct {
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	Restored string `json:"restored,omitempty"`
	Content  string `json:"content,omitempty"`
}

// nginxScopeParam reads the ?scope= query param. Absent means the server-scope
// override, so older clients and bookmarked URLs keep hitting the same file.
func nginxScopeParam(w http.ResponseWriter, r *http.Request) (siteops.NginxScope, bool) {
	scope, err := siteops.ParseNginxScope(r.URL.Query().Get("scope"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", false
	}
	return scope, true
}

// handleSiteNginx reads (GET) or saves (POST) a site's custom.d nginx override.
// The override is bind-mounted into lerd-nginx and included at the end of the
// site's server block; saving reloads nginx so the change takes effect. The
// domain is validated against the registered sites, which also blocks any path
// traversal via the {domain} segment.
func handleSiteNginx(w http.ResponseWriter, r *http.Request, domain string) {
	if _, err := siteops.SiteForDomain(domain); err != nil {
		http.Error(w, "site not found", http.StatusNotFound)
		return
	}
	scope, ok := nginxScopeParam(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		got, err := siteops.ReadCustomNginx(domain, scope)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, SiteNginxReadResponse{Path: got.Path, Content: got.Body, Exists: got.Exists})
		return
	}
	var req SiteNginxWriteRequest
	// Cap the POST body so a multi-gigabyte payload can't stream straight to
	// disk. 64 KiB matches the tinker / php.ini / global nginx endpoints.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, SiteNginxWriteResponse{OK: false, Error: "invalid body: " + err.Error()})
		return
	}
	res, err := siteops.SaveCustomNginx(domain, scope, req.Content, req.Backup)
	if err != nil {
		writeJSON(w, SiteNginxWriteResponse{OK: false, Error: err.Error()})
		return
	}
	writeJSON(w, SiteNginxWriteResponse(res))
}

// handleSiteNginxBackups lists the per-site nginx override backups for the
// domain, newest first. Mirrors handleSiteEnvBackups.
func handleSiteNginxBackups(w http.ResponseWriter, r *http.Request, domain string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, err := siteops.SiteForDomain(domain); err != nil {
		http.NotFound(w, r)
		return
	}
	scope, ok := nginxScopeParam(w, r)
	if !ok {
		return
	}
	list, err := siteops.ListCustomNginxBackups(domain, scope)
	if err != nil {
		http.Error(w, "listing backups: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []SiteNginxBackup{}
	}
	writeJSON(w, list)
}

// handleSiteNginxBackupContent serves the raw bytes of a single backup so the
// restore modal can show a diff before the user accepts. Mirrors the env
// backup-content handler.
func handleSiteNginxBackupContent(w http.ResponseWriter, r *http.Request, domain, name string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, err := siteops.SiteForDomain(domain); err != nil {
		http.NotFound(w, r)
		return
	}
	scope, ok := nginxScopeParam(w, r)
	if !ok {
		return
	}
	data, err := siteops.ReadCustomNginxBackup(domain, scope, name)
	writeBackupContent(w, r, data, err)
}

// SiteNginxResetResponse is the JSON returned by POST /api/sites/{d}/nginx/reset.
type SiteNginxResetResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// handleSiteNginxReset deletes the per-site nginx override file so the
// generated vhost falls back to the bundled defaults (the include glob
// silently expands to nothing when no file matches). Backups are
// intentionally preserved in custom.d.bkp/ so a Restore can recover from
// an accidental reset. Skips the nginx reload when the file was already
// missing because there is genuinely nothing for nginx to re-read in
// that case and the round-trip via podman exec is wasted.
func handleSiteNginxReset(w http.ResponseWriter, r *http.Request, domain string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, err := siteops.SiteForDomain(domain); err != nil {
		http.NotFound(w, r)
		return
	}
	scope, ok := nginxScopeParam(w, r)
	if !ok {
		return
	}
	if err := siteops.ResetCustomNginx(domain, scope); err != nil {
		writeJSON(w, SiteNginxResetResponse{OK: false, Error: err.Error()})
		return
	}
	writeJSON(w, SiteNginxResetResponse{OK: true})
}

// handleSiteNginxRestore restores a specific backup over the current
// override, reloads nginx, and only then removes the backup. Taking the
// backup name from the request body (rather than picking newest server-
// side) eliminates the preview-vs-action race: the frontend always
// loaded a specific backup's bytes and showed a diff for THAT one, so
// the server must restore the same file the user just inspected.
// Deferring the backup deletion until AFTER the reload succeeds means a
// failed reload leaves the recovery copy intact for the user to retry.
func handleSiteNginxRestore(w http.ResponseWriter, r *http.Request, domain string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, err := siteops.SiteForDomain(domain); err != nil {
		http.NotFound(w, r)
		return
	}
	scope, ok := nginxScopeParam(w, r)
	if !ok {
		return
	}
	var req SiteNginxRestoreRequest
	// Body is optional (empty name means newest); only a malformed envelope
	// is refused.
	if r.ContentLength > 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
			writeJSON(w, SiteNginxRestoreResponse{OK: false, Error: "invalid body: " + err.Error()})
			return
		}
	}
	res, err := siteops.RestoreCustomNginx(domain, scope, req.Name)
	if err != nil {
		writeJSON(w, SiteNginxRestoreResponse{OK: false, Error: err.Error()})
		return
	}
	writeJSON(w, SiteNginxRestoreResponse(res))
}

// nginxHttpTemplate seeds the global http-level override editor when no file
// exists yet. Loaded inside http{}; a lerd default of the same name is
// commented out of nginx.conf on save so nginx sees no duplicate.
const nginxHttpTemplate = `# Lerd global nginx http-level overrides.
#
# Loaded inside the http { } block. Anything you set here replaces lerd's own
# default for that directive. Lerd never overwrites this file; saving reloads
# nginx. Note client_max_body_size already defaults to 0 (unlimited).

# client_max_body_size 100m;
# gzip on;
# gzip_types text/plain application/json application/javascript text/css;
# proxy_buffers 8 16k;
# proxy_buffer_size 32k;
`

// SiteActionResponse is returned by POST /api/sites/{domain}/secure|unsecure.
type SiteActionResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// Warning carries a change the user should know about but that did not fail
	// the action: a PHP version clamped to the framework's range, or a target
	// image that never built part of the declared extension set.
	Warning string `json:"warning,omitempty"`
	// Message is a success summary worth showing, like git's last line after a pull.
	Message string `json:"message,omitempty"`
}

// handlePHPExtensions reports what a PHP version's image actually carries: its
// own `php -m`, plus the declared extension/package sets measured against it.
// Reading php -m starts a container, so it is cached against the image ID in
// phpsets and only paid for when someone opens the tab.
func handlePHPExtensions(w http.ResponseWriter, r *http.Request, version string) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	report, err := phpsets.ModulesReport(cfg, version)
	if err != nil {
		// The sets are still worth reporting when only php -m failed.
		writeJSON(w, map[string]any{"ok": true, "report": report, "modules_error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "report": report})
}

// phpSwitchWarning renders what the dashboard should tell the user about a PHP
// switch that succeeded but did not do exactly what they asked, so the dropdown
// never silently lands a site on an image missing its extensions.
func phpSwitchWarning(res siteops.PHPVersionResult) string {
	var parts []string
	if res.Demoted {
		parts = append(parts, fmt.Sprintf("FrankenPHP has no image for PHP %s, so the site was switched to FPM.", res.Version))
	}
	switch {
	case res.NotInstalled && res.Native:
		parts = append(parts, fmt.Sprintf("PHP %s has no native build yet. Install it from System → PHP.", res.Version))
	case res.NotInstalled:
		parts = append(parts, fmt.Sprintf("PHP %s has no image yet. Run 'lerd php:rebuild %s' to build it.", res.Version, res.Version))
	case res.Stale:
		parts = append(parts, fmt.Sprintf("The PHP %s image predates your custom extensions and packages. Run 'lerd php:rebuild %s' to bring it up to date.", res.Version, res.Version))
	case len(res.Missing) > 0:
		parts = append(parts, fmt.Sprintf("PHP %s cannot load: %s. They did not build on this version, and a rebuild will not change that.",
			res.Version, strings.Join(res.Missing, ", ")))
	}
	return strings.Join(parts, " ")
}

// applyDomainChange finishes a dashboard domain add, edit or remove once the
// registry holds the new list, logging what could not follow it.
func applyDomainChange(w http.ResponseWriter, site *config.Site, oldPrimary string) {
	warnings, err := grouping.ApplyDomainChange(site, oldPrimary)
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: err.Error()})
		return
	}
	for _, warning := range warnings {
		fmt.Fprintf(os.Stderr, "lerd-ui: %v\n", warning)
	}
	writeJSON(w, SiteActionResponse{OK: true})
}

// unpauseSite is the seam the unpause action resumes a site through.
var unpauseSite = cli.UnpauseSite

// siteForAction resolves the site an action names. Unpause comes from the
// paused page, which any host nginx serves the site on may show, a wildcard
// subdomain's included.
func siteForAction(action, domain string) (*config.Site, error) {
	if action == "unpause" {
		return config.FindSiteServingHost(domain)
	}
	return config.FindSiteByDomain(domain)
}

func handleSiteAction(w http.ResponseWriter, r *http.Request) {
	// path: /api/sites/{domain}/secure or /api/sites/{domain}/unsecure
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/sites/"), "/")
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	domain := parts[0]
	// Commands subroutes have more than two segments
	// (/api/sites/{d}/commands and /api/sites/{d}/commands/{name}/run).
	if commandRoute(w, r, domain, parts[1:]) {
		return
	}
	if doctorRoute(w, r, domain, parts[1:]) {
		return
	}
	if statsRoute(w, r, domain, parts[1:]) {
		return
	}
	if buildRoute(w, r, domain, parts[1:]) {
		return
	}
	if analyticsRoute(w, r, domain, parts[1:]) {
		return
	}
	// /nginx subroutes (backups, restore) sit alongside the GET/POST on
	// /nginx. The domain validation inside each handler closes the path
	// traversal vector that the {domain} segment would otherwise open.
	if len(parts) >= 3 && parts[1] == "nginx" {
		switch parts[2] {
		case "backups":
			if len(parts) == 3 {
				handleSiteNginxBackups(w, r, domain)
				return
			}
			if len(parts) == 4 {
				handleSiteNginxBackupContent(w, r, domain, parts[3])
				return
			}
		case "restore":
			if len(parts) == 3 {
				handleSiteNginxRestore(w, r, domain)
				return
			}
		case "reset":
			if len(parts) == 3 {
				handleSiteNginxReset(w, r, domain)
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	// /env subroutes (backups, restore) sit alongside the GET/PUT on /env.
	if len(parts) >= 3 && parts[1] == "env" {
		site, err := config.FindSiteByDomain(domain)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		switch parts[2] {
		case "files":
			if len(parts) == 3 {
				handleSiteEnvFiles(w, r, site)
				return
			}
		case "propose":
			if len(parts) == 3 {
				handleSiteEnvPropose(w, r, site)
				return
			}
		case "backups":
			if len(parts) == 3 {
				handleSiteEnvBackups(w, r, site)
				return
			}
			if len(parts) == 4 {
				handleSiteEnvBackupContent(w, r, site, parts[3])
				return
			}
		case "restore":
			if len(parts) == 3 {
				handleSiteEnvRestore(w, r, site)
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	action := parts[1]
	if action == "editor:open" && !isLocalControlRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	// Favicon is a GET endpoint served separately.
	if action == "favicon" {
		handleSiteFavicon(w, r)
		return
	}

	// .env file viewer is a GET endpoint served separately.
	if action == "env" {
		handleSiteEnv(w, r)
		return
	}

	// Tinker snippets: GET lists, POST saves, DELETE removes.
	if action == "tinker:snippets" {
		handleSiteTinkerSnippets(w, r, domain)
		return
	}

	// Per-site nginx override editor (GET reads, POST saves + reloads).
	if action == "nginx" && (r.Method == http.MethodGet || r.Method == http.MethodPost) {
		handleSiteNginx(w, r, domain)
		return
	}

	if action == "service:linkable" && r.Method == http.MethodGet {
		handleSiteServiceLinkable(w, domain)
		return
	}

	if action == "env-overrides" && r.Method == http.MethodGet {
		handleSiteEnvOverrides(w, r, domain)
		return
	}

	// A project's apps as its root .lerd.yaml lists them; the project:* POSTs edit it.
	if action == "project" && r.Method == http.MethodGet {
		handleSiteProject(w, r, domain)
		return
	}

	if action == "unlink:preview" && r.Method == http.MethodGet {
		handleSiteUnlinkPreview(w, r, domain)
		return
	}

	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}

	site, err := siteForAction(action, domain)
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: "site not found: " + domain})
		return
	}

	needsReload := false
	switch action {
	case "secure", "unsecure":
		// Funnel through the shared helper so cert + .env + .lerd.yaml +
		// nginx reload + Stripe restart + LAN share refresh all stay in
		// sync with the CLI and MCP paths. SetSecured posts to this same
		// daemon's stripe:refresh / lan:refresh endpoints for the
		// dependent listeners, so the in-process Stripe and share handlers
		// run via the existing case handlers below.
		if err := siteops.SetSecured(site, action == "secure"); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "php":
		version := r.URL.Query().Get("version")
		if version == "" {
			writeJSON(w, SiteActionResponse{Error: "version parameter required"})
			return
		}
		// Funnel through the shared helper so the clamp, the .php-version and
		// .lerd.yaml pins, the FrankenPHP fallback, the quadlet and the vhost all
		// stay in sync with the CLI and MCP paths. It reloads nginx itself.
		res, err := siteops.SetSitePHPVersion(site, version, siteops.PHPVersionOpts{Branch: r.URL.Query().Get("branch")})
		if err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true, Warning: phpSwitchWarning(res)})
		return
	case "node":
		version := r.URL.Query().Get("version")
		if version == "" {
			writeJSON(w, SiteActionResponse{Error: "version parameter required"})
			return
		}
		// "bun" is a JS-runtime toggle, not a Node version: pin js_runtime in
		// .lerd.yaml (preserving node_version) and re-sync host workers so the
		// dev/Vite worker switches to bun. Project-level, so branch is ignored.
		if version == "bun" {
			if err := config.SetProjectJSRuntime(site.Path, "bun"); err != nil {
				writeJSON(w, SiteActionResponse{Error: "setting js_runtime: " + err.Error()})
				return
			}
			cli.RegenerateHostWorkersForSite(*site)
			writeJSON(w, SiteActionResponse{OK: true})
			return
		}
		if branch := r.URL.Query().Get("branch"); branch != "" {
			wtPath := resolveSitePath(site, branch)
			if wtPath == "" {
				writeJSON(w, SiteActionResponse{Error: "unknown worktree branch"})
				return
			}
			if err := os.WriteFile(filepath.Join(wtPath, ".node-version"), []byte(version+"\n"), 0644); err != nil {
				writeJSON(w, SiteActionResponse{Error: "writing .node-version: " + err.Error()})
				return
			}
			if err := config.SetWorktreeNodeVersion(wtPath, version); err != nil {
				writeJSON(w, SiteActionResponse{Error: err.Error()})
				return
			}
			break
		}
		if owns, err := config.LocalOverrideOwns(site.Path, "node_version"); err != nil || owns {
			if err == nil {
				err = config.LocalOverrideRefusal("node_version")
			}
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		if err := os.WriteFile(filepath.Join(site.Path, ".node-version"), []byte(version+"\n"), 0644); err != nil {
			writeJSON(w, SiteActionResponse{Error: "writing .node-version: " + err.Error()})
			return
		}
		// .lerd.yaml node_version outranks .node-version in detection.
		if err := config.SetProjectNodeVersion(site.Path, version); err != nil {
			writeJSON(w, SiteActionResponse{Error: "updating .lerd.yaml: " + err.Error()})
			return
		}
		site.NodeVersion = version
		// Picking a Node version while pinned to bun means switch back to Node,
		// so the chosen version actually runs.
		if projectJSRuntime(site.Path) == "bun" {
			_ = config.SetProjectJSRuntime(site.Path, "node")
			cli.RegenerateHostWorkersForSite(*site)
		}
	case "unlink":
		opts, refusal := unlinkOptions(r, site.Name)
		if refusal != "" {
			writeJSON(w, SiteActionResponse{Error: refusal})
			return
		}
		if err := cli.UnlinkSiteWith(site.Name, opts); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "pause":
		if err := cli.PauseSite(site.Name); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "unpause":
		if err := unpauseSite(site.Name); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "pin":
		if err := cli.SetSitePinned(site.Name, true); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "unpin":
		if err := cli.SetSitePinned(site.Name, false); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "editor:open":
		path := resolveSitePath(site, r.URL.Query().Get("branch"))
		if path == "" {
			writeJSON(w, SiteActionResponse{Error: "unknown worktree branch"})
			return
		}
		if err := openProjectInEditor(*site, path); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "git:init":
		if err := gitpkg.Init(site.Path); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "git:fetch", "git:push":
		dir := resolveSitePath(site, r.URL.Query().Get("branch"))
		if dir == "" {
			writeJSON(w, SiteActionResponse{Error: "unknown worktree branch"})
			return
		}
		op := map[string]func(string) (string, error){
			"git:fetch": gitpkg.Fetch, "git:push": gitpkg.Push,
		}[action]
		out, err := op(dir)
		if err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		lines := strings.Split(out, "\n")
		writeJSON(w, SiteActionResponse{OK: true, Message: strings.TrimSpace(lines[len(lines)-1])})
		return
	case "restart":
		if err := cli.RestartSite(site.Name); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "service:add":
		q := r.URL.Query()
		if err := addSiteService(site, q.Get("name"), q.Get("preset"), q.Get("version")); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "service:link":
		if err := linkSiteService(site, r.URL.Query().Get("name")); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "service:remove":
		if err := removeSiteService(site, r.URL.Query().Get("name")); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "service:declare":
		if err := declareSiteService(site, r.URL.Query().Get("name")); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "service:dismiss":
		if err := config.DismissSiteService(site.Name, r.URL.Query().Get("name")); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "rebuild":
		if err := cli.RebuildSite(site.Name); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "horizon:start":
		phpVersion := phpPkg.SiteVersion(site.Path, site.PHPVersion)
		cli.ClearInstanceWorkerStops(site, "horizon")
		go startFrameworkWorkerFn(site.Name, site.Path, phpVersion, "horizon") //nolint:errcheck
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "horizon:stop":
		if err := cli.StopFrameworkWorker(site.Name, "horizon"); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		cli.RecordWorkerStopped(site, "horizon")
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "horizon:reload":
		enabled := r.URL.Query().Get("enabled") == "true"
		phpVersion := phpPkg.SiteVersion(site.Path, site.PHPVersion)
		if err := cli.ApplyWorkerReload(site.Name, site.Path, phpVersion, "horizon", enabled); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "horizon:install-watcher":
		if err := cli.InstallChokidar(site.Path); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "octane:reload":
		enabled := r.URL.Query().Get("enabled") == "true"
		phpVersion := phpPkg.SiteVersion(site.Path, site.PHPVersion)
		if err := cli.ApplyOctaneReload(site.Name, site.Path, phpVersion, enabled); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "octane:install-watcher":
		if err := cli.InstallChokidar(site.Path); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "queue:start":
		phpVersion := phpPkg.SiteVersion(site.Path, site.PHPVersion)
		cli.ClearInstanceWorkerStops(site, "queue")
		go startFrameworkWorkerFn(site.Name, site.Path, phpVersion, "queue") //nolint:errcheck
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "queue:stop":
		if err := cli.StopFrameworkWorker(site.Name, "queue"); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		cli.RecordWorkerStopped(site, "queue")
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "stripe:start":
		go cli.StripeStartForSite(site.Name, site.Path, config.SiteURL(site.PrimaryDomain(), site.Secured)) //nolint:errcheck
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "stripe:stop":
		if err := cli.StripeStopForSite(site.Name); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		cli.RecordWorkerStopped(site, config.StripeWorkerName)
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "stripe:config":
		path := r.URL.Query().Get("path")
		secretEnvKey := r.URL.Query().Get("secret_env_key")
		projectName := r.URL.Query().Get("project_name")
		if err := config.ValidateStripeSettings(path, projectName); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		if err := config.RequireStripeSecretInEnv(site.Path, secretEnvKey); err != nil {
			if projectName == "" {
				writeJSON(w, SiteActionResponse{Error: err.Error()})
				return
			}
			// A CLI project signs in without it; don't pin a key .env lacks.
			secretEnvKey = ""
		}
		update := config.StripeUpdate{Path: path, SecretEnvKey: secretEnvKey}
		if r.URL.Query().Has("thin_events") {
			events := strings.FieldsFunc(r.URL.Query().Get("thin_events"), func(c rune) bool {
				return c == ',' || unicode.IsSpace(c)
			})
			update.ThinEvents = &events
		}
		if r.URL.Query().Has("thin_path") {
			thinPath := r.URL.Query().Get("thin_path")
			update.ThinPath = &thinPath
		}
		if err := config.SetProjectStripe(site.Path, update); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		if r.URL.Query().Has("project_name") {
			if err := cli.SetStripeProjectName(site.Path, projectName); err != nil {
				writeJSON(w, SiteActionResponse{Error: err.Error()})
				return
			}
		}
		// Re-forward to the new route immediately when a listener is already
		// running; no-op otherwise.
		cli.RestartStripeIfActive(site)
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "schedule:start":
		phpVersion := phpPkg.SiteVersion(site.Path, site.PHPVersion)
		cli.ClearInstanceWorkerStops(site, "schedule")
		go startFrameworkWorkerFn(site.Name, site.Path, phpVersion, "schedule") //nolint:errcheck
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "schedule:stop":
		if err := cli.StopFrameworkWorker(site.Name, "schedule"); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		cli.RecordWorkerStopped(site, "schedule")
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "reverb:start":
		phpVersion := phpPkg.SiteVersion(site.Path, site.PHPVersion)
		cli.ClearInstanceWorkerStops(site, "reverb")
		go startFrameworkWorkerFn(site.Name, site.Path, phpVersion, "reverb") //nolint:errcheck
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "reverb:stop":
		if err := cli.StopFrameworkWorker(site.Name, "reverb"); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		cli.RecordWorkerStopped(site, "reverb")
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "lan:share":
		if branch := r.URL.Query().Get("branch"); branch != "" {
			if _, err := cli.LANShareStartWorktree(site.Name, branch); err != nil {
				writeJSON(w, SiteActionResponse{Error: err.Error()})
				return
			}
			writeJSON(w, SiteActionResponse{OK: true})
			return
		}
		if _, err := cli.LANShareStart(site.Name); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "lan:refresh":
		// Re-bind the share proxies to the current site config. Called from
		// CLI commands (secure/unsecure) that change the backend port the
		// proxies target so the running listeners pick up the change. Public
		// shares dial the same backend, so they refresh on the same signal.
		if err := cli.LANShareRefreshIfRunning(site.Name); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		if err := cli.PublicShareRefreshIfRunning(site.Name); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "share:prune":
		// After an instance change, from the CLI or the watcher: the listeners
		// and tunnels of a removed instance live in this process.
		cli.PruneInstanceShares(site.Name)
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "stripe:refresh":
		// Restart the Stripe listener with the current scheme/host so its
		// --forward-to flag matches reality. Used by callers (MCP) that
		// can't run the systemd commands inline.
		cli.RestartStripeIfActive(site)
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "lan:unshare":
		if branch := r.URL.Query().Get("branch"); branch != "" {
			if err := cli.LANShareStopWorktree(site.Name, branch); err != nil {
				writeJSON(w, SiteActionResponse{Error: err.Error()})
				return
			}
			writeJSON(w, SiteActionResponse{OK: true})
			return
		}
		if err := cli.LANShareStop(site.Name); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "public:share":
		var err error
		if branch := r.URL.Query().Get("branch"); branch != "" {
			_, err = cli.PublicShareStartWorktree(site.Name, branch)
		} else {
			_, err = cli.PublicShareStart(site.Name)
		}
		if err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "public:unshare":
		var err error
		if branch := r.URL.Query().Get("branch"); branch != "" {
			err = cli.PublicShareStopWorktree(site.Name, branch)
		} else {
			err = cli.PublicShareStop(site.Name)
		}
		if err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "tunnel:start":
		if _, err := cli.TunnelStart(site.Name, r.URL.Query().Get("branch"), r.URL.Query().Get("tool"), r.URL.Query().Get("domain")); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "tunnel:stop":
		if err := cli.TunnelStop(site.Name, r.URL.Query().Get("branch")); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "db:use":
		writeJSON(w, siteServiceUse(site, r.URL.Query().Get("name")))
		return
	case "db:isolate":
		branch := r.URL.Query().Get("branch")
		if branch == "" {
			writeJSON(w, SiteActionResponse{Error: "branch parameter required"})
			return
		}
		on := r.URL.Query().Get("isolated") == "true"
		source := r.URL.Query().Get("source")
		if err := setWorktreeDBIsolated(site, branch, on, source); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "terminal":
		path := resolveSitePath(site, r.URL.Query().Get("branch"))
		if path == "" {
			writeJSON(w, SiteActionResponse{Error: "unknown worktree branch"})
			return
		}
		if err := openTerminalAt(path); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "env-overrides":
		handleSiteEnvOverridesSave(w, r, site)
		return
	case "project:app-add", "project:app-remove", "project:entry", "project:values":
		handleSiteProjectEdit(w, r, site, action)
		return
	case "instance:add", "instance:remove":
		name := r.URL.Query().Get("name")
		if name == "" {
			writeJSON(w, SiteActionResponse{Error: "name parameter required"})
			return
		}
		// The name ends up in unit and file names. Matched here, where it enters,
		// so the check guards every path built from it rather than one deep below.
		if !config.InstanceNamePattern.MatchString(name) {
			writeJSON(w, SiteActionResponse{Error: config.ValidateInstanceName(name).Error()})
			return
		}
		if action == "instance:add" {
			// Streamed like a branch switch: the add runs the instance's setup and
			// migrations, which can take minutes, and reports through the feedback
			// package, so it refuses in the stream while another handler holds it.
			inst := config.InstanceConfig{DB: config.ProjectDB{Database: r.URL.Query().Get("database")}}
			// Copies taken after the match, so the closure reads the checked name, and
			// the site as it was looked up, not one another action here has edited.
			target, checked, choice := site, name, r.URL.Query().Get("db")
			// A failed setup step warns and the add still succeeds, so the warnings
			// go in the done event, as a worktree add's do, for the modal to keep.
			var warnings []string
			streamSteps(w, func(out io.Writer) (string, error) {
				if !feedbackStreaming.CompareAndSwap(false, true) {
					return "", errors.New(errFeedbackBusy)
				}
				defer feedbackStreaming.Store(false)
				defer feedback.Redirect(out)()
				var err error
				warnings, err = addInstanceFn(target, checked, inst, choice, out)
				return "", err
			}, func(payload map[string]any) {
				payload["warnings"] = warnings
			})
			return
		}
		if err := removeInstanceFn(site, name); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "domain:add":
		domainName := r.URL.Query().Get("name")
		if domainName == "" {
			writeJSON(w, SiteActionResponse{Error: "name parameter required"})
			return
		}
		cfg, cfgErr := config.LoadGlobal()
		if cfgErr != nil {
			writeJSON(w, SiteActionResponse{Error: "loading config: " + cfgErr.Error()})
			return
		}
		fullDomain := strings.ToLower(domainName) + "." + cfg.DNS.TLD
		if site.HasDomain(fullDomain) {
			writeJSON(w, SiteActionResponse{Error: "site already has domain " + fullDomain})
			return
		}
		if existing, eErr := config.IsDomainUsed(fullDomain); eErr == nil && existing != nil {
			writeJSON(w, SiteActionResponse{Error: "domain " + fullDomain + " is already used by site " + existing.Name})
			return
		}
		oldPrimary := site.PrimaryDomain()
		site.Domains = append(site.Domains, fullDomain)
		if err := config.AddSite(*site); err != nil {
			writeJSON(w, SiteActionResponse{Error: "updating registry: " + err.Error()})
			return
		}
		_ = config.SyncProjectDomains(site.Path, site.Domains, cfg.DNS.TLD)
		applyDomainChange(w, site, oldPrimary)
		return
	case "domain:edit":
		oldName := r.URL.Query().Get("old")
		newName := r.URL.Query().Get("new")
		if oldName == "" || newName == "" {
			writeJSON(w, SiteActionResponse{Error: "old and new parameters required"})
			return
		}
		cfg, cfgErr := config.LoadGlobal()
		if cfgErr != nil {
			writeJSON(w, SiteActionResponse{Error: "loading config: " + cfgErr.Error()})
			return
		}
		oldDomain := strings.ToLower(oldName) + "." + cfg.DNS.TLD
		newDomain := strings.ToLower(newName) + "." + cfg.DNS.TLD
		if !site.HasDomain(oldDomain) {
			writeJSON(w, SiteActionResponse{Error: "site does not have domain " + oldDomain})
			return
		}
		if oldDomain != newDomain {
			if existing, eErr := config.IsDomainUsed(newDomain); eErr == nil && existing != nil && !config.SamePath(existing.Path, site.Path) {
				writeJSON(w, SiteActionResponse{Error: "domain " + newDomain + " is already used by site " + existing.Name})
				return
			}
		}
		oldPrimary := site.PrimaryDomain()
		for i, d := range site.Domains {
			if d == oldDomain {
				site.Domains[i] = newDomain
				break
			}
		}
		if err := config.AddSite(*site); err != nil {
			writeJSON(w, SiteActionResponse{Error: "updating registry: " + err.Error()})
			return
		}
		_ = config.ReplaceProjectDomain(site.Path, site.Domains, oldDomain, cfg.DNS.TLD)
		applyDomainChange(w, site, oldPrimary)
		return
	case "domain:remove":
		domainName := r.URL.Query().Get("name")
		if domainName == "" {
			writeJSON(w, SiteActionResponse{Error: "name parameter required"})
			return
		}
		cfg, cfgErr := config.LoadGlobal()
		if cfgErr != nil {
			writeJSON(w, SiteActionResponse{Error: "loading config: " + cfgErr.Error()})
			return
		}
		fullDomain := strings.ToLower(domainName) + "." + cfg.DNS.TLD

		// If the domain isn't in the registered list, it might still be in the
		// project's .lerd.yaml as a conflict-filtered entry. Remove it from
		// .lerd.yaml only — no registry, vhost, or cert work needed.
		if !site.HasDomain(fullDomain) {
			declared := config.ProjectDomainKey(fullDomain, cfg.DNS.TLD)
			// Check if domain exists in .lerd.yaml before removing. A project may
			// have written the entry with the TLD, so both sides are normalised.
			proj, projErr := config.LoadProjectConfig(site.Path)
			if projErr != nil || proj == nil {
				writeJSON(w, SiteActionResponse{Error: "site does not have domain " + fullDomain})
				return
			}
			found := false
			for _, d := range proj.Domains {
				if config.ProjectDomainKey(d, cfg.DNS.TLD) == declared {
					found = true
					break
				}
			}
			if !found {
				writeJSON(w, SiteActionResponse{Error: "site does not have domain " + fullDomain})
				return
			}
			if err := config.RemoveProjectDomain(site.Path, declared, cfg.DNS.TLD); err != nil {
				writeJSON(w, SiteActionResponse{Error: "updating .lerd.yaml: " + err.Error()})
				return
			}
			writeJSON(w, SiteActionResponse{OK: true})
			return
		}

		if len(site.Domains) <= 1 {
			writeJSON(w, SiteActionResponse{Error: "cannot remove the last domain"})
			return
		}
		oldPrimary := site.PrimaryDomain()
		var newDomains []string
		for _, d := range site.Domains {
			if d != fullDomain {
				newDomains = append(newDomains, d)
			}
		}
		site.Domains = newDomains
		if err := config.AddSite(*site); err != nil {
			writeJSON(w, SiteActionResponse{Error: "updating registry: " + err.Error()})
			return
		}
		_ = config.ReplaceProjectDomain(site.Path, site.Domains, fullDomain, cfg.DNS.TLD)
		applyDomainChange(w, site, oldPrimary)
		return
	case "group:assign":
		secondaryDomain := r.URL.Query().Get("secondary")
		label := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("label")))
		if secondaryDomain == "" || label == "" {
			writeJSON(w, SiteActionResponse{Error: "secondary and label parameters required"})
			return
		}
		secondary, secErr := config.FindSiteByDomain(secondaryDomain)
		if secErr != nil {
			writeJSON(w, SiteActionResponse{Error: "secondary site not found: " + secondaryDomain})
			return
		}
		shareDB := r.URL.Query().Get("share_db") == "1"
		if err := grouping.RefuseProjectApp(site, secondary); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		if err := grouping.AssignSecondary(site, secondary, label, shareDB); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "group:set-db":
		share := r.URL.Query().Get("share") == "1"
		if err := grouping.SetSecondarySharedDB(site, share); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "group:unassign":
		if err := grouping.RefuseProjectApp(site); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		if err := grouping.UnassignSecondary(site); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "group:set-label":
		label := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("label")))
		if label == "" {
			writeJSON(w, SiteActionResponse{Error: "label parameter required"})
			return
		}
		if err := grouping.RefuseProjectApp(site); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		if err := grouping.SetSecondaryLabel(site, label); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "group:remove":
		if site.Group == "" {
			writeJSON(w, SiteActionResponse{Error: "site is not part of a group"})
			return
		}
		if err := grouping.RefuseProjectApp(site); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		if err := grouping.DissolveGroup(site.Group); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		writeJSON(w, SiteActionResponse{OK: true})
		return
	case "tinker":
		var body struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": "invalid body: " + err.Error()})
			return
		}
		if strings.TrimSpace(body.Code) == "" {
			writeJSON(w, map[string]any{"ok": false, "error": "code is empty"})
			return
		}
		branch := r.URL.Query().Get("branch")
		tinkerPath := resolveSitePath(site, branch)
		if tinkerPath == "" {
			writeJSON(w, map[string]any{"ok": false, "error": "unknown worktree branch"})
			return
		}
		ensureWorktreeEnvIfBranch(site, branch)
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		res, err := cli.RunTinker(ctx, tinkerPath, site.Name, branch, r.URL.Query().Get("instance"), body.Code)
		resp := map[string]any{
			"ok":          err == nil && res.ExitCode == 0,
			"stdout":      res.Stdout,
			"stderr":      res.Stderr,
			"exit_code":   res.ExitCode,
			"duration_ms": res.DurationMs,
			"mode":        res.Mode,
		}
		if err != nil {
			resp["error"] = err.Error()
		}
		writeJSON(w, resp)
		return
	case "worktree:remove":
		branch := r.URL.Query().Get("branch")
		if branch == "" {
			writeJSON(w, SiteActionResponse{Error: "branch parameter required"})
			return
		}
		force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
		dropDB := r.URL.Query().Get("drop_db") == "1" || r.URL.Query().Get("drop_db") == "true"
		if err := cli.RemoveWorktreeAndCleanup(site, branch, force, dropDB, nil); err != nil {
			writeJSON(w, SiteActionResponse{Error: err.Error()})
			return
		}
		_ = webserver.Reload()
		writeJSON(w, SiteActionResponse{OK: true})
		return
	default:
		// worker:{name}:start|stop. ?branch=<wt> targets the worktree unit
		// lerd-<wname>-<site>-<wtBase> instead of the parent's lerd-<wname>-<site>.
		if strings.HasPrefix(action, "worker:") {
			parts := strings.SplitN(action, ":", 3)
			// Adding, editing and removing a worker sets a command lerd runs.
			isWorkerWrite := (len(parts) == 2 && parts[1] == "add") || (len(parts) == 3 && (parts[2] == "edit" || parts[2] == "remove"))
			if isWorkerWrite && !hasHostActionAuthority(r) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if len(parts) == 2 && parts[1] == "add" {
				var body struct{ Name, Label, Command string }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					writeJSON(w, SiteActionResponse{Error: "invalid request body"})
					return
				}
				// Those names get their own control, which has no gear to edit them with.
				if siteinfo.HasOwnControl(body.Name) {
					writeJSON(w, SiteActionResponse{Error: fmt.Sprintf("%q is a name lerd keeps for its own worker control, pick another", body.Name)})
					return
				}
				if err := cli.AddProjectWorker(site.Name, site.Path, body.Name, body.Label, body.Command); err != nil {
					writeJSON(w, SiteActionResponse{Error: err.Error()})
					return
				}
				writeJSON(w, SiteActionResponse{OK: true})
				return
			}
			if len(parts) == 3 && parts[2] == "edit" {
				var body struct{ Label, Command string }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					writeJSON(w, SiteActionResponse{Error: "invalid request body"})
					return
				}
				phpVersion := phpPkg.SiteVersion(site.Path, site.PHPVersion)
				if err := cli.UpdateProjectWorker(site.Name, site.Path, phpVersion, parts[1], body.Label, body.Command); err != nil {
					writeJSON(w, SiteActionResponse{Error: err.Error()})
					return
				}
				writeJSON(w, SiteActionResponse{OK: true})
				return
			}
			if len(parts) == 3 && parts[2] == "remove" {
				if err := cli.RemoveProjectWorker(site, parts[1]); err != nil {
					writeJSON(w, SiteActionResponse{Error: err.Error()})
					return
				}
				writeJSON(w, SiteActionResponse{OK: true})
				return
			}
			// worker:{name}:options saves the values for the worker's
			// tune_command placeholders to .lerd.yaml and restarts it if running.
			if len(parts) == 3 && parts[2] == "options" {
				var body struct {
					Values map[string]string `json:"values"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					writeJSON(w, SiteActionResponse{Error: "invalid request body"})
					return
				}
				phpVersion := phpPkg.SiteVersion(site.Path, site.PHPVersion)
				if err := cli.ApplyWorkerOptions(site.Name, site.Path, phpVersion, parts[1], body.Values); err != nil {
					writeJSON(w, SiteActionResponse{Error: err.Error()})
					return
				}
				writeJSON(w, SiteActionResponse{OK: true})
				return
			}
			if len(parts) == 3 && (parts[2] == "start" || parts[2] == "stop") {
				workerName := parts[1]
				branch := r.URL.Query().Get("branch")
				// ?instance=<name> targets that instance's copy, as lerd worker -i
				// does, and ?main=1 the main checkout's own, in the worktree
				// ?branch= names when set.
				if instance, main := r.URL.Query().Get("instance"), r.URL.Query().Get("main") == "1"; instance != "" || main {
					// It names the unit started or stopped, so it is matched where it enters.
					target := ""
					if instance != "" {
						if !config.InstanceNamePattern.MatchString(instance) {
							writeJSON(w, SiteActionResponse{Error: config.ValidateInstanceName(instance).Error()})
							return
						}
						target = instance
					}
					targetPath := resolveSitePath(site, branch)
					if targetPath == "" {
						writeJSON(w, SiteActionResponse{Error: "unknown worktree branch"})
						return
					}
					if parts[2] == "start" {
						// What can refuse runs here, so the toggle shows it; the start runs on.
						if err := checkInstanceWorkerStartFn(site, targetPath, target, workerName); err != nil {
							writeJSON(w, SiteActionResponse{Error: err.Error()})
							return
						}
						go startInstanceWorkerFn(site, targetPath, target, workerName, nil) //nolint:errcheck
					} else if err := stopInstanceWorkerFn(site, targetPath, target, workerName); err != nil {
						writeJSON(w, SiteActionResponse{Error: err.Error()})
						return
					}
					writeJSON(w, SiteActionResponse{OK: true})
					return
				}
				// A site plugin process toggles like a worker; worker names cannot start with plugin-.
				if plugin, process, ok := plugins.ProcessOfWorker(workerName); ok && branch == "" {
					op := cli.StopPluginProcess
					if parts[2] == "start" {
						op = cli.StartPluginProcess
					}
					if err := op(plugin, process, site.Name); err != nil {
						writeJSON(w, SiteActionResponse{Error: err.Error()})
						return
					}
					writeJSON(w, SiteActionResponse{OK: true})
					return
				}
				// A host-proxy site's dev server (the "app" worker) IS the site:
				// nothing runs behind the proxy vhost but the dev command itself.
				// Stopping just its unit leaves the vhost proxying to a now-dead
				// port, so every request 502s. Route the parent app worker's
				// start/stop through pause/unpause, which swap the vhost to the
				// paused page (and back) and keep registry state consistent so the
				// paused page's Resume button works. Worktree dev servers keep the
				// plain worker path; their vhosts are handled by (un)pauseWorktrees.
				if lifecycle, ok := hostProxyAppLifecycleOp(site.IsHostProxy(), workerName, branch, parts[2]); ok {
					var opErr error
					if lifecycle == "pause" {
						opErr = cli.PauseSite(site.Name)
					} else {
						opErr = cli.UnpauseSite(site.Name)
					}
					if opErr != nil {
						writeJSON(w, SiteActionResponse{Error: opErr.Error()})
						return
					}
					writeJSON(w, SiteActionResponse{OK: true})
					return
				}
				targetPath := site.Path
				if branch != "" {
					wtPath := resolveSitePath(site, branch)
					if wtPath == "" {
						writeJSON(w, SiteActionResponse{Error: "unknown worktree branch"})
						return
					}
					targetPath = wtPath
				}
				if parts[2] == "stop" {
					// Stops orphans without a framework definition too.
					if err := cli.WorkerStopForSite(site.Name, targetPath, workerName); err != nil {
						writeJSON(w, SiteActionResponse{Error: err.Error()})
						return
					}
					if branch == "" {
						cli.RecordWorkerStopped(site, workerName)
					}
				} else {
					worker, ok := siteWorkerDef(site.Framework, targetPath, workerName)
					if !ok {
						writeJSON(w, SiteActionResponse{Error: "worker " + workerName + " not defined for this site"})
						return
					}
					phpVersion := phpPkg.SiteVersion(targetPath, site.PHPVersion)
					// WorkerStartForSite appends the worktree suffix when
					// sitePath != site.Path — pass parent name + worktree path.
					if branch == "" {
						cli.ClearInstanceWorkerStops(site, workerName)
					}
					go cli.WorkerStartForSite(site.Name, targetPath, phpVersion, workerName, worker, branch == "") //nolint:errcheck
				}
				writeJSON(w, SiteActionResponse{OK: true})
				return
			}
		}
		http.NotFound(w, r)
		return
	}

	if err := config.AddSite(*site); err != nil {
		writeJSON(w, SiteActionResponse{Error: "updating site registry: " + err.Error()})
		return
	}
	if needsReload {
		if err := webserver.Reload(); err != nil {
			writeJSON(w, SiteActionResponse{Error: "reloading nginx: " + err.Error()})
			return
		}
	}
	writeJSON(w, SiteActionResponse{OK: true})
}

// hostProxyAppLifecycleOp maps a worker start/stop on a host-proxy site's parent
// dev-server worker ("app") to the site-level lifecycle op that also swaps the
// proxy vhost: "stop" -> "pause", "start" -> "unpause". It returns ok=false for
// anything that must take the normal per-worker path — a different worker, a
// worktree target (branch set), or a non-host-proxy site — so only the parent
// app worker is rerouted. Without this, stopping the app worker leaves the proxy
// vhost pointing at the dead dev-server port and every request to the site 502s.
func hostProxyAppLifecycleOp(isHostProxy bool, workerName, branch, op string) (string, bool) {
	if !isHostProxy || workerName != config.HostProxyWorkerName || branch != "" {
		return "", false
	}
	switch op {
	case "stop":
		return "pause", true
	case "start":
		return "unpause", true
	}
	return "", false
}

// containerRunning is the seam tests replace so the container-shell action can
// be driven without a live podman, the way openTerminal stands in for a real
// terminal emulator.
var containerRunning = podman.Cache.Running

// The runtime-dependent halves of the version actions, as seams: a test can
// drive either runtime without a global config, a live podman or a download.
var (
	removeNativePHP  = nativephp.Remove
	updateNativePHP  = cli.UpdateNativePHPVersion
	teardownPHPFPMFn = teardownPHPFPM
)

// phpShellScript is what the spawned terminal runs: lerd's own shell command,
// not a hand-built podman exec. The container script it ends up running
// contains "$PATH", which the host shell would expand on the way through,
// putting the host's bin directories (and lerd's php shim, since $HOME is bind
// mounted) ahead of the container's own. Letting lerd build the exec keeps the
// script an argv element that no shell ever parses. The absolute path is used
// because the spawned shell does not load the user's interactive PATH.
func phpShellScript(version string) string {
	exe, err := os.Executable()
	if err != nil {
		exe = "lerd"
	}
	return podman.ShellQuote(exe) + " shell " + podman.ShellQuote(version)
}

func handlePHPVersionAction(w http.ResponseWriter, r *http.Request) {
	// path: /api/php-versions/{version}/{remove|set-default|config|...}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/php-versions/"), "/")
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	version, action := parts[0], parts[1]
	// The php.ini editor (config) also accepts a "site:<name>" scope for a
	// FrankenPHP site's own per-site ini and a "shared" scope for the
	// version-agnostic file; every other action is version-only.
	isIniScope := strings.HasPrefix(version, "site:") || version == "shared"
	if isIniScope && action != "config" {
		http.NotFound(w, r)
		return
	}
	if !isIniScope && !validVersion.MatchString(version) {
		http.NotFound(w, r)
		return
	}

	// User php.ini override + backup/restore/reset subroutes. The save flow
	// snapshots and rolls back on FPM restart failure; mirrors the per-site
	// nginx editor's mechanic so the frontend can share the modal pattern.
	if action == "config" {
		switch {
		case len(parts) == 2:
			handlePhpIniConfig(w, r, version)
			return
		case len(parts) == 3 && parts[2] == "backups":
			handlePhpIniBackups(w, r, version)
			return
		case len(parts) == 4 && parts[2] == "backups":
			handlePhpIniBackupContent(w, r, version, parts[3])
			return
		case len(parts) == 3 && parts[2] == "reset":
			handlePhpIniReset(w, r, version)
			return
		case len(parts) == 3 && parts[2] == "restore":
			handlePhpIniRestore(w, r, version)
			return
		}
		http.NotFound(w, r)
		return
	}

	// A read, so it sits above the POST-only gate below, as `config` does.
	if action == "extensions" && len(parts) == 2 {
		handlePHPExtensions(w, r, version)
		return
	}

	// Base-image freshness. GET answers from the digest cache so a snapshot
	// rebuild never waits on the registry; POST is the manual "check for
	// updates" and reads through to it. null means nothing to report: no
	// recorded base, or a registry that could not answer.
	if action == "updates" && len(parts) == 2 {
		if r.Method == http.MethodPost {
			fresh := refreshPHPBaseFn(version)
			updates.dropFor("lerd-php" + strings.ReplaceAll(version, ".", "") + "-fpm")
			writeJSON(w, fresh)
			return
		}
		writeJSON(w, podman.BaseImageFreshness(version))
		return
	}

	// Streaming rebuild: same work as `lerd php:rebuild <version>`, so the
	// update badge has an action behind it.
	if action == "rebuild" && len(parts) == 2 {
		handlePHPRebuild(w, r, version)
		return
	}

	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	switch action {
	case "set-default":
		cfg, err := config.LoadGlobal()
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		cfg.PHP.DefaultVersion = version
		if err := config.SaveGlobal(cfg); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "php_default": version})
	case "start":
		if err := startPHPVersion(nativeRuntimeActive(), version); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	case "stop":
		if err := stopPHPVersion(nativeRuntimeActive(), version); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	case "shell":
		if !containerRunning(podman.SharedFPMContainerName(version)) {
			writeJSON(w, map[string]any{"ok": false, "error": "PHP " + version + " is not running"})
			return
		}
		if err := openTerminal(phpShellScript(version)); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	case "remove":
		// The native runtime serves from binaries on disk and lists what is
		// installed from them, so removing the quadlet there reports success
		// and leaves the version exactly where it was.
		remove := teardownPHPFPMFn
		if nativeRuntimeActive() {
			remove = removeNativePHP
		}
		if err := remove(version); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	case "ports":
		var body struct {
			Ports []string `json:"ports"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		resolved, err := podman.SetFPMPorts(version, body.Ports)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "ports": resolved})
	default:
		http.NotFound(w, r)
	}
}

// handlePHPInstallable answers GET /api/php-installable with the supported PHP
// versions minus the ones already installed, so the UI can offer them in a
// dropdown.
func handlePHPInstallable(w http.ResponseWriter, _ *http.Request) {
	supported := cli.SupportedPHPVersions
	// The native runtime installs only a published host build at or above its
	// minimum, so offering anything else only leads to a refusal.
	if nativeRuntimeActive() {
		pins := nativePins()
		supported = slices.DeleteFunc(slices.Clone(supported), func(v string) bool {
			return !nativephp.Supported(v) || !nativeBuildPublished(pins, v)
		})
	}
	writeJSON(w, installablePHPVersions(supported, fullyInstalledPHPVersions()))
}

// fullyInstalledPHPVersions returns the versions that are both registered (a
// quadlet or container exists) and have their FPM image built. A version left
// half-registered by an interrupted build (quadlet written, image missing) is
// excluded so it stays installable for repair; orphaned :local images for
// versions with no quadlet are ignored so they don't hide installable versions.
func fullyInstalledPHPVersions() []string {
	// A native build is the binary pair on disk; there is no image to check.
	if nativeRuntimeActive() {
		return installedPHPVersions(true, nil, nativephp.ListInstalled)
	}
	installed, _ := phpPkg.ListInstalled()
	out := []string{}
	for _, v := range installed {
		if podman.ImageExists(podman.FPMImageName(v)) {
			out = append(out, v)
		}
	}
	return out
}

// teardownPHPFPM stops and removes a PHP-FPM version's unit, quadlet and
// container, then refreshes the cache so the version list reflects the removal
// immediately. Used by the remove action and to roll back a failed install.
func teardownPHPFPM(version string) error {
	short := strings.ReplaceAll(version, ".", "")
	unit := "lerd-php" + short + "-fpm"
	_ = podman.StopUnit(unit)
	if err := podman.RemoveQuadlet(unit); err != nil {
		return err
	}
	_ = podman.DaemonReloadFn()
	// Force-remove any lingering (stopped) container and refresh the cache so the
	// follow-up version list no longer reports this version. ListInstalled reads
	// podman ps -a, so a stale snapshot would keep the tab around.
	podman.RemoveContainer(unit)
	podman.Cache.PollNow()
	return nil
}

// phpBuildInFlight guards against concurrent installs or rebuilds of the same
// version racing on the same image build and quadlet file.
var phpBuildInFlight sync.Map

// installablePHPVersions returns the supported versions that are not present in
// installed, preserving the supported order. Always a non-nil slice.
func installablePHPVersions(supported, installed []string) []string {
	have := make(map[string]bool, len(installed))
	for _, v := range installed {
		have[v] = true
	}
	out := []string{}
	for _, v := range supported {
		if !have[v] {
			out = append(out, v)
		}
	}
	return out
}

// startPHPBuildStream prepares the SSE response an image build streams over,
// returning the writer that ships build output and the emitter for the final
// `event: done` payload. ok is false when the client cannot be streamed to.
func startPHPBuildStream(w http.ResponseWriter) (*sseLineWriter, func(map[string]any), bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	done := func(payload map[string]any) {
		fmt.Fprintf(w, "event: done\ndata: %s\n\n", mustJSON(payload))
		flusher.Flush()
	}
	return &sseLineWriter{w: w, f: flusher}, done, true
}

// handlePHPInstall answers POST /api/php-versions/install?version=8.3 by
// building the FPM image for that version, streaming the build log as SSE and
// finishing with an `event: done` payload. Mirrors handleSiteWorktreeAdd.
func handlePHPInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	sw, done, ok := startPHPBuildStream(w)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	version := strings.TrimSpace(r.URL.Query().Get("version"))
	if !cli.IsSupportedPHPVersion(version) {
		done(map[string]any{"ok": false, "error": "unsupported PHP version"})
		return
	}
	// Reject a second concurrent install of the same version so two clients can't
	// race on the same image build and quadlet file.
	if _, busy := phpBuildInFlight.LoadOrStore(version, struct{}{}); busy {
		done(map[string]any{"ok": false, "error": "PHP " + version + " is already installing"})
		return
	}
	defer phpBuildInFlight.Delete(version)
	// Block only when fully installed (registered with a built image); a version
	// left half-registered by an interrupted build must stay re-installable.
	if slices.Contains(fullyInstalledPHPVersions(), version) {
		done(map[string]any{"ok": false, "error": "PHP " + version + " is already installed"})
		return
	}

	start := time.Now()
	err := installPHPVersionFn(version, sw)
	sw.flushTail()
	// Notify regardless of whether the client is still connected, so a user who
	// closed the modal still learns the build finished or failed.
	dispatchNotification(notificationForPHPInstall(version, start, err))
	if err != nil {
		// Roll back a half-registered version (quadlet written before the build
		// failed) so it doesn't linger as a broken, stopped tab in the UI.
		if !nativeRuntimeActive() && !podman.ImageExists(podman.FPMImageName(version)) {
			_ = teardownPHPFPMFn(version)
		}
		done(map[string]any{"ok": false, "error": err.Error(), "version": version})
		return
	}
	// Refresh before signalling done so the client's follow-up status load
	// (and the publishAfter broadcast) report the freshly-started FPM as
	// running, with the patch read out of the image it just built.
	refreshAfterPHPBuild(version)
	done(map[string]any{"ok": true, "version": version})
}

var (
	installPHPVersionFn = cli.InstallPHPVersion
	pollContainersFn    = podman.Cache.PollNow
	refreshPHPPatchFn   = podman.RefreshFPMPHPVersion
)

// refreshAfterPHPBuild brings back what a finished install or rebuild made
// stale: the container states, the PHP patch probed out of the image that was
// replaced, and the cached status snapshot built from both. It runs before the
// done event because the client loads status the moment the modal closes,
// ahead of publishAfter's own invalidation.
func refreshAfterPHPBuild(version string) {
	// A native install has no container or image to probe; only the snapshot is stale.
	if !nativeRuntimeActive() {
		pollContainersFn()
		refreshPHPPatchFn(version)
	}
	snapshots.Invalidate(eventbus.KindStatus)
}

// handlePHPRebuild answers POST /api/php-versions/{version}/rebuild by
// force-rebuilding that version's image against the current prebuilt base and
// restarting everything running on it, streaming the build log as SSE. This is
// the action behind the update badge a republished base raises.
func handlePHPRebuild(w http.ResponseWriter, r *http.Request, version string) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	sw, done, ok := startPHPBuildStream(w)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	if nativeRuntimeActive() {
		handleNativePHPUpdate(sw, done, version)
		return
	}
	if !slices.Contains(fullyInstalledPHPVersions(), version) {
		done(map[string]any{"ok": false, "error": "PHP " + version + " is not installed"})
		return
	}
	// Shares the in-flight set with install: both build the same image.
	if _, busy := phpBuildInFlight.LoadOrStore(version, struct{}{}); busy {
		done(map[string]any{"ok": false, "error": "PHP " + version + " is already building"})
		return
	}
	defer phpBuildInFlight.Delete(version)

	start := time.Now()
	err := cli.RebuildPHPVersion(version, sw)
	sw.flushTail()
	dispatchNotification(notificationForPHPRebuild(version, start, err))
	if err != nil {
		done(map[string]any{"ok": false, "error": err.Error(), "version": version})
		return
	}
	refreshAfterPHPBuild(version)
	done(map[string]any{"ok": true, "version": version})
}

// handleNativePHPUpdate is the native half of the update action: there is no
// image to rebuild, so it downloads the published build and restarts the pool,
// streaming the same log the container rebuild does.
func handleNativePHPUpdate(sw *sseLineWriter, done func(map[string]any), version string) {
	if _, busy := phpBuildInFlight.LoadOrStore(version, struct{}{}); busy {
		done(map[string]any{"ok": false, "error": "PHP " + version + " is already updating"})
		return
	}
	defer phpBuildInFlight.Delete(version)

	err := updateNativePHP(version, sw)
	sw.flushTail()
	if err != nil {
		done(map[string]any{"ok": false, "error": err.Error(), "version": version})
		return
	}
	done(map[string]any{"ok": true, "version": version})
}

func handleNodeVersionAction(w http.ResponseWriter, r *http.Request) {
	// path: /api/node-versions/{version}/{remove|set-default|update}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/node-versions/"), "/")
	if len(parts) != 2 || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	if !lerdNode.Managed() {
		writeJSON(w, map[string]any{"ok": false, "error": "lerd is not managing Node.js"})
		return
	}
	version, action := parts[0], parts[1]
	if !validVersion.MatchString(version) {
		http.NotFound(w, r)
		return
	}
	switch action {
	case "set-default":
		if err := lerdNode.Active().SetDefault(version); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		cfg, err := config.LoadGlobal()
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		cfg.Node.DefaultVersion = version
		if err := config.SaveGlobal(cfg); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "node_default": version})
	case "update":
		installed, err := lerdNode.Update(r.Context(), version)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "installed": installed})
	case "remove":
		// version is a major; Uninstall removes every installed full version
		// under it via the active manager.
		if err := lerdNode.Active().Uninstall(version); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.NotFound(w, r)
	}
}

// handleNodeManage / handleNodeUnmanage opt the host into or out of
// lerd-managed Node by shelling out to the lerd binary, reusing the CLI's shim
// + worker-regeneration logic rather than duplicating it here. Synchronous:
// these can take a few seconds (Node install, worker restarts), so the UI shows
// a loading state.
func handleNodeManage(w http.ResponseWriter, r *http.Request) { runNodeMgmtCmd(w, r, "node:manage") }
func handleNodeUnmanage(w http.ResponseWriter, r *http.Request) {
	runNodeMgmtCmd(w, r, "node:unmanage")
}

// handleNodeSetManager switches the Node version manager lerd drives
// by shelling out to `lerd node:manager <manager>`, reusing the CLI's shim +
// worker-regeneration logic rather than duplicating it here.
func handleNodeSetManager(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Manager string `json:"manager"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "invalid manager"})
		return
	}
	if err := lerdNode.CheckSelectable(req.Manager); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	runNodeMgmtCmd(w, r, "node:manager", req.Manager)
}

func runNodeMgmtCmd(w http.ResponseWriter, r *http.Request, sub string, extra ...string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	self, err := os.Executable()
	if err != nil || self == "" {
		self = "lerd"
	}
	if out, err := exec.Command(self, append([]string{sub}, extra...)...).CombinedOutput(); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": strings.TrimSpace(string(out))})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

var validVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*$`)

// feedbackStreaming is held by the one lerd-ui handler whose stream carries the
// feedback package's output: feedback.Redirect is process-wide, so a second
// would restore the first's writer and leave later output going nowhere.
var feedbackStreaming atomic.Bool

// errFeedbackBusy is how every such handler refuses while another holds it.
const errFeedbackBusy = "another operation is streaming its output; try again once it finishes"

// applyPHPRuntimeFn is cli.ApplyPHPRuntime; a seam so tests switch nothing.
var applyPHPRuntimeFn = cli.ApplyPHPRuntime

// loopbackServiceEnvFn is the seam tests override.
var loopbackServiceEnvFn = cli.LoopbackServiceEnv

func handleNodeVersionStatuses(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, lerdNode.Statuses(r.Context()))
}

// handleNodeReleaseMajors serves GET /api/node-versions/available: the newest
// published majors, for the install dropdown.
func handleNodeReleaseMajors(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, lerdNode.ReleaseMajors(r.Context()))
}

// handleNodeVersionCheck re-reads the published releases with the cache bypassed
// and answers with the versions as they stand afterwards.
func handleNodeVersionCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !lerdNode.Managed() {
		writeJSON(w, map[string]any{"ok": false, "error": "lerd is not managing Node.js"})
		return
	}
	if err := lerdNode.CheckReleases(r.Context()); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "versions": lerdNode.Statuses(r.Context())})
}

func handleInstallNodeVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !lerdNode.Managed() {
		writeJSON(w, map[string]any{"ok": false, "error": "lerd is not managing Node.js"})
		return
	}
	var req struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Version == "" || !validVersion.MatchString(req.Version) {
		writeJSON(w, map[string]any{"ok": false, "error": "invalid version"})
		return
	}
	version := req.Version
	major := strings.SplitN(version, ".", 2)[0]
	if err := lerdNode.Active().Install(major); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// allowedContainer validates that a container name is a known lerd container.
// A site plugin process unit carries its site after an _.
var allowedContainer = regexp.MustCompile(`^lerd-[a-z0-9-]+(_[A-Za-z0-9][A-Za-z0-9_-]*)?$`)

func handleLogs(w http.ResponseWriter, r *http.Request) {
	container := strings.TrimPrefix(r.URL.Path, "/api/logs/")
	if !allowedContainer.MatchString(container) {
		http.Error(w, "unknown container", http.StatusNotFound)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // tell nginx not to buffer

	// Flush headers immediately so the EventSource client fires `onopen` even
	// when the container is idle (e.g. dnsmasq with no log-queries). Without
	// this, scanner.Scan below blocks before any bytes hit the wire and the
	// browser's "live" indicator never turns on.
	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	// If no container exists for this unit, route to the platform log stream
	// (file tail for native services) or report not-running for container units.
	if exists, _ := podman.ContainerExists(container); !exists {
		if isContainerUnit(container) {
			fmt.Fprintf(w, "data: container %s is not running\n\n", container)
			flusher.Flush()
			return
		}
		// Native service (dns, watcher, ui) — stream from log file.
		streamUnitLogs(w, r, container)
		return
	}

	tail := "100"
	if r.Header.Get("Last-Event-ID") != "" {
		tail = "0"
	}

	// Wrap r.Context() in a cancel so the worker-mode migration can kill
	// this stream pre-emptively. Otherwise its `podman logs -f` child holds
	// a gvproxy slot and races the migration's `podman rm -f` against the
	// same container, jamming the podman API socket.
	streamCtx, streamCancel := context.WithCancel(r.Context())
	defer streamCancel()
	if isFrameworkWorkerUnit(container) {
		defer logStreams.Register(container, streamCancel)()
	}

	pr, pw := io.Pipe()
	cmd := podman.UnitCmdContext(streamCtx, container, "logs", "-f", "--tail", tail, container)
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		fmt.Fprintf(w, "data: error starting logs: %s\n\n", err.Error())
		flusher.Flush()
		return
	}

	go func() {
		cmd.Wait() //nolint:errcheck
		pw.Close()
	}()

	var lineID int
	scanner := bufio.NewScanner(pr)
	for scanner.Scan() {
		line := scanner.Text()
		// Escape backslashes and encode as a single SSE data line.
		escaped := strings.ReplaceAll(line, "\\", "\\\\")
		lineID++
		fmt.Fprintf(w, "id: %d\ndata: %s\n\n", lineID, escaped)
		flusher.Flush()
		if r.Context().Err() != nil {
			break
		}
	}
	if cmd.Process != nil {
		cmd.Process.Kill() //nolint:errcheck
	}
}

// allowedQueueUnit validates a site or worker segment of a log stream path.
// Custom worker names in .lerd.yaml and site handles are free-form apart from
// whitespace, so underscores and capitals have to pass or their logs 404.
var allowedQueueUnit = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// SettingsResponse is the response for GET /api/settings.
type SettingsResponse struct {
	AutostartOnLogin          bool     `json:"autostart_on_login"`
	StartOnDashboardOpen      bool     `json:"start_on_dashboard_open"`
	WorkerExecMode            string   `json:"worker_exec_mode"`
	WorkerModeApplies         bool     `json:"worker_mode_applies"` // true on macOS only
	PHPRuntime                string   `json:"php_runtime"`
	PHPRuntimeApplies         bool     `json:"php_runtime_applies"`       // macOS only, both architectures
	PHPRuntimeSwitching       bool     `json:"php_runtime_switching"`     // a switch is running; every red row below is transient
	ContainerRuntime          string   `json:"container_runtime"`         // podman or apple
	ContainerRuntimeApplies   bool     `json:"container_runtime_applies"` // Apple silicon macOS only
	IdleSuspendEnabled        bool     `json:"idle_suspend_enabled"`
	IdleSuspendTimeoutMinutes int      `json:"idle_suspend_timeout_minutes"`
	IdleSuspendServices       bool     `json:"idle_suspend_services"`
	PHPFPMOnDemand            bool     `json:"php_fpm_ondemand"`
	DNSEnabled                bool     `json:"dns_enabled"`
	DNSUpstream               []string `json:"dns_upstream"`          // pinned upstreams, empty = auto-detect
	DNSUpstreamDetected       []string `json:"dns_upstream_detected"` // what auto-detection currently sees
	TrayEnabled               bool     `json:"tray_enabled"`
	BetaUpdates               bool     `json:"beta_updates"`
	WorktreeSibling           bool     `json:"worktree_sibling"` // new worktrees go next to the project, not inside it
	Theme                     string   `json:"theme"`            // dashboard colour theme id, empty = the default
	Setup                     string   `json:"setup"`            // first-run checklist: "", "active" or "done"
	MCPGlobal                 bool     `json:"mcp_global"`       // lerd's MCP server is registered with the AI assistants
	MachineAutoStop           bool     `json:"machine_auto_stop"`
	MachineAutoStopApplies    bool     `json:"machine_auto_stop_applies"` // macOS on native PHP only
}

func handleSettings(w http.ResponseWriter, _ *http.Request) {
	cfg, _ := config.LoadGlobal()
	mode := config.WorkerExecModeExec
	idleEnabled := false
	idleMinutes := int(config.DefaultIdleSuspendTimeout / time.Minute)
	idleServices := false
	fpmOnDemand := false
	dnsEnabled := true
	startOnOpen := false
	trayEnabled := true
	theme := ""
	setup := ""
	betaUpdates := false
	worktreeSibling := false
	var dnsUpstream []string
	if cfg != nil {
		mode = cfg.WorkerExecMode()
		idleEnabled = cfg.IdleSuspend.Enabled
		idleMinutes = int(cfg.IdleSuspendTimeout() / time.Minute)
		idleServices = cfg.IdleSuspend.Services
		fpmOnDemand = cfg.PHP.FPMOnDemand
		dnsEnabled = cfg.DNSManaged()
		dnsUpstream = cfg.DNS.Upstream
		startOnOpen = cfg.Autostart.OnDashboardOpen
		trayEnabled = cfg.IsTrayEnabled()
		theme = cfg.UI.Theme
		setup = cfg.UI.Setup
		betaUpdates = cfg.IsBetaChannel()
		worktreeSibling = cfg.WorktreeLocation == "sibling"
	}
	writeJSON(w, SettingsResponse{
		AutostartOnLogin:          lerdSystemd.IsAutostartEnabled(),
		StartOnDashboardOpen:      startOnOpen,
		WorkerExecMode:            mode,
		PHPRuntime:                cfg.PHPRuntimeMode(),
		PHPRuntimeSwitching:       config.RuntimeSwitchInProgress(),
		PHPRuntimeApplies:         nativeRuntimeApplies(runtime.GOOS, runtime.GOARCH),
		ContainerRuntime:          cfg.ContainerRuntimeMode(),
		ContainerRuntimeApplies:   containerRuntimeApplies(runtime.GOOS, runtime.GOARCH),
		WorkerModeApplies:         platform.Current.WorkerModes,
		IdleSuspendEnabled:        idleEnabled,
		IdleSuspendTimeoutMinutes: idleMinutes,
		IdleSuspendServices:       idleServices,
		PHPFPMOnDemand:            fpmOnDemand,
		DNSEnabled:                dnsEnabled,
		DNSUpstream:               dnsUpstream,
		DNSUpstreamDetected:       dns.ReadUpstreamDNS(),
		TrayEnabled:               trayEnabled,
		Theme:                     theme,
		Setup:                     setup,
		BetaUpdates:               betaUpdates,
		WorktreeSibling:           worktreeSibling,
		MCPGlobal:                 mcpConfigured(),
		MachineAutoStop:           cfg != nil && cfg.MachineAutoStop,
		MachineAutoStopApplies:    nativeRuntimeApplies(runtime.GOOS, runtime.GOARCH) && cfg.PHPRuntimeMode() == config.PHPRuntimeNative,
	})
}

// handleSettingsIdleSuspend sets the global idle-suspend policy (a single on/off
// + timeout, not per site). The timeout arrives as whole minutes from the UI and
// is stored as a Go duration string.
func handleSettingsIdleSuspend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		// An omitted field is left as it is.
		Enabled        *bool `json:"enabled"`
		TimeoutMinutes *int  `json:"timeout_minutes"`
		Services       *bool `json:"services"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if body.TimeoutMinutes != nil && *body.TimeoutMinutes < 1 {
		writeJSON(w, map[string]any{"ok": false, "error": "timeout must be at least 1 minute"})
		return
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if body.Enabled != nil {
		cfg.IdleSuspend.Enabled = *body.Enabled
	}
	if body.TimeoutMinutes != nil {
		cfg.IdleSuspend.Timeout = (time.Duration(*body.TimeoutMinutes) * time.Minute).String()
	}
	if body.Services != nil {
		cfg.SetIdleServices(*body.Services)
	}
	if err := config.SaveGlobal(cfg); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Persisted flag is the boot source of truth; this signal makes the running
	// watcher start the session, or resume all workers and tear it down, now.
	if body.Enabled != nil {
		if *body.Enabled {
			activityping.Enable()
		} else {
			activityping.Disable()
		}
	}
	// Ondemand PHP-FPM children follow the same timeout.
	if body.TimeoutMinutes != nil {
		if err := reloadFPMPools(); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": "timeout saved, but reloading PHP-FPM failed: " + err.Error()})
			return
		}
	}
	writeJSON(w, map[string]any{"ok": true})
}

var reloadFPMPools = podman.ReloadFPMPools

// handleSettingsDNSUpstream pins (or clears) the upstream DNS servers dnsmasq
// forwards non-.test queries to. An empty list restores auto-detection. On
// success it rewrites the dnsmasq config and restarts lerd-dns so the change
// takes effect without a manual `lerd install`.
func handleSettingsDNSUpstream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Upstream []string `json:"upstream"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	cleaned := make([]string, 0, len(body.Upstream))
	for _, entry := range body.Upstream {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		norm, ok := dns.NormalizeUpstreamEntry(entry)
		if !ok {
			writeJSON(w, map[string]any{"ok": false, "error": "invalid upstream: " + entry})
			return
		}
		cleaned = append(cleaned, norm)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	refreshRouting := dns.HasHostLocalUpstream(cfg.DNS.Upstream) || dns.HasHostLocalUpstream(cleaned)
	cfg.DNS.Upstream = cleaned
	if err := config.SaveGlobal(cfg); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if cfg.DNSManaged() {
		if err := dns.WriteDnsmasqConfig(config.DnsmasqDir()); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": "saved, but rewriting the lerd-dns config failed: " + err.Error()})
			return
		}
		if err := podman.RestartUnit("lerd-dns"); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": "saved, but restarting lerd-dns failed: " + err.Error()})
			return
		}
		if refreshRouting {
			if err := dns.RefreshUpstreamRouting(); err != nil {
				writeJSON(w, map[string]any{"ok": false, "error": "saved, but applying upstream DNS routing failed: " + err.Error()})
				return
			}
		}
	}
	writeJSON(w, map[string]any{"ok": true, "upstream": cleaned})
}

func handleSettingsWorkerMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if body.Mode != config.WorkerExecModeExec && body.Mode != config.WorkerExecModeContainer {
		writeJSON(w, map[string]any{"ok": false, "error": "unknown mode"})
		return
	}
	// NDJSON: stream phase events so the dashboard modal can show live
	// per-worker progress instead of a 30-60s blank spinner. Each line is
	// a cli.WorkerModePhaseEvent; the client treats {"phase":"done"} as
	// success and {"phase":"error"} as failure.
	writeLine, _ := startNDJSONStream(w, r)
	if err := cli.ApplyWorkersModeStreaming(body.Mode, func(evt cli.WorkerModePhaseEvent) {
		writeLine(evt)
	}); err != nil {
		writeLine(cli.WorkerModePhaseEvent{Phase: "error", Error: err.Error()})
	}
}

// handleWorkersHealth reports every worker unit currently in the systemd
// "failed" state, grouped per site. Reads the existing batched unit-state
// cache so polling stays cheap (no extra subprocess per request); each
// entry is enriched with the last journal line so the dashboard can show
// "why did this fail?" without a drill-down.
func handleWorkersHealth(w http.ResponseWriter, _ *http.Request) {
	unhealthy, err := cli.DetectUnhealthyWorkers()
	if err != nil {
		writeJSON(w, map[string]any{"unhealthy": []cli.UnhealthyWorker{}, "error": err.Error()})
		return
	}
	if unhealthy == nil {
		unhealthy = []cli.UnhealthyWorker{}
	}
	unhealthy = workerheal.Enrich(unhealthy)
	writeJSON(w, map[string]any{"unhealthy": unhealthy})
}

// handleWorkersHeal streams NDJSON heal events to the dashboard so the
// banner can show real per-unit progress. Heal is intentionally narrow:
// reset-failed + start; no .lerd.yaml or unit-file writes.
func handleWorkersHeal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeLine, _ := startNDJSONStream(w, r)
	if _, err := cli.HealWorkers(func(evt cli.HealEvent) {
		writeLine(evt)
	}); err != nil {
		writeLine(cli.HealEvent{Phase: "failed", Error: err.Error()})
	}
}

func handleSettingsAutostart(w http.ResponseWriter, r *http.Request) {
	enabled, ok := readEnabledBody(w, r)
	if !ok {
		return
	}
	if err := cli.ApplyAutostart(!enabled); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "autostart_on_login": enabled})
}

// handleSettingsTray turns the system tray applet on or off, applet and
// autostart unit included, for desktops that show lerd's state elsewhere.
func handleSettingsTray(w http.ResponseWriter, r *http.Request) {
	enabled, ok := readEnabledBody(w, r)
	if !ok {
		return
	}
	if _, err := cli.ApplyTray(enabled); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "tray_enabled": enabled})
}

// handleSettingsStartOnOpen records whether opening the dashboard on a stopped
// lerd should start it. Config only: the dashboard is what acts on the flag.
func handleSettingsStartOnOpen(w http.ResponseWriter, r *http.Request) {
	enabled, ok := readEnabledBody(w, r)
	if !ok {
		return
	}
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "loading config"})
		return
	}
	cfg.Autostart.OnDashboardOpen = enabled
	if err := config.SaveGlobal(cfg); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "start_on_dashboard_open": enabled})
}

// handleSettingsBetaUpdates opts a stable install into the prerelease line, so
// the update notice and `lerd update` offer betas. Config only: the update check
// reads the flag. An install already running a beta follows the beta line with
// or without it.
func handleSettingsBetaUpdates(w http.ResponseWriter, r *http.Request) {
	enabled, ok := readEnabledBody(w, r)
	if !ok {
		return
	}
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "loading config"})
		return
	}
	cfg.SetBetaChannel(enabled)
	if err := config.SaveGlobal(cfg); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	lerdUpdate.ForgetCachedLatest()
	writeJSON(w, map[string]any{"ok": true, "beta_updates": enabled})
}

func handleSettingsWorktreeSibling(w http.ResponseWriter, r *http.Request) {
	enabled, ok := readEnabledBody(w, r)
	if !ok {
		return
	}
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "loading config"})
		return
	}
	// Off clears the key rather than writing "inside", so config.yaml only
	// carries the setting while it differs from the default.
	cfg.WorktreeLocation = ""
	if enabled {
		cfg.WorktreeLocation = "sibling"
	}
	if err := config.SaveGlobal(cfg); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "worktree_sibling": enabled})
}

// uiUnit is the unit this process runs as, and runStart is cli.RunStart
// indirected so a test can assert the dashboard never asks the start to restart
// it: that boots this process out of launchd half way through the sequence.
const uiUnit = "lerd-ui"

var runStart = cli.RunStart

// runStop is cli.RunStop and pollContainers the read-back after a start or
// stop, indirected so a test can count it without podman.
var (
	runStop        = cli.RunStop
	pollContainers = readBackContainers
)

// readBackContainers polls the containers and drops the cached payloads built
// from the old state, which would otherwise be served until the coalesced
// publish rebuilds them.
func readBackContainers() {
	podman.Cache.PollNow()
	for _, kind := range []string{eventbus.KindStatus, eventbus.KindServices, eventbus.KindSites} {
		snapshots.Invalidate(kind)
	}
}

// startLerd and stopLerd read the containers back as soon as they finish: with
// no dashboard open the cache polls once a minute, and the tray showed a
// stopped lerd as running until it did.
func startLerd(emit func(cli.StartEvent)) error {
	defer pollContainers()
	return runStart(emit, uiUnit)
}

func stopLerd() error {
	defer pollContainers()
	return runStop()
}

// handleLerdStart runs the same start as the CLI and streams its progress, so
// the dashboard's start button reports each stage and unit rather than hanging
// on a request that can take minutes.
//
// lerd-ui is skipped: starting a unit boots it out of launchd first, which is a
// SIGTERM to this very process, so asking for our own unit would kill the start
// half way and leave the dashboard down behind a 502.
func handleLerdStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeLine, _ := startNDJSONStream(w, r)
	if err := startLerd(func(evt cli.StartEvent) { writeLine(evt) }); err != nil {
		writeLine(cli.StartEvent{Phase: "failed", Error: err.Error()})
	}
}

func handleLerdStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := stopLerd(); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func handleLerdQuit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Respond before quitting so the browser receives the response.
	writeJSON(w, map[string]any{"ok": true})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	go cli.RunQuit() //nolint:errcheck
}

// handleLerdUpdateTerminal opens the host's terminal emulator running
// `lerd update`. It requires dashboard-control authority. Uses os.Executable()
// because the spawned shell does not load the user's interactive PATH.
func handleLerdUpdateTerminal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	self, err := os.Executable()
	if err != nil || self == "" {
		self = "lerd"
	}
	if err := openTerminalCommand(buildUpdateScript(self)); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// buildUpdateScript returns the sh -c payload the spawned terminal runs.
// Extracted so tests can pin the absolute-path quoting without launching
// a real terminal emulator.
func buildUpdateScript(executable string) string {
	return podman.ShellQuote(executable) + ` update; echo; printf 'Press Enter to close...'; read -r _`
}

// knownTerminalCommands is the fallback list for running a script, and the
// source of the flags namedTerminalCommand reuses when the chosen terminal is
// one of them.
func knownTerminalCommands(script string) []terminalCmd {
	combined := "sh -c " + podman.ShellQuote(script)
	return []terminalCmd{
		{"kitty", []string{"sh", "-c", script}},
		{"foot", []string{"sh", "-c", script}},
		{"alacritty", []string{"-e", "sh", "-c", script}},
		{"wezterm", []string{"start", "--", "sh", "-c", script}},
		{"ghostty", []string{"-e", combined}},
		{"ptyxis", []string{"--", "sh", "-c", script}},
		{"konsole", []string{"--separate", "-e", "sh", "-c", script}},
		{"gnome-terminal", []string{"--", "sh", "-c", script}},
		{"xfce4-terminal", []string{"-e", combined}},
		{"tilix", []string{"-e", combined}},
		{"terminator", []string{"-e", combined}},
		{"xterm", []string{"-e", "sh", "-c", script}},
	}
}

// namedTerminalCommand builds the invocation for a terminal named by the user
// or the desktop, the script counterpart of namedTerminal. The flags lerd
// already knows win over the generic `-e sh -c`, which kitty and foot reject.
func namedTerminalCommand(name, script string) terminalCmd {
	for _, t := range knownTerminalCommands(script) {
		if t.bin == filepath.Base(name) {
			return terminalCmd{name, t.args}
		}
	}
	return terminalCmd{name, []string{"-e", "sh", "-c", script}}
}

// terminalScriptCandidates returns the ordered emulator candidates for running
// a script. Same precedence as terminalDirCandidates: $TERMINAL, then the
// terminal the desktop is set to use, then the fixed list. macOS is absent from
// the middle step because its chosen terminal is a bundle id, and `open -b`
// takes a file rather than a command to run.
func terminalScriptCandidates(script string) []terminalCmd {
	candidates := []terminalCmd{}
	if t := os.Getenv("TERMINAL"); t != "" {
		candidates = append(candidates, namedTerminalCommand(t, script))
	}
	if t := defaultTerminal(); t != "" {
		candidates = append(candidates, namedTerminalCommand(t, script))
	}
	candidates = append(candidates, knownTerminalCommands(script)...)
	return append(candidates, osFallbackScriptTerminals(script)...)
}

// openTerminalCommand opens the user's terminal emulator and runs the given
// shell script in it.
// terminalEnv is what a spawned terminal runs with: the graphical session keys
// it needs to reach the display, and lerd's bin directory on PATH. A store
// command that calls php or lerd has to resolve them the same way it does
// through `lerd run` and the dashboard's own runner, both of which set this
// PATH; without it the emulator inherits whatever the user's service manager
// happened to import and a declared command can fail as not found.
func terminalEnv() []string {
	return append(terminalBaseEnv(), "PATH="+config.PathWithBinDir())
}

func openTerminalCommand(script string) error {
	for _, t := range terminalScriptCandidates(script) {
		bin, err := exec.LookPath(t.bin)
		if err != nil {
			continue
		}
		name, args := lerdSystemd.OwnScope(bin, t.args)
		cmd := exec.Command(name, args...)
		cmd.Env = terminalEnv()
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	return fmt.Errorf("no terminal emulator found; set $TERMINAL or install kitty, foot, alacritty, wezterm, ghostty, ptyxis, konsole, or gnome-terminal")
}

// appleScriptStr returns an AppleScript string expression for s.
// AppleScript has no escape sequences; double quotes are spliced in via & quote &.
func appleScriptStr(s string) string {
	parts := strings.Split(s, `"`)
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = `"` + p + `"`
	}
	return strings.Join(quoted, " & quote & ")
}

func handleXdebugAction(w http.ResponseWriter, r *http.Request) {
	// path: /api/xdebug/{version}/on[?mode=MODE] or /api/xdebug/{version}/off
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/xdebug/"), "/")
	if len(parts) != 2 || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	version, action := parts[0], parts[1]
	if !validVersion.MatchString(version) || (action != "on" && action != "off") {
		http.NotFound(w, r)
		return
	}

	applyMode := ""
	applyStart := "yes"
	if action == "on" {
		applyMode = r.URL.Query().Get("mode")
		if applyMode == "" {
			applyMode = "debug"
		}
		// The dashboard doesn't expose on-demand (start_with_request=trigger), so
		// preserve whatever the CLI last set instead of silently resetting a user's
		// on-demand choice back to connect-on-every-request.
		if cfg, err := config.LoadGlobal(); err == nil {
			applyStart = cfg.GetXdebugStart(version)
		}
	}

	res, err := xdebugops.ApplyWithStart(version, applyMode, applyStart)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if res.RestartErr != nil {
		fmt.Printf("[WARN] restart %s: %v\n", xdebugops.FPMUnit(version), res.RestartErr)
	}
	// Per-site FrankenPHP and custom-FPM containers mount the same per-version
	// 99-xdebug.ini, so the shared-FPM restart above doesn't reach them; restart
	// them too or the toggle is a silent no-op on those sites.
	podman.RestartSiteContainersForVersion(version)
	writeJSON(w, map[string]any{"ok": true, "xdebug_enabled": res.Enabled, "xdebug_mode": res.Mode})
}

func handleWatcherStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := lerdSystemd.StartService("lerd-watcher"); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// setWorktreeDBIsolated forwards to cli.SetWorktreeDBIsolated; the shared
// implementation in cli is also used by `lerd db:isolate`.
func setWorktreeDBIsolated(site *config.Site, branch string, isolated bool, source string) error {
	return cli.SetWorktreeDBIsolated(site, branch, isolated, source)
}

// ensureWorktreeEnvIfBranch materialises the worktree's .env when the request
// targets a worktree, so Laravel's env() works on freshly added worktrees
// where .env hasn't been carried over yet. Cheap and idempotent.
func ensureWorktreeEnvIfBranch(site *config.Site, branch string) {
	if branch == "" {
		return
	}
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return
	}
	for _, wt := range worktrees {
		if wt.Branch == branch {
			gitpkg.EnsureWorktreeEnv(site.Path, wt.Path, wt.Domain, site.Secured)
			return
		}
	}
}

// siteAppName labels a sites-dashboard tile by its app name instead of just the
// URL. Thin wrapper over siteinfo.AppName so the web and the TUI share one
// implementation; see there for where the name comes from.
func siteAppName(frameworkName, sitePath string) string {
	return siteinfo.AppName(frameworkName, sitePath)
}

// siteHasEnv reports whether the site root contains a .env file. Cheap,
// stat-only check used to decide whether to surface the Env tab in the UI.
// projectJSRuntime returns the .lerd.yaml js_runtime pin ("bun"/"node") for a
// site path, or "" when unset. LoadProjectConfig is cached so this is cheap.
func projectJSRuntime(sitePath string) string {
	if sitePath == "" {
		return ""
	}
	if proj, err := config.LoadProjectConfig(sitePath); err == nil && proj != nil {
		return proj.JSRuntime
	}
	return ""
}

// frameworkEnvFile resolves the dotenv file a framework actually reads, relative
// to dir (Laravel ".env", CakePHP "config/.env", Symfony ".env.local"). ok is
// false for frameworks whose env is PHP source (WordPress wp-config.php, etc.):
// those are out of scope for the flat key=value editor and get no Env tab. With
// no known framework it defaults to ".env".
func frameworkEnvFile(frameworkName, dir string) (file string, ok bool) {
	// GetFrameworkForDir (not GetFramework) so the tab resolves against the same
	// version-aware store definition the env wiring and doctor use; GetFramework
	// returns the Go built-in and ignores the per-version store yaml.
	fw, found := config.GetFrameworkForDir(frameworkName, dir)
	if !found {
		return ".env", true
	}
	file, format := fw.Env.Resolve(dir)
	if format != "dotenv" {
		return "", false
	}
	// The declared path comes from framework yaml and is joined onto dir for
	// read/write/backup; reject anything that escapes the site (absolute or
	// ../.. traversal) so a bad declaration can't reach ../../.ssh/config.
	// Symlinks are deliberately followed: a project sharing one .env through a
	// symlink is a real layout, and it is the same file the CLI, the doctor and
	// the service wiring already read.
	if !filepath.IsLocal(file) {
		return "", false
	}
	return file, true
}

func siteHasEnv(frameworkName, sitePath string) bool {
	if sitePath == "" {
		return false
	}
	file, ok := frameworkEnvFile(frameworkName, sitePath)
	if !ok {
		return false
	}
	info, err := os.Stat(filepath.Join(sitePath, file))
	return err == nil && !info.IsDir()
}

// siteHasEnvOverrides reports whether the project declares env_overrides in its
// .lerd.yaml, which lerd uses for per-tenant/per-worktree subdomain templating.
// The UI warns when grouping a secondary under such a main, since the chosen
// subdomain is carved out of the main's wildcard tenant space.
func siteHasEnvOverrides(sitePath string) bool {
	if sitePath == "" {
		return false
	}
	cfg, err := config.LoadProjectConfig(sitePath)
	return err == nil && cfg != nil && len(cfg.EnvOverrides) > 0
}

// resolveSitePath returns the filesystem path for the site or one of its
// worktrees. Empty branch = site.Path; a known branch = wt.Path; an unknown
// branch = "" so callers can 404 without leaking parent logs.
func resolveSitePath(site *config.Site, branch string) string {
	if branch == "" {
		return site.Path
	}
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return ""
	}
	for _, wt := range worktrees {
		if wt.Branch == branch {
			return wt.Path
		}
	}
	return ""
}

// handleAppLogs serves application-level log files (e.g. Laravel's storage/logs/*.log).
//
//	GET /api/app-logs/{domain}[?branch=<sanitized>]            → list available log files
//	GET /api/app-logs/{domain}/{filename}[?branch=<sanitized>] → parsed log entries
//
// When ?branch= is set, files are read from that worktree's checkout directory
// rather than the parent site's path, scoping logs to the active branch.
func handleAppLogs(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/app-logs/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}

	domain := parts[0]
	site, err := config.FindSiteByDomain(domain)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	basePath := resolveSitePath(site, r.URL.Query().Get("branch"))
	if basePath == "" {
		http.NotFound(w, r)
		return
	}

	fwName := site.Framework
	if fwName == "" {
		fwName, _ = config.DetectFrameworkForDir(basePath)
	}
	fw, hasFw := config.GetFramework(fwName)
	if !hasFw || len(fw.Logs) == 0 {
		writeJSON(w, map[string]any{"files": []any{}, "entries": []any{}})
		return
	}

	// POST /api/app-logs/{domain}/clear deletes the matched log files to reclaim
	// disk. It requires dashboard-control authority.
	if len(parts) == 2 && parts[1] == "clear" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !hasHostActionAuthority(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		handleAppLogsClear(w, basePath, fw.Logs)
		return
	}

	if len(parts) == 1 {
		files, _ := applog.DiscoverLogFiles(basePath, fw.Logs)
		if files == nil {
			files = []applog.LogFile{}
		}
		writeJSON(w, map[string]any{"files": files})
		return
	}

	filename := parts[1]
	for _, c := range filename {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			http.NotFound(w, r)
			return
		}
	}

	fullPath := applog.ResolveLogFilePath(basePath, fw.Logs, filename)
	if fullPath == "" {
		http.NotFound(w, r)
		return
	}

	maxEntries := 100
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if n, err := fmt.Sscanf(limitStr, "%d", &maxEntries); err != nil || n != 1 {
			maxEntries = 100
		}
		if maxEntries <= 0 {
			maxEntries = 0 // 0 means unlimited
		}
	}

	format := applog.FormatForFile(fw.Logs, filename)

	// An offset pages through the whole file, newest first; a file of tens of
	// megabytes sent in one response is more than the dashboard can render.
	if offsetStr := r.URL.Query().Get("offset"); offsetStr != "" {
		offset, err := strconv.Atoi(offsetStr)
		if err != nil || offset < 0 || maxEntries == 0 {
			http.Error(w, "offset needs a non-negative number and a positive limit", http.StatusBadRequest)
			return
		}
		// The newest page is what the tab polls, so it keeps the cheap tail
		// read; only reaching back into history parses the whole file.
		if offset == 0 {
			page, err := applog.ParseFile(fullPath, format, maxEntries)
			if err != nil {
				writeJSON(w, map[string]any{"entries": []any{}, "error": err.Error()})
				return
			}
			if page == nil {
				page = []applog.LogEntry{}
			}
			info, statErr := os.Stat(fullPath)
			more := len(page) == maxEntries || (statErr == nil && info.Size() > applog.MaxReadBytes)
			writeJSONRevalidated(w, r, map[string]any{"entries": page, "more": more})
			return
		}
		all, err := applog.ParseFile(fullPath, format, 0)
		if err != nil {
			writeJSON(w, map[string]any{"entries": []any{}, "error": err.Error()})
			return
		}
		page, more := applog.Page(all, offset, maxEntries)
		if tail, err := applog.ParseFile(fullPath, format, applog.MaxReadBytes); err == nil {
			applog.MarkPastTail(page, offset, len(tail))
		}
		writeJSONRevalidated(w, r, map[string]any{"entries": page, "more": more})
		return
	}

	entries, err := applog.ParseFile(fullPath, format, maxEntries)
	if err != nil {
		writeJSON(w, map[string]any{"entries": []any{}, "error": err.Error()})
		return
	}
	if entries == nil {
		entries = []applog.LogEntry{}
	}
	writeJSONRevalidated(w, r, map[string]any{"entries": entries})
}

// handleBrowse returns a listing of directories for the file browser.
func handleBrowse(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = home
	}
	dir = filepath.Clean(dir)

	entries, err := os.ReadDir(dir)
	if err != nil {
		writeJSON(w, map[string]any{"error": err.Error()})
		return
	}

	type dirEntry struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	var dirs []dirEntry
	// Always include parent
	parent := filepath.Dir(dir)
	if parent != dir {
		dirs = append(dirs, dirEntry{Name: "..", Path: parent})
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dirs = append(dirs, dirEntry{Name: e.Name(), Path: filepath.Join(dir, e.Name())})
	}
	writeJSON(w, map[string]any{"current": dir, "dirs": dirs})
}

// failureMessage extracts why a lerd command failed from its output. A failure
// is printed as a "✗" line followed by any guidance, so everything from that
// marker on is the message; without one, the last non-empty line is the best
// available. Trimmed so the modal shows a sentence rather than a wall of output.
func failureMessage(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")

	var parts []string
	if from := lastFailureMarker(lines); from >= 0 {
		// "<step>: exit status 1" only says a child process failed. The child
		// printed why just above it, so that leads the message.
		if exitStatusOnly.MatchString(cleanOutputLine(lines[from])) {
			// Capped on its own so a long reason can't push the failing
			// step's name off the end.
			if reason := strings.Join(stepFailureReason(lines[:from]), " — "); reason != "" {
				parts = append(parts, truncate(reason, 200))
			}
		}
		parts = append(parts, nonEmptyOutputLines(lines[from:])...)
	} else if t := lastOutputLine(lines); t != "" {
		parts = append(parts, t)
	}

	msg := strings.Join(parts, " — ")
	if msg == "" {
		msg = strings.TrimSpace(out)
	}
	if len(msg) > 300 {
		return strings.TrimSpace(msg[:300]) + "…"
	}
	return msg
}

var exitStatusOnly = regexp.MustCompile(`^([^:]+: )?exit status \d+$`)

// stepFailureReason returns why the failing step said it failed: its own "✗"
// line, else an exception's message, else its last line. A "→" line opens a
// step, so output from earlier steps is never borrowed.
func stepFailureReason(lines []string) []string {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "→") {
			lines = lines[i+1:]
			break
		}
	}
	if from := lastFailureMarker(lines); from >= 0 {
		return nonEmptyOutputLines(lines[from:])
	}
	if msg := exceptionMessage(lines); msg != "" {
		return []string{msg}
	}
	if t := lastOutputLine(lines); t != "" {
		return []string{t}
	}
	return nil
}

// exceptionHeading matches the line Composer (Symfony Console) prints above an
// error's message, such as "In JsonFile.php line 347:".
var exceptionHeading = regexp.MustCompile(`^In \S+ line \d+:$`)

// exceptionMessage returns the paragraph under the first exception heading.
// Composer follows it with the command's usage, so its last line isn't the
// reason.
func exceptionMessage(lines []string) string {
	for i, line := range lines {
		if !exceptionHeading.MatchString(cleanOutputLine(line)) {
			continue
		}
		var msg []string
		for _, next := range lines[i+1:] {
			t := cleanOutputLine(next)
			if t == "" && len(msg) > 0 {
				break
			}
			if t != "" {
				msg = append(msg, t)
			}
		}
		return strings.Join(msg, " ")
	}
	return ""
}

func lastFailureMarker(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "✗") {
			return i
		}
	}
	return -1
}

func lastOutputLine(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if t := cleanOutputLine(lines[i]); t != "" {
			return t
		}
	}
	return ""
}

func nonEmptyOutputLines(lines []string) []string {
	var out []string
	for _, line := range lines {
		if t := cleanOutputLine(line); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func cleanOutputLine(line string) string {
	return strings.TrimSpace(strings.ReplaceAll(line, "✗", ""))
}

// SiteReorderRequest is the JSON body for POST /api/sites/reorder.
type SiteReorderRequest struct {
	Order []string `json:"order"` // site names in the desired display order
}

func handleSiteReorder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}

	var req SiteReorderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, SiteActionResponse{Error: "invalid request body"})
		return
	}
	if err := config.ReorderSites(req.Order); err != nil {
		writeJSON(w, SiteActionResponse{Error: err.Error()})
		return
	}
	writeJSON(w, SiteActionResponse{OK: true})
}

type labeledOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// worktreeBuildOptions enumerates the asset-build choices the dashboard's "Add
// worktree" form should offer for site: "Automatic", every framework worker
// eligible to replace the build at the parent checkout, every package.json
// build script, and "Skip". The parent path is used as a proxy for the
// not-yet-created worktree (a fresh worktree is a checkout of the same tree).
func worktreeBuildOptions(site *config.Site) []labeledOption {
	// Host-proxy worktrees run a dev server continuously; there is no
	// build-then-serve step to choose, so the Assets picker is omitted.
	if site.IsHostProxy() {
		return nil
	}
	opts := []labeledOption{{Value: "auto", Label: "Automatic (recommended)"}}
	var workers map[string]config.FrameworkWorker
	if fw, ok := config.GetFrameworkForDir(site.Framework, site.Path); ok {
		workers = fw.Workers
	}
	for _, name := range cli.EligibleBuildReplacers(site, site.Path) {
		label := name
		if w, ok := workers[name]; ok && w.Label != "" {
			label = w.Label
		}
		opts = append(opts, labeledOption{Value: "worker:" + name, Label: "Use " + label + " (asset worker)"})
	}
	for _, s := range cli.AvailableBuildScripts(site.Path) {
		opts = append(opts, labeledOption{Value: "script:" + s, Label: "npm run " + s})
	}
	opts = append(opts, labeledOption{Value: "skip", Label: "Skip, I'll build the assets myself"})
	return opts
}

// worktreeDBOptions enumerates the database choices for the "Add worktree"
// form. Without a branch it returns the generic set (share / isolated empty /
// clone from main / clone from each isolated worktree). With a branch it
// mirrors `lerd worktree add`'s prompt: when a preserved isolated DB exists
// for that branch it adds "reuse" and "reset" and drops the plain "empty".
func worktreeDBOptions(site *config.Site, branch string) []labeledOption {
	if cli.WorktreeUsesSQLite(site) {
		return []labeledOption{{Value: "share", Label: "Copy of main's SQLite database"}}
	}
	var opts []labeledOption
	var preserved config.WorktreeDBEntry
	hasPreserved := false
	if branch != "" {
		if e, ok, _ := config.FindWorktreeDB(site.Name, branch); ok {
			preserved, hasPreserved = e, true
		}
	}
	if hasPreserved {
		opts = append(opts,
			labeledOption{Value: "reuse", Label: "Reuse preserved isolated DB " + preserved.DBName},
			labeledOption{Value: "reset", Label: "Reset preserved DB " + preserved.DBName + " to a fresh empty schema (drops data)"},
		)
	}
	opts = append(opts, labeledOption{Value: "share", Label: "Share parent's database"})
	if !hasPreserved {
		opts = append(opts, labeledOption{Value: "empty", Label: "Isolated database, empty schema"})
	}
	opts = append(opts, labeledOption{Value: "clone-main", Label: "Isolated database, cloned from main"})
	if worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain()); err == nil {
		for _, wt := range worktrees {
			if wt.Branch == branch {
				continue
			}
			if _, ok, _ := config.FindWorktreeDB(site.Name, wt.Branch); ok {
				opts = append(opts, labeledOption{Value: "clone-" + wt.Branch, Label: "Isolated database, cloned from " + wt.Branch})
			}
		}
	}
	return opts
}

// worktreeBranchCandidates returns the branches a new worktree can target:
// local branches not already checked out in some worktree, plus remote-tracking
// branches that don't yet have a local counterpart (git dwims `worktree add
// <path> origin/x` into a new local branch `x`). It also returns the branch
// HEAD currently points at in the main checkout. Both slices are non-nil so the
// JSON response is always an array, never null.
func worktreeBranchCandidates(sitePath string) (local []string, remote []string, current string) {
	local, remote = []string{}, []string{}
	current = strings.TrimSpace(runGitOutput(sitePath, "symbolic-ref", "--short", "-q", "HEAD"))

	checkedOut := map[string]bool{}
	for _, line := range strings.Split(runGitOutput(sitePath, "worktree", "list", "--porcelain"), "\n") {
		if b := strings.TrimPrefix(line, "branch refs/heads/"); b != line {
			checkedOut[strings.TrimSpace(b)] = true
		}
	}
	localSet := map[string]bool{}
	for _, b := range strings.Split(runGitOutput(sitePath, "for-each-ref", "--format=%(refname:short)", "refs/heads/"), "\n") {
		b = strings.TrimSpace(b)
		if b == "" {
			continue
		}
		localSet[b] = true
		if !checkedOut[b] {
			local = append(local, b)
		}
	}
	for _, b := range strings.Split(runGitOutput(sitePath, "for-each-ref", "--format=%(refname:short)", "refs/remotes/"), "\n") {
		b = strings.TrimSpace(b)
		// Skip the remote's symbolic HEAD (e.g. "origin" or "origin/HEAD")
		// and any remote whose tracking name already exists locally.
		if b == "" || strings.HasSuffix(b, "/HEAD") || !strings.Contains(b, "/") {
			continue
		}
		if localSet[b[strings.LastIndex(b, "/")+1:]] {
			continue
		}
		remote = append(remote, b)
	}
	return local, remote, current
}

// runGitOutput is a thin wrapper around gitpkg.Output that swallows the
// error and returns "" on failure, matching the call-sites that treat
// missing branches / refs as benign empty lists rather than errors to
// surface in the UI.
func runGitOutput(dir string, args ...string) string {
	out, err := gitpkg.Output(dir, args...)
	if err != nil {
		return ""
	}
	return out
}

// handleSiteWorktreeOptions answers GET /api/sites/worktree-options?domain=...
// [&branch=...] with the choices the "Add worktree" modal needs.
func handleSiteWorktreeOptions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	site, err := config.FindSiteByDomain(r.URL.Query().Get("domain"))
	if err != nil {
		writeJSON(w, map[string]any{"error": "site not found"})
		return
	}
	branch := ""
	if raw := r.URL.Query().Get("branch"); raw != "" {
		branch = gitpkg.BranchKey(site.Path, raw)
	}
	localBranches, remoteBranches, currentBranch := worktreeBranchCandidates(site.Path)
	// A new branch can start anywhere, including at a branch open in a worktree.
	baseLocal, baseRemote := gitpkg.Branches(site.Path)
	canMigrate := false
	if _, statErr := os.Stat(filepath.Join(site.Path, "artisan")); statErr == nil {
		canMigrate = true
	}
	writeJSON(w, map[string]any{
		"local_branches":       localBranches,
		"remote_branches":      remoteBranches,
		"default_branch_label": currentBranch,
		"branch_dates":         gitpkg.BranchDates(site.Path),
		"base_local_branches":  baseLocal,
		"base_remote_branches": baseRemote,
		"build_options":        worktreeBuildOptions(site),
		"build_default":        "auto",
		"db_options":           worktreeDBOptions(site, branch),
		"can_migrate":          canMigrate,
	})
}

// handleSiteGitStatus answers GET /api/sites/git-status?domain=... with the
// working-tree state of the main checkout and each worktree, main first.
func handleSiteGitStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	site, err := config.FindSiteByDomain(r.URL.Query().Get("domain"))
	if err != nil {
		http.Error(w, "site not found", http.StatusNotFound)
		return
	}
	type checkout struct {
		Branch string `json:"branch"`
		Path   string `json:"path"`
		Main   bool   `json:"main"`
		gitpkg.Status
	}
	checkouts := []checkout{}
	// A folder the enclosing repo ignores has no git of its own to report.
	if _, ok := gitpkg.EnclosingRepo(site.Path); !ok {
		writeJSON(w, map[string]any{"checkouts": checkouts})
		return
	}
	var path, branch string
	// git lists the main checkout first; comparing paths would trip on a symlinked site path.
	seen := 0
	flush := func() {
		if path == "" {
			return
		}
		// A worktree whose directory is gone can't be read; the others still can.
		if st, err := gitpkg.ReadStatus(path); err == nil {
			checkouts = append(checkouts, checkout{Branch: branch, Path: path, Main: seen == 0, Status: st})
		}
		seen++
		path, branch = "", ""
	}
	for _, line := range strings.Split(runGitOutput(site.Path, "worktree", "list", "--porcelain"), "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			path = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "branch refs/heads/"):
			branch = strings.TrimPrefix(line, "branch refs/heads/")
		}
	}
	flush()
	writeJSON(w, map[string]any{"checkouts": checkouts})
}

// handleSiteGitDiff lists the changed files, or one file's two versions, of a
// site's own checkout, for uncommitted work, a single commit, or a pull or push.
func handleSiteGitDiff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	site, err := config.FindSiteByDomain(q.Get("domain"))
	if err != nil {
		http.Error(w, "site not found", http.StatusNotFound)
		return
	}
	dir := q.Get("path")
	if !isSiteCheckout(site.Path, dir) {
		http.Error(w, "not a checkout of this site", http.StatusBadRequest)
		return
	}
	if q.Has("commits") {
		list, err := gitpkg.ReadCommits(dir, q.Get("commits"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, list)
		return
	}
	readFiles, readVersions := gitpkg.CommitFiles, gitpkg.CommitVersions
	hash := q.Get("commit")
	if q.Has("upto") {
		readFiles, readVersions, hash = gitpkg.HeadFiles, gitpkg.HeadVersions, q.Get("upto")
	}
	// A push compares with the upstream git resolves here, so it takes no hash.
	if q.Has("outgoing") {
		readFiles = func(dir, _ string) ([]gitpkg.ChangedFile, error) { return gitpkg.OutgoingFiles(dir) }
		readVersions = func(dir, _, file string) (gitpkg.Versions, error) { return gitpkg.OutgoingVersions(dir, file) }
		hash = "@{upstream}"
	}
	if hash != "" {
		var v any
		var err error
		if q.Get("file") == "" {
			v, err = readFiles(dir, hash)
		} else {
			v, err = readVersions(dir, hash, q.Get("file"))
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, v)
		return
	}
	if q.Get("file") == "" {
		changes, err := gitpkg.ReadChanges(dir)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, changes)
		return
	}
	versions, err := gitpkg.FileVersions(dir, q.Get("section"), q.Get("file"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, versions)
}

// gitIndexLocks run one staging or commit at a time per checkout, so two quick
// clicks never read the same index, while a slow push leaves other sites alone.
var gitIndexLocks sync.Map

// handleSiteGitCommit stages, unstages and commits in one of a site's
// checkouts. GET answers the last commit's message, for amending it.
func handleSiteGitCommit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	site, err := config.FindSiteByDomain(q.Get("domain"))
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: "site not found"})
		return
	}
	dir := q.Get("path")
	if !isSiteCheckout(site.Path, dir) {
		writeJSON(w, SiteActionResponse{Error: "not a checkout of this site"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		msg, _ := gitpkg.LastMessage(dir)
		writeJSON(w, map[string]string{"message": msg})
		return
	case http.MethodPost:
	default:
		http.NotFound(w, r)
		return
	}
	var req struct {
		Op, File, Message string
		// A section header's group action sends the whole list instead of File.
		Files       []string
		Amend, Push bool
		Hunk        gitpkg.Hunk
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, SiteActionResponse{Error: "invalid request body"})
		return
	}
	mu, _ := gitIndexLocks.LoadOrStore(dir, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	release := cli.CheckoutLock(dir)
	if release == nil {
		writeJSON(w, SiteActionResponse{Error: "a branch switch or pull is running on this checkout"})
		return
	}
	defer release()
	files := req.Files
	if req.File != "" {
		files = append(files, req.File)
	}
	var out string
	switch req.Op {
	case "stage":
		err = gitpkg.Stage(dir, files...)
	case "unstage":
		err = gitpkg.Unstage(dir, files...)
	case "stage-hunk", "unstage-hunk":
		err = gitpkg.StageHunk(dir, req.File, req.Hunk, req.Op == "unstage-hunk")
	case "commit":
		out, err = gitpkg.CommitStaged(dir, req.Message, req.Amend)
		if err == nil && req.Push {
			// The commit stands either way; a failed push is said apart, to retry on its own.
			if _, pushErr := gitpkg.Push(dir); pushErr != nil {
				writeJSON(w, SiteActionResponse{OK: true, Warning: "Committed, but the push failed: " + pushErr.Error()})
				return
			}
		}
	default:
		err = fmt.Errorf("unknown git operation %s", req.Op)
	}
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: err.Error()})
		return
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	writeJSON(w, SiteActionResponse{OK: true, Message: lines[len(lines)-1]})
}

// isSiteCheckout reports whether dir is the site's main checkout or one of its
// worktrees, as `git worktree list` spells them.
func isSiteCheckout(sitePath, dir string) bool {
	if dir == "" {
		return false
	}
	for _, line := range strings.Split(runGitOutput(sitePath, "worktree", "list", "--porcelain"), "\n") {
		if line == "worktree "+dir {
			return true
		}
	}
	return false
}

// sseLineWriter buffers writes into newline-delimited SSE `data:` frames so
// arbitrary git/composer output streams cleanly to the browser.
type sseLineWriter struct {
	w   http.ResponseWriter
	f   http.Flusher
	buf []byte
}

func (s *sseLineWriter) Write(p []byte) (int, error) {
	s.buf = append(s.buf, p...)
	for {
		i := bytes.IndexByte(s.buf, '\n')
		if i < 0 {
			break
		}
		s.emit(string(s.buf[:i]))
		s.buf = s.buf[i+1:]
	}
	return len(p), nil
}

func (s *sseLineWriter) emit(line string) {
	// SSE data lines are delimited by newlines only, so backslashes need no
	// escaping; the frontend consumers pass the payload through verbatim.
	fmt.Fprintf(s.w, "data: %s\n\n", strings.TrimRight(line, "\r"))
	s.f.Flush()
}

func (s *sseLineWriter) flushTail() {
	if len(s.buf) > 0 {
		s.emit(string(s.buf))
		s.buf = nil
	}
}

// handleSiteWorktreeAdd answers POST /api/sites/worktree-add?domain=... by
// creating a git worktree and running lerd's setup pipeline, streaming
// progress as SSE and finishing with an `event: done` payload.
func handleSiteWorktreeAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	site, err := config.FindSiteByDomain(q.Get("domain"))
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: "site not found"})
		return
	}
	flusher, ok := openEventStream(w)
	if !ok {
		return
	}

	req := cli.WorktreeAddRequest{
		NewBranch:      strings.TrimSpace(q.Get("new_branch")),
		ExistingBranch: strings.TrimSpace(q.Get("existing_branch")),
		BaseRef:        strings.TrimSpace(q.Get("base_ref")),
		DBChoice:       q.Get("db"),
		RunMigrations:  q.Get("migrate") == "1" || q.Get("migrate") == "true",
		Build:          q.Get("build"),
	}
	done := func(payload map[string]any) {
		fmt.Fprintf(w, "event: done\ndata: %s\n\n", mustJSON(payload))
		flusher.Flush()
	}
	sw := &sseLineWriter{w: w, f: flusher}
	branch, _, warnings, addErr := cli.RunWorktreeAdd(site, req, sw)
	sw.flushTail()
	if addErr != nil {
		done(map[string]any{"ok": false, "error": addErr.Error(), "warnings": warnings})
		return
	}
	done(map[string]any{"ok": true, "branch": branch, "domain": siteops.WorktreeDomainOr(site, branch), "warnings": warnings})
}

// handleSiteBranchPlan answers GET /api/sites/branch-plan?domain=&branch= with
// what switching the main checkout to branch would call for.
func handleSiteBranchPlan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	site, err := config.FindSiteByDomain(r.URL.Query().Get("domain"))
	if err != nil {
		http.Error(w, "site not found", http.StatusNotFound)
		return
	}
	plan, err := cli.PlanSiteBranch(site, strings.TrimSpace(r.URL.Query().Get("branch")))
	if err != nil {
		writeJSON(w, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, plan)
}

// handleSiteBranchSwitch answers POST /api/sites/branch-switch?domain=&branch= plus
// the chosen steps (composer, js, migrate, snapshot, restore, create, base), streaming
// their output; the done event names any snapshot taken first.
func handleSiteBranchSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	site, err := config.FindSiteByDomain(q.Get("domain"))
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: "site not found"})
		return
	}
	branch := strings.TrimSpace(q.Get("branch"))
	if branch == "" {
		writeJSON(w, SiteActionResponse{Error: "branch is required"})
		return
	}
	steps := branchStepsFrom(q)
	steps.Restore = q.Get("restore")
	steps.Create = q.Get("create") == "1"
	steps.Base = strings.TrimSpace(q.Get("base"))
	streamSteps(w, func(out io.Writer) (string, error) { return cli.SwitchSiteBranch(site, branch, steps, out) })
}

// handleSitePullPlan answers GET /api/sites/pull-plan?domain=&branch= with what
// pulling the checkout (the main one, or the worktree on branch) would call for.
func handleSitePullPlan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	site, err := config.FindSiteByDomain(r.URL.Query().Get("domain"))
	if err != nil {
		http.Error(w, "site not found", http.StatusNotFound)
		return
	}
	dir := resolveSitePath(site, r.URL.Query().Get("branch"))
	if dir == "" {
		writeJSON(w, map[string]any{"error": "unknown worktree branch"})
		return
	}
	plan, err := cli.PlanSitePull(site, dir)
	if err != nil {
		writeJSON(w, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, plan)
}

// handleSitePull answers POST /api/sites/pull?domain=&branch=&from=&head=&target=
// plus the chosen steps (composer, js, migrate, snapshot, isolate), streaming
// their output like a switch. from and head are what the plan saw checked out,
// target the upstream commit it reviewed.
func handleSitePull(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	site, err := config.FindSiteByDomain(q.Get("domain"))
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: "site not found"})
		return
	}
	dir := resolveSitePath(site, q.Get("branch"))
	if dir == "" {
		writeJSON(w, SiteActionResponse{Error: "unknown worktree branch"})
		return
	}
	steps := branchStepsFrom(q)
	reviewed := cli.Reviewed{Branch: strings.TrimSpace(q.Get("from")), Head: strings.TrimSpace(q.Get("head")), Commit: strings.TrimSpace(q.Get("target"))}
	streamSteps(w, func(out io.Writer) (string, error) { return cli.PullSite(site, dir, reviewed, steps, out) }, func(payload map[string]any) {
		// Whether the code moved, so a failure before it is not offered an undo.
		head, _ := gitpkg.Output(dir, "rev-parse", "HEAD")
		payload["moved"] = reviewed.Commit != "" && strings.TrimSpace(head) == reviewed.Commit
	})
}

// handleSitePullUndo answers POST /api/sites/pull-undo?domain=&branch=&from=&head=&target=
// plus composer, js, migrate, stash and restore with its service and database: head is
// where the pull landed, target where it started, stash the entry the pull kept.
func handleSitePullUndo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	site, err := config.FindSiteByDomain(q.Get("domain"))
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: "site not found"})
		return
	}
	dir := resolveSitePath(site, q.Get("branch"))
	if dir == "" {
		writeJSON(w, SiteActionResponse{Error: "unknown worktree branch"})
		return
	}
	steps := branchStepsFrom(q)
	steps.Restore = strings.TrimSpace(q.Get("restore"))
	landed := cli.Reviewed{Branch: strings.TrimSpace(q.Get("from")), Head: strings.TrimSpace(q.Get("head")), Commit: strings.TrimSpace(q.Get("target"))}
	streamSteps(w, func(out io.Writer) (string, error) {
		snapDB := serviceops.SnapshotTarget{Service: strings.TrimSpace(q.Get("service")), Database: strings.TrimSpace(q.Get("database"))}
		return cli.UndoPullSite(site, dir, landed, steps, snapDB, strings.TrimSpace(q.Get("stash")), out)
	}, func(payload map[string]any) {
		// Whether the code went back, so a refused undo keeps offering the stash and snapshot.
		head, _ := gitpkg.Output(dir, "rev-parse", "HEAD")
		payload["moved"] = landed.Commit != "" && strings.TrimSpace(head) == landed.Commit
	})
}

func branchStepsFrom(q url.Values) cli.BranchSteps {
	return cli.BranchSteps{
		Composer: q.Get("composer") == "1",
		JS:       q.Get("js") == "1",
		Migrate:  q.Get("migrate") == "1",
		Snapshot: q.Get("snapshot") == "1",
		Isolate:  q.Get("isolate") == "1",
		Stash:    q.Get("stash") == "1",
	}
}

// streamSteps streams run's output as server-sent events; the done event
// names any snapshot taken first, so a failure can offer it back.
func streamSteps(w http.ResponseWriter, run func(io.Writer) (string, error), report ...func(payload map[string]any)) {
	flusher, ok := openEventStream(w)
	if !ok {
		return
	}

	sw := &sseLineWriter{w: w, f: flusher}
	snap, runErr := run(sw)
	sw.flushTail()
	payload := map[string]any{"snapshot": snap}
	// Work the stash kept is told apart from a failure, so the UI can explain it.
	var kept *gitpkg.StashKept
	if errors.As(runErr, &kept) {
		payload["stash"] = map[string]any{"label": kept.Label, "sha": kept.SHA, "files": kept.Files, "reason": kept.Reason}
		runErr = kept.Err
	}
	payload["ok"] = runErr == nil
	if runErr != nil {
		payload["error"] = runErr.Error()
	}
	for _, add := range report {
		add(payload)
	}
	fmt.Fprintf(w, "event: done\ndata: %s\n\n", mustJSON(payload))
	flusher.Flush()
}

// Seam for the dashboard's worker starts, which hand off to goroutines.
var startFrameworkWorkerFn = cli.StartFrameworkWorker

// Seams for the dashboard's instance actions, the same code as lerd instance
// add and remove and lerd worker start and stop with -i.
var (
	addInstanceFn              = cli.AddInstance
	removeInstanceFn           = cli.RemoveInstance
	startInstanceWorkerFn      = cli.StartInstanceWorker
	checkInstanceWorkerStartFn = cli.CheckInstanceWorkerStart
	stopInstanceWorkerFn       = cli.StopInstanceWorker
)

// handleSettingsPHPOnDemand switches every PHP-FPM container's pool between
// dynamic and ondemand, restarting them onto it.
func handleSettingsPHPOnDemand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !hasHostActionAuthority(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if err := cli.SetFPMOnDemand(body.Enabled); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleSettingsPHPRuntime switches the install between the container and
// native PHP runtimes. Install-wide rather than per site: the FPM container is
// shared by every site on a PHP version, so sites cannot be moved one at a time.
func handleSettingsPHPRuntime(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Mode string `json:"mode"`
		// Removing the FPM images is a separate decision from the switch, and
		// only offered when moving to native, where nothing serves from them.
		RemoveImages bool `json:"remove_images"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if body.Mode != config.PHPRuntimeContainer && body.Mode != config.PHPRuntimeNative {
		writeJSON(w, map[string]any{"ok": false, "error": "unknown runtime"})
		return
	}
	if body.Mode == config.PHPRuntimeNative && !platform.Current.NativePHPRuntime {
		writeJSON(w, map[string]any{"ok": false, "error": "the native runtime is macOS only"})
		return
	}
	// Streamed rather than answered once: a switch rewrites every site and can
	// spend minutes building images that were removed, and a spinner with
	// nothing behind it reads as a hang.
	sw, done, ok := startPHPBuildStream(w)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	if !feedbackStreaming.CompareAndSwap(false, true) {
		done(map[string]any{"ok": false, "error": errFeedbackBusy})
		return
	}
	defer feedbackStreaming.Store(false)

	// The switch reports through the feedback package, so that is what the
	// stream carries. Process-wide, which the guard above keeps to one at once.
	restore := feedback.Redirect(sw)
	err := applyPHPRuntimeFn(body.Mode)
	// After the switch, never instead of it: the runtime has already moved, so
	// a reclaim that cannot finish is reported without failing the switch.
	out := map[string]any{"ok": err == nil}
	if err == nil && body.RemoveImages && body.Mode == config.PHPRuntimeNative {
		versions, _ := phpPkg.ListInstalled()
		removed, rmErr := cli.RemoveFPMImages(versions)
		out["images_removed"] = removed
		if rmErr != nil {
			out["images_error"] = rmErr.Error()
		}
	}
	restore()
	sw.flushTail()
	if err != nil {
		out["error"] = err.Error()
	}
	done(out)
}

// serviceRecordPlugin is the plugin a custom service came from, "" for the rest.
func serviceRecordPlugin(svc *config.CustomService) string {
	if svc == nil {
		return ""
	}
	return svc.Plugin
}

// siteDatabase is one database a site points at, as the dashboard sends it.
type siteDatabase struct {
	Service  string `json:"service"`
	Database string `json:"database"`
}

func siteDatabases(targets []config.DBTarget) []siteDatabase {
	out := make([]siteDatabase, 0, len(targets))
	for _, t := range targets {
		out = append(out, siteDatabase{Service: t.Service, Database: t.Database})
	}
	return out
}

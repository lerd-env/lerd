package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/activityping"
	"github.com/geodro/lerd/internal/config"
	lerdNode "github.com/geodro/lerd/internal/node"
)

// recordToolActivity marks the site a tool call targets as active under
// idle-suspend. Global tool calls that name no site are a no-op.
func recordToolActivity(args map[string]any) {
	activityping.Site(siteForToolArgs(args))
}

// siteForToolArgs resolves the site a tool call targets, from the explicit
// `site` (by name) or `path` (by directory) argument, falling back to the
// injected/cwd default site so a tool call in an mcp:inject context (no explicit
// site/path) still keeps the site the agent is working on awake under
// idle-suspend. Returns "" when no site can be resolved.
func siteForToolArgs(args map[string]any) string {
	if name := strArg(args, "site"); name != "" {
		return name
	}
	if path := resolvedPath(args); path != "" {
		if s, err := config.FindSiteByPath(path); err == nil && s != nil {
			return s.Name
		}
	}
	return ""
}

// This file consolidates what used to be ~80 flat MCP tools into eleven
// resource-grouped tools (site, service, db, env, runtime, worker, exec,
// framework, diag, logs, worktree), each selecting behaviour via an `action` enum.
// The grouped manifest is a fraction of the old tools/list payload (cheaper per
// session, sharper model focus) and is now STATIC — framework-specific actions
// like queue/horizon are gated inside their handlers rather than by toggling the
// tool set, so the manifest no longer changes shape mid-session (stable prompt
// cache). Every execXxx handler is reused unchanged; only routing moved here.

// handlerFn is the uniform signature every grouped action routes to. Handlers
// that take no args or extra flags are wrapped in thin closures in dispatch.
type handlerFn func(map[string]any) (any, *rpcError)

func toolList() []mcpTool {
	return []mcpTool{
		siteTool(),
		serviceTool(),
		dbTool(),
		envTool(),
		runtimeTool(),
		workerTool(),
		execTool(),
		testTool(),
		frameworkTool(),
		diagTool(),
		logsTool(),
		requestTool(),
		worktreeTool(),
		workspaceTool(),
		pluginAuthorTool(),
	}
}

// ToolActions maps each tool name to the actions it advertises, so the docs-drift
// test can assert every action reaches the reference every client reads.
func ToolActions() map[string][]string {
	out := make(map[string][]string, len(toolList()))
	for _, t := range toolList() {
		out[t.Name] = t.InputSchema.Properties["action"].Enum
	}
	return out
}

// dispatch maps group name → action → handler. Built once at init from the
// existing execXxx functions. worktree is not here; it keeps its own internal
// action dispatcher (dispatchWorktree) and is routed directly in handleToolCall.
var groupDispatch = map[string]map[string]handlerFn{
	"site": {
		"list":            func(a map[string]any) (any, *rpcError) { return execSites() },
		"link":            execSiteLink,
		"unlink":          execSiteUnlink,
		"domain_add":      execSiteDomainAdd,
		"domain_remove":   execSiteDomainRemove,
		"instance_add":    execInstanceAdd,
		"instance_remove": execInstanceRemove,
		"project_add":     execProjectAdd,
		"project_remove":  execProjectRemove,
		"project_main":    execProjectMain,
		"project_values":  execProjectValues,
		"group_assign":    execSiteGroupAssign,
		"group_unassign":  execSiteGroupUnassign,
		"group_label":     execSiteGroupLabel,
		"group_db":        execSiteGroupDB,
		"group_list":      execSiteGroupList,
		"tls_enable":      execSecure,
		"tls_disable":     execUnsecure,
		"tls_renew":       execRenew,
		"php":             execSitePHP,
		"node":            execSiteNode,
		"pause":           execSitePause,
		"unpause":         execSiteUnpause,
		"restart":         execSiteRestart,
		"rebuild":         execSiteRebuild,
		"runtime":         execSiteRuntime,
		"nginx_read":      execSiteNginxRead,
		"nginx_write":     execSiteNginxWrite,
		"nginx_reset":     execSiteNginxReset,
		"park":            execPark,
		"unpark":          execUnpark,
	},
	"service": {
		"start":               execServiceStart,
		"stop":                execServiceStop,
		"restart":             execServiceRestart,
		"pin":                 execServicePin,
		"unpin":               execServiceUnpin,
		"update":              execServiceUpdate,
		"rollback":            execServiceRollback,
		"migrate":             execServiceMigrate,
		"remove":              execServiceRemove,
		"reinstall":           execServiceReinstall,
		"add":                 execServiceAdd,
		"expose":              execServiceExpose,
		"port":                execServicePort,
		"env":                 execServiceEnv,
		"config_read":         execServiceConfigRead,
		"config_write":        execServiceConfigWrite,
		"config_restore":      execServiceConfigRestore,
		"config_reset":        execServiceConfigReset,
		"config_list_backups": execServiceConfigListBackups,
		"preset_list":         func(a map[string]any) (any, *rpcError) { return execServicePresetList(a) },
		"preset_search":       execServicePresetSearch,
		"preset_install":      execServicePresetInstall,
		"check_updates":       execServiceCheckUpdates,
		"entities":            execServiceEntities,
		"entity_action":       execServiceEntityAction,
		"use":                 execServiceUse,
	},
	"db": {
		"list":            execDBList,
		"set":             execDbSet,
		"move":            execDbMove,
		"create":          execDBCreate,
		"export":          execDBExport,
		"import":          execDBImport,
		"snapshot":        execDBSnapshot,
		"snapshots":       execDBSnapshots,
		"restore":         execDBRestore,
		"restore_status":  execDBRestoreStatus,
		"snapshot_delete": execDBSnapshotDelete,
		"snapshot_keep":   execDBSnapshotKeep,
		"auto":            execDBAuto,
		"auto_set":        execDBAutoSet,
		"extension_list":  execDBExtensionList,
		"extension_add":   execDBExtensionAdd,
	},
	"env": {
		"setup":    execEnvSetup,
		"check":    execEnvCheck,
		"override": execEnvOverride,
	},
	"runtime": {
		"versions":       func(a map[string]any) (any, *rpcError) { return execRuntimeVersions() },
		"node_install":   execNodeInstall,
		"node_manager":   execNodeManager,
		"node_uninstall": execNodeUninstall,
		"php_list":       func(a map[string]any) (any, *rpcError) { return execPHPList() },
		"ext_list":       execPHPExtList,
		"ext_add":        execPHPExtAdd,
		"ext_remove":     execPHPExtRemove,
		"ports_list":     execPHPPortsList,
		"ports_add":      execPHPPortsAdd,
		"ports_remove":   execPHPPortsRemove,
		"ini_read":       execPHPIniRead,
		"ini_write":      execPHPIniWrite,
		"ini_reset":      execPHPIniReset,
		"lang_list":      execLangList,
		"lang_install":   execLangInstall,
		"lang_use":       execLangUse,
		"updates":        execRuntimeUpdates,
		"update":         execRuntimeUpdate,
		"trust_host_ca":  execTrustHostCA,
	},
	"worker": {
		"start":  execWorkerStart,
		"stop":   execWorkerStop,
		"add":    execWorkerAdd,
		"remove": execWorkerRemove,
		"list":   execWorkerList,
		"health": func(a map[string]any) (any, *rpcError) { return execWorkersHealth() },
		"heal":   execWorkersHeal,
		// execWorkersMode switches on args["action"] (get/set) itself, so translate
		// the group action into the selector it expects.
		"mode_get": func(a map[string]any) (any, *rpcError) { a["action"] = "get"; return execWorkersMode(a) },
		"mode_set": func(a map[string]any) (any, *rpcError) { a["action"] = "set"; return execWorkersMode(a) },
		// The framework workers' own spellings of start/stop, kept because
		// assistants reach for them by name; each is worker start or stop.
		"queue_start":    namedWorker("queue", execWorkerStart),
		"queue_stop":     namedWorker("queue", execWorkerStop),
		"horizon_start":  namedWorker("horizon", execWorkerStart),
		"horizon_stop":   namedWorker("horizon", execWorkerStop),
		"reverb_start":   namedWorker("reverb", execWorkerStart),
		"reverb_stop":    namedWorker("reverb", execWorkerStop),
		"schedule_start": namedWorker("schedule", execWorkerStart),
		"schedule_stop":  namedWorker("schedule", execWorkerStop),
		"stripe_start":   execStripeListen,
		"stripe_stop":    execStripeListenStop,
		"stripe_config":  execStripeConfig,
	},
	"exec": {
		"artisan":        execArtisan,
		"console":        execArtisan,
		"composer":       execComposer,
		"vendor_bins":    execVendorBins,
		"vendor_run":     execVendorRun,
		"commands_list":  execCommandsList,
		"commands_run":   execCommandsRun,
		"command_add":    execCommandAdd,
		"command_remove": execCommandRemove,
	},
	"framework": {
		"list":        func(a map[string]any) (any, *rpcError) { return execFrameworkList() },
		"add":         execFrameworkAdd,
		"remove":      execFrameworkRemove,
		"search":      execFrameworkSearch,
		"update":      execFrameworkUpdate,
		"prune":       func(a map[string]any) (any, *rpcError) { return execFrameworkPrune(a) },
		"project_new": execProjectNew,
		"setup":       execSetup,
	},
	"diag": {
		"status":          func(a map[string]any) (any, *rpcError) { return execStatus() },
		"doctor":          func(a map[string]any) (any, *rpcError) { return execDoctor() },
		"doctor_fix":      func(a map[string]any) (any, *rpcError) { return execDoctorFix() },
		"site_doctor":     execSiteDoctor,
		"which":           execWhich,
		"check":           execCheck,
		"dns_diagnose":    execDNSDiagnose,
		"bug_report":      execBugReport,
		"analyze_queries": execAnalyzeQueries,
		"route_timing":    execRouteTiming,
		"optimize_route":  execOptimizeRoute,
		"dumps_recent":    execDumpsRecent,
		"dumps_status":    execDumpsStatus,
		"dumps_clear":     execDumpsClear,
		"dumps_toggle":    execDumpsToggle,
		"dumps_buffer":    execDumpsBuffer,
		"browser_events":  execBrowserEvents,
		"browser_toggle":  execBrowserLogsToggle,
		"browser_presets": execBrowserPresets,
		"profiler_toggle": execProfilerToggle,
		"profiler_status": execProfilerStatus,
		"profiler_clear":  execProfilerClear,
		"profiler_report": execProfilerReport,
		"xdebug_on":       func(a map[string]any) (any, *rpcError) { return execXdebugToggle(a, true) },
		"xdebug_off":      func(a map[string]any) (any, *rpcError) { return execXdebugToggle(a, false) },
		"xdebug_status":   func(a map[string]any) (any, *rpcError) { return execXdebugStatus() },
	},
	"request": {
		"list":   execRequestTool,
		"lenses": execRequestTool,
		"lens":   execRequestTool,
	},
	"logs": {
		"sources": execLogsSources,
		"fetch":   execLogsFetch,
	},
	"workspace": {
		"list":   func(a map[string]any) (any, *rpcError) { return execWorkspaceList(a) },
		"create": execWorkspaceCreate,
		"rename": execWorkspaceRename,
		"delete": execWorkspaceDelete,
		"assign": execWorkspaceAssign,
		"move":   execWorkspaceMove,
	},
	"plugin": {
		"guide":    execPluginGuide,
		"new":      execPluginNew,
		"list":     execPluginList,
		"install":  execPluginInstall,
		"failures": execPluginFailures,
	},
}

func handleToolCall(params json.RawMessage) (any, *rpcError) {
	var p callParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{Code: -32602, Message: "invalid params"}
	}

	var args map[string]any
	if len(p.Arguments) > 0 {
		_ = json.Unmarshal(p.Arguments, &args)
	}
	if args == nil {
		args = map[string]any{}
	}

	// A `site` argument may be given as a site name or any of the site's domains;
	// canonicalize it to the site name once here so every action keys on the same
	// value, including those that build systemd unit names or read paths straight
	// from it and would otherwise silently miss when handed a domain.
	if raw := strArg(args, "site"); raw != "" {
		args["site"] = config.ResolveSiteRef(raw)
	}

	// Working on a site through MCP counts as activity, so idle-suspend keeps it
	// awake (and wakes it) the same as an HTTP request or a CLI command would.
	recordToolActivity(args)

	// worktree keeps its own internal action dispatcher.
	if p.Name == "worktree" {
		return dispatchWorktree(args)
	}

	// test does one thing, so it takes no action.
	if p.Name == "test" {
		return execTest(args)
	}

	actions, ok := groupDispatch[p.Name]
	if !ok {
		if plugin, tool := findPluginTool(p.Name); tool != nil {
			return callPluginTool(plugin, tool, args)
		}
		return toolErr("unknown tool: " + p.Name), nil
	}
	action := strArg(args, "action")
	h, ok := actions[action]
	if !ok {
		return toolErr(fmt.Sprintf("unknown action %q for tool %q; valid actions: %s",
			action, p.Name, strings.Join(sortedActions(actions), ", "))), nil
	}
	return h(args)
}

// sortedActions returns the action keys of a group, sorted, for error messages.
func sortedActions(m map[string]handlerFn) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- Grouped tool schemas ----

func siteTool() mcpTool {
	return mcpTool{
		Name:        "site",
		Description: "Manage sites. action: list (discover sites — CALL FIRST), link, unlink, domain_add, domain_remove, instance_add (the checkout served again with its own domain, .env values and db), instance_remove (keeps dbs), project_add (site is main), project_remove, group_assign, group_unassign, group_label, group_db, group_list, tls_enable, tls_disable, tls_renew, php, node, pause, unpause, restart, rebuild, runtime, nginx_read, nginx_write, nginx_reset, park, unpark. group_assign/unassign/label refuse a site with project set.",
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action":      {Type: "string", Enum: []string{"list", "link", "unlink", "domain_add", "domain_remove", "instance_add", "instance_remove", "project_add", "project_remove", "project_main", "project_values", "group_assign", "group_unassign", "group_label", "group_db", "group_list", "tls_enable", "tls_disable", "tls_renew", "php", "node", "pause", "unpause", "restart", "rebuild", "runtime", "nginx_read", "nginx_write", "nginx_reset", "park", "unpark"}},
				"path":        {Type: "string", Description: "Targets the site by directory (link, unlink, domain_*, group_* [the secondary], park, unpark). Defaults to cwd."},
				"site":        {Type: "string", Description: "Targets the site by name from action=list (php, node, tls_*, pause, unpause, restart, rebuild, runtime, nginx_*). group_* use path, not site."},
				"name":        {Type: "string", Description: "link: site name sans TLD. instance_*, project_*: its name."},
				"app_path":    {Type: "string", Description: "project_add: dir from root."},
				"domain":      {Type: "string", Description: "domain_add/remove: domain without .test TLD. instance_add: default <name>.<site domain>. project_add: project name."},
				"instance_db": {Type: "string", Enum: []string{"empty", "clone-main"}, Description: "instance_add: empty (default, migrated) or a copy of the main's."},
				"env":         {Type: "array", Items: stringItems, Description: `["KEY=VALUE", ...]; KEY= drops`},
				"main":        {Type: "string", Description: "group_assign: main site name/domain."},
				"label":       {Type: "string", Description: "group_assign/group_label: subdomain label."},
				"share_db":    {Type: "boolean", Description: "group_assign: share the main's DB."},
				"db":          {Type: "string", Enum: []string{"share", "separate"}, Description: "group_db."},
				"version":     {Type: "string", Description: "php/node: target version."},
				"branch":      {Type: "string", Description: "Optional worktree branch (php/node/nginx_*)."},
				"content":     {Type: "string", Description: "nginx_write: full nginx config."},
				"scope":       {Type: "string", Enum: []string{"server", "location"}, Description: "nginx_*: server (default) or location. Only a location override can change fastcgi_param or proxy_set_header."},
				"runtime":     {Type: "string", Enum: []string{"fpm", "frankenphp"}, Description: "runtime: target runtime."},
				"worker":      {Type: "boolean", Description: "runtime: frankenphp worker mode."},
			},
			Required: []string{"action"},
		},
	}
}

func serviceTool() mcpTool {
	return mcpTool{
		Name:        "service",
		Description: "Manage services (built-in + custom). action: start, stop, restart, pin, unpin, update, rollback, migrate, remove, reinstall, add, expose, port, env, config_read, config_write, config_restore, config_reset, config_list_backups, preset_list, preset_search, preset_install, check_updates, entities, entity_action, use. use points the project at a server the user added with lerd service external. entities lists what a service holds beyond databases (buckets, etc.) with the actions each kind supports; databases have their own tool. preset_search browses the store (name=filter). update=pull; migrate=dump+restore; reinstall reset_data wipes data; remove remove_data renames data aside. An action that would pull discloses the image size and fetches nothing until confirm: true. Both snapshot the DBs first, restorable with db restore all_databases.",
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action":         {Type: "string", Enum: []string{"start", "stop", "restart", "pin", "unpin", "update", "rollback", "migrate", "remove", "reinstall", "add", "expose", "port", "env", "config_read", "config_write", "config_restore", "config_reset", "config_list_backups", "preset_list", "preset_search", "preset_install", "check_updates", "entities", "entity_action", "use"}},
				"name":           {Type: "string", Description: "Service name/slug."},
				"tag":            {Type: "string", Description: "update/migrate: image tag."},
				"remove_data":    {Type: "boolean", Description: "remove: rename data dir aside."},
				"reset_data":     {Type: "boolean", Description: "reinstall: wipe data, reprovision."},
				"no_snapshot":    {Type: "boolean", Description: "remove/reinstall: skip that snapshot."},
				"image":          {Type: "string", Description: "add: OCI image reference."},
				"ports":          {Type: "array", Items: stringItems, Description: `add: host:container mappings, e.g. ["27017:27017"].`},
				"environment":    {Type: "array", Items: stringItems, Description: `add: container env ["KEY=VALUE", ...].`},
				"env_vars":       {Type: "array", Items: stringItems, Description: `add: project .env keys ["KEY=VALUE", ...].`},
				"data_dir":       {Type: "string", Description: "add: container data path."},
				"description":    {Type: "string", Description: "add: human-readable description."},
				"dashboard":      {Type: "string", Description: "add: web dashboard URL."},
				"depends_on":     {Type: "array", Items: stringItems, Description: `add: services to start first, e.g. ["mysql"].`},
				"init":           {Type: "boolean", Description: "add: pass --init (mysql, mariadb)."},
				"port":           {Type: "string", Description: `expose: "host:container".`},
				"path":           {Type: "string", Description: "use: project root. Defaults to cwd."},
				"remove":         {Type: "boolean", Description: "expose: remove the mapping."},
				"published_port": {Type: "integer", Description: "port: new host port (0=default)."},
				"container_port": {Type: "integer", Description: "port: a mapping's container port."},
				"reset":          {Type: "boolean", Description: "port: reset to default."},
				"version":        {Type: "string", Description: "preset_install: required for multi-version presets."},
				"content":        {Type: "string", Description: "config_write: new file contents."},
				"backup":         {Type: "boolean", Description: "config_write: stage a backup first."},
				"backup_name":    {Type: "string", Description: "config_restore: backup to restore (newest if omitted)."},
				"kind":           {Type: "string", Description: "entity_action: entity kind, as `entities` reported it (e.g. buckets)."},
				"entity":         {Type: "string", Description: "entity_action: the entity to act on."},
				"entity_action":  {Type: "string", Description: "entity_action: which declared action to run; export/import stream a file and stay on the CLI."},
				"confirm":        {Type: "boolean", Description: "Proceed with a download an action disclosed."},
			},
			Required: []string{"action"},
		},
	}
}

func dbTool() mcpTool {
	return mcpTool{
		Name:        "db",
		Description: "Database operations. action: list (an engine's databases), set (pick sqlite/mysql/postgres/alternate), move (same-family services), create, export, import, snapshot, snapshots, restore (destructive; repeat to rejoin one), restore_status, snapshot_delete, snapshot_keep, auto, auto_set, extension_list, extension_add. auto reads the snapshot schedule and what it covers; auto_set writes it (selection opt-out covers every site, opt-in none), or opts in a site (site+mode), siteless db (+service+database). snapshot_keep exempts a snapshot from retention, which only drops automatic ones. extension_* are postgres-only; an import already creates what a dump reaches for, so use these to inspect or to add one up front.",
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action":        {Type: "string", Enum: []string{"list", "set", "move", "create", "export", "import", "snapshot", "snapshots", "restore", "restore_status", "snapshot_delete", "snapshot_keep", "auto", "auto_set", "extension_list", "extension_add"}},
				"path":          {Type: "string", Description: "Project root. Defaults to cwd."},
				"database":      {Type: "string", Description: "set: db engine. Others: db name (default DB_DATABASE)."},
				"from":          {Type: "string", Description: "move: source service."},
				"to":            {Type: "string", Description: "move: target service (same family)."},
				"sites":         {Type: "array", Items: stringItems, Description: `move: site names, e.g. ["shop"]. Omit with all=true.`},
				"all":           {Type: "boolean", Description: "move/snapshots: cover every site/db."},
				"file":          {Type: "string", Description: "import: SQL dump path."},
				"fresh":         {Type: "boolean", Description: "import: empty the db first."},
				"extension":     {Type: "string", Description: "extension_add: extension name (e.g. postgis, vector)."},
				"output":        {Type: "string", Description: "export: output file (default <database>.sql)."},
				"name":          {Type: "string", Description: "snapshot ops: snapshot name. create: db name."},
				"service":       {Type: "string", Description: "list/snapshot: service override."},
				"instance":      {Type: "string", Description: "Instance whose db to use."},
				"all_databases": {Type: "boolean", Description: "snapshot ops: whole service."},
				"kept":          {Type: "boolean", Description: "snapshot_keep: false returns it to retention."},
				"enabled":       {Type: "boolean", Description: "auto_set: schedule on/off."},
				"every":         {Type: "string", Description: "auto_set: interval (6h, 24h)."},
				"keep":          {Type: "number", Description: "auto_set: kept per db (-1 = no limit)."},
				"keep_for":      {Type: "string", Description: "auto_set: max age (168h)."},
				"selection":     {Type: "string", Description: "auto_set: opt-out or opt-in."},
				"site":          {Type: "string", Description: "auto_set: set this site's override, not the policy."},
				"mode":          {Type: "string", Description: "auto_set: on, off, default."},
			},
			Required: []string{"action"},
		},
	}
}

func envTool() mcpTool {
	return mcpTool{
		Name:        "env",
		Description: "Manage .env. action: setup (configure services/DBs/APP_KEY/APP_URL — follow with framework setup), check (vs .env.example), override (personal .env.lerd_override).",
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action": {Type: "string", Enum: []string{"setup", "check", "override"}},
				"path":   {Type: "string", Description: "Project root. Defaults to cwd."},
				"set":    {Type: "array", Items: stringItems, Description: "override: KEY=VALUE entries (e.g. LERD_EXTERNAL_SERVICES=postgres). Omit to show."},
			},
			Required: []string{"action"},
		},
	}
}

func runtimeTool() mcpTool {
	return mcpTool{
		Name:        "runtime",
		Description: "PHP/Node runtimes. action: versions, node_install, node_uninstall, node_manager, php_list, ext_list, ext_add, ext_remove, ports_list, ports_add, ports_remove, ini_read, ini_write, ini_reset, lang_list, lang_install, lang_use, updates, update, trust_host_ca. lang_*: other runtimes frameworks need (go, rust), via mise. php_list flags base_update when a newer base image is published. trust_host_ca mode on fixes curl error 60 to hosts signed by a company CA; rebuilds every PHP image (slow). ext_add/remove apply to EVERY PHP version and rebuild one version's image now (slow; a missing base image is disclosed for confirm: true); others rebuild on next use. updates reports PHP, Node, host tool and nginx updates; update applies one (target), slow for php. ext_add/remove apply to EVERY PHP version and rebuild one version's image now (slow; a missing base image is disclosed for confirm: true); others rebuild on next use. ports_* publish host ports on a version's shell container; a busy port shifts to the next free one. ini_* edit php.ini: per-version (version=8.4) or shared (shared=true), where a per-version key wins; prefer shared.",
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action":    {Type: "string", Enum: []string{"versions", "node_install", "node_uninstall", "node_manager", "php_list", "ext_list", "ext_add", "ext_remove", "ports_list", "ports_add", "ports_remove", "ini_read", "ini_write", "ini_reset", "lang_list", "lang_install", "lang_use", "updates", "update", "trust_host_ca"}},
				"version":   {Type: "string", Description: "node_*: version/alias (20, lts). lang_*: version, or default. ports_*: PHP version. ext_*: which version to rebuild/report on now (the set applies to all). ini_*: PHP version (or shared=true)."},
				"extension": {Type: "string", Description: "ext_add/ext_remove: extension name (imagick, redis, swoole)."},
				"apk_deps":  {Type: "string", Description: "ext_add: extra Alpine build packages, space-separated."},
				"host":      {Type: "integer", Description: "ports_add/remove: host port."},
				"container": {Type: "integer", Description: "ports_add: container port."},
				"shared":    {Type: "boolean", Description: "ini_*: target the shared file (all versions)."},
				"manager":   {Type: "string", Enum: lerdNode.Selectable(), Description: "node_manager: target; omit to report the current one."},
				"content":   {Type: "string", Description: "ini_write: full php.ini contents."},
				"confirm":   {Type: "boolean", Description: "ext_add/lang_install/lang_use/update/trust_host_ca: proceed with what the reply disclosed."},
				"name":      {Type: "string", Description: "lang_*: runtime, e.g. go."},
				"site":      {Type: "string", Description: "lang_use: pin for this site."},
				"target":    {Type: "string", Enum: []string{"php", "node", "nginx", "tools"}, Description: "update: what to update; php/node take version (omit for all)."},
				"mode":      {Type: "string", Enum: []string{"on", "off"}, Description: "trust_host_ca: omit to report."},
			},
			Required: []string{"action"},
		},
	}
}

func workerTool() mcpTool {
	return mcpTool{
		Name:        "worker",
		Description: "Manage workers. action: list (CALL FIRST), start, stop, add, remove, health, heal, mode_get, mode_set. Framework workers: queue_*, horizon_*, reverb_*, schedule_*, stripe_* (start/stop/config). Each is start/stop of that worker, as its framework definition allows. list reports each worker's tunable options; start takes them back.",
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action":             {Type: "string", Enum: []string{"list", "start", "stop", "add", "remove", "health", "heal", "mode_get", "mode_set", "queue_start", "queue_stop", "horizon_start", "horizon_stop", "reverb_start", "reverb_stop", "schedule_start", "schedule_stop", "stripe_start", "stripe_stop", "stripe_config"}},
				"site":               {Type: "string", Description: "Site name (from site list)."},
				"worker":             {Type: "string", Description: "start/stop: worker name (e.g. messenger, vite)."},
				"branch":             {Type: "string", Description: "Optional worktree branch (its own unit)."},
				"instance":           {Type: "string", Description: "start/stop: one instance's copy."},
				"main":               {Type: "boolean", Description: "start/stop: the app's own copy only, not its instances'."},
				"name":               {Type: "string", Description: "add/remove: worker slug."},
				"command":            {Type: "string", Description: "add: command run in the FPM container."},
				"label":              {Type: "string", Description: "add: human-readable label."},
				"restart":            {Type: "string", Description: "add: always (default) | on-failure."},
				"check_file":         {Type: "string", Description: "add: show only if this file exists."},
				"check_composer":     {Type: "string", Description: "add: show only if this package is installed."},
				"conflicts_with":     {Type: "array", Items: stringItems, Description: "add: workers to stop before starting this one."},
				"proxy_path":         {Type: "string", Description: "add: URL path to proxy."},
				"proxy_port_env_key": {Type: "string", Description: "add: env key holding the worker port."},
				"proxy_default_port": {Type: "number", Description: "add: fallback port."},
				"global":             {Type: "boolean", Description: "add/remove: target the user overlay."},
				"unit":               {Type: "string", Description: "heal: full unit name. Omit to heal all."},
				"mode":               {Type: "string", Enum: []string{"exec", "container"}, Description: "mode_set: macOS worker runtime."},
				"options":            {Type: "array", Items: stringItems, Description: `start/queue_start: tuning as ["name=value", ...], names from list (e.g. ["queue=emails"]). Saved to .lerd.yaml; omit to keep.`},
				"api_key":            {Type: "string", Description: "stripe_start: default .env secret."},
				"webhook_path":       {Type: "string", Description: "stripe_*: forward path, default /stripe/webhook."},
				"secret_env_key":     {Type: "string", Description: "stripe_config: .env key of the secret."},
				"project_name":       {Type: "string", Description: "stripe_config: CLI login."},
				"thin_events":        {Type: "array", Items: stringItems, Description: "stripe_config: sent instead of snapshot events; [] clears."},
				"thin_path":          {Type: "string", Description: "stripe_config: own route, keeps snapshot events."},
			},
			Required: []string{"action"},
		},
	}
}

func execTool() mcpTool {
	return mcpTool{
		Name:        "exec",
		Description: "Run tooling in the PHP container (tests: use test). artisan is Laravel's console, console any other framework's; vendor_bins lists vendor/bin for vendor_run (pint, phpstan…).",
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action":         {Type: "string", Enum: []string{"artisan", "console", "composer", "vendor_bins", "vendor_run", "commands_list", "commands_run", "command_add", "command_remove"}},
				"path":           {Type: "string", Description: "Project root. Defaults to cwd."},
				"args":           {Type: "array", Items: stringItems, Description: `artisan/console/composer: argv, e.g. ["migrate"].`},
				"instance":       {Type: "string", Description: "artisan/console/commands_run: instance to run as."},
				"bin":            {Type: "string", Description: "vendor_run: binary name."},
				"site":           {Type: "string", Description: "commands_*/command_*: site name."},
				"name":           {Type: "string", Description: "commands_run/command_*: command name."},
				"command":        {Type: "string", Description: "command_add: shell command (sh -c)."},
				"force":          {Type: "boolean", Description: "commands_run: for confirm-gated or project-supplied (.lerd.yaml) host commands; remembered per site."},
				"label":          {Type: "string", Description: "command_add: dashboard label."},
				"description":    {Type: "string", Description: "command_add: tooltip."},
				"output":         {Type: "string", Enum: []string{"silent", "text", "url", "terminal"}, Description: "command_add: output mode."},
				"confirm":        {Type: "boolean", Description: "command_add: gate behind a confirm modal."},
				"icon":           {Type: "string", Description: "command_add: icon name."},
				"cwd":            {Type: "string", Description: "command_add: working dir relative to root."},
				"check_file":     {Type: "string", Description: "command_add: hide unless file exists."},
				"check_composer": {Type: "string", Description: "command_add: hide unless package installed."},
				"disabled":       {Type: "boolean", Description: "command_add: suppress a framework default."},
			},
			Required: []string{"action"},
		},
	}
}

func frameworkTool() mcpTool {
	return mcpTool{
		Name:        "framework",
		Description: "Framework definitions and scaffolding. action: list, add (bare name installs from store, else authors custom; laravel merges built-in), remove (force=true skips in-use guard), prune (unused), search (store), update (refetch), project_new (scaffold), setup (post-install steps, MANDATORY after env setup).",
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action":              {Type: "string", Enum: []string{"list", "add", "remove", "prune", "search", "update", "project_new", "setup"}},
				"name":                {Type: "string", Description: "add/remove/update: framework slug."},
				"force":               {Type: "boolean", Description: "remove: delete even if in use."},
				"label":               {Type: "string", Description: "add: display name."},
				"public_dir":          {Type: "string", Description: "add: document root."},
				"detect_files":        {Type: "array", Items: stringItems, Description: "add: filenames that signal it."},
				"detect_packages":     {Type: "array", Items: stringItems, Description: "add: composer packages that signal it."},
				"env_file":            {Type: "string", Description: `add: primary env file (default ".env").`},
				"env_format":          {Type: "string", Description: "add: dotenv (default) or php-const."},
				"env_fallback_file":   {Type: "string", Description: "add: secondary env file."},
				"env_fallback_format": {Type: "string", Description: "add: fallback file format."},
				"workers":             {Type: "object", Description: "add: map name → {label, command, restart, check?}."},
				"setup":               {Type: "array", Items: objectItems, Description: "add: {label, command, default?, check?}."},
				"logs":                {Type: "array", Items: objectItems, Description: `add: {path, format?}.`},
				"version":             {Type: "string", Description: "remove/project_new: major (omit for auto)."},
				"query":               {Type: "string", Description: "search: name/label query."},
				"path":                {Type: "string", Description: "project_new: new project dir. setup: project root."},
				"framework":           {Type: "string", Description: `project_new: framework (default "laravel").`},
				"starter":             {Type: "string", Description: "project_new: starter, e.g. filament."},
				"args":                {Type: "array", Items: stringItems, Description: "project_new: extra scaffold args."},
			},
			Required: []string{"action"},
		},
	}
}

func diagTool() mcpTool {
	return mcpTool{
		Name:        "diag",
		Description: "Diagnostics & observability. action: status, doctor (lerd environment, ending with a sweep of every linked site), doctor_fix, site_doctor (app-level checks for a site: env, dependencies, audits, framework specifics), which, check, dns_diagnose, bug_report, analyze_queries (N+1/slow queries), route_timing (response-time table + slow routes), optimize_route (slow routes joined with their N+1/slow queries, plus CPU hotspots when profiling was on), dumps_recent, dumps_status, dumps_clear, dumps_toggle, dumps_buffer, browser_events (page views and what broke), browser_toggle, browser_presets, profiler_toggle, profiler_status, profiler_clear, profiler_report (flat CPU profile of a command), xdebug_on, xdebug_off, xdebug_status. (Reading logs moved to the `logs` tool.)",
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action":          {Type: "string", Enum: []string{"status", "doctor", "doctor_fix", "site_doctor", "which", "check", "dns_diagnose", "bug_report", "analyze_queries", "route_timing", "optimize_route", "dumps_recent", "dumps_status", "dumps_clear", "dumps_toggle", "dumps_buffer", "browser_events", "browser_toggle", "browser_presets", "profiler_toggle", "profiler_status", "profiler_clear", "profiler_report", "xdebug_on", "xdebug_off", "xdebug_status"}},
				"path":            {Type: "string", Description: "Project root (which/check/site_doctor/profiler_report). Defaults to cwd."},
				"site":            {Type: "string", Description: "dumps/analyze_queries/route_timing/optimize_route/site_doctor/profiler_report/browser_*: site (name or domain)."},
				"args":            {Type: "array", Items: stringItems, Description: `profiler_report: argv to run under php and profile, e.g. ["artisan","app:import"].`},
				"branch":          {Type: "string", Description: "dumps_recent/route_timing/optimize_route: worktree branch filter."},
				"instance":        {Type: "string", Description: "site_doctor/route_timing/optimize_route: default main."},
				"ctx":             {Type: "string", Enum: []string{"fpm", "cli"}, Description: "dumps_recent: context filter."},
				"kind":            {Type: "string", Enum: []string{"dump", "query", "job", "view", "mail", "cache", "event", "http", "log", "exception", "message"}, Description: "dumps_recent: event kind."},
				"since":           {Type: "string", Description: "dumps_recent: time filter."},
				"limit":           {Type: "integer", Description: "dumps_recent: max events."},
				"preset":          {Type: "string", Description: "browser_presets: switch on/off (with enable)."},
				"types":           {Type: "array", Items: stringItems, Description: "browser_events: error, rejection, console.error, console.warn, network, resource, event, navigation."},
				"min_repeat":      {Type: "integer", Description: "analyze_queries/optimize_route: N+1 repeat threshold."},
				"slow_ms":         {Type: "number", Description: "analyze_queries/optimize_route: slow-query threshold."},
				"enable":          {Type: "boolean", Description: "*_toggle: on/off."},
				"size":            {Type: "integer", Description: "dumps_buffer: events kept (3000-20000)."},
				"output":          {Type: "string", Description: "bug_report: output file path."},
				"log_lines":       {Type: "integer", Description: "bug_report: lines per log (default 200)."},
				"show_real_names": {Type: "boolean", Description: "bug_report: skip anonymisation."},
				"version":         {Type: "string", Description: "xdebug_on/off: PHP version."},
				"mode":            {Type: "string", Description: "xdebug_on: debug (default) | coverage | develop | profile | trace | gcstats."},
				"tld":             {Type: "string", Description: "dns_diagnose: TLD override (defaults to configured)."},
			},
			Required: []string{"action"},
		},
	}
}

// namedWorker runs a worker start or stop for the worker the action names, so
// it takes worker start's path: the store's rules, unit, checks and instance.
func namedWorker(worker string, exec func(map[string]any) (any, *rpcError)) func(map[string]any) (any, *rpcError) {
	return func(a map[string]any) (any, *rpcError) {
		a["worker"] = worker
		return exec(a)
	}
}

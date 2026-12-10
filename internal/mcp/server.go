package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/agentenv"
	"github.com/geodro/lerd/internal/composer"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/envfile"
	"github.com/geodro/lerd/internal/envpass"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/grouping"
	"github.com/geodro/lerd/internal/logsource"
	lerdNode "github.com/geodro/lerd/internal/node"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/siteinfo"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/sitetpl"
	"github.com/geodro/lerd/internal/store"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
	"github.com/geodro/lerd/internal/tools"
	"github.com/geodro/lerd/internal/version"
	"github.com/geodro/lerd/internal/webserver"
	"github.com/geodro/lerd/internal/workerheal"
	"github.com/geodro/lerd/internal/xdebugops"
)

const protocolVersion = "2024-11-05"

// serverInstructions is sent on initialize because clients load tool schemas
// lazily; without it an assistant sees bare tool names and falls back to raw git.
const serverInstructions = "This project runs on lerd. Prefer lerd's tools over the raw commands they wrap: create and remove git worktrees with the `worktree` tool, never `git worktree add` or `git worktree remove`, because add also installs dependencies, builds assets, issues the branch domain and cert and sets up the database. For a new branch off another ref pass branch plus base, never both in git_args. Leave db unset unless the user chose one: add compares the new branch's migrations with the parent checkout's (the branch the site's own folder has checked out) and picks the database itself, with a `Database:` line in setup_output saying why. If that line is missing, the framework declares no migrations folder, so compare them yourself and never assume: extra migrations on the new branch mean `clone-main` and then run them; migrations only the parent has mean the branch is behind, so suggest merging or use `empty`, which add migrates; the same set means `share`. Around a git switch or pull in a site's folder, keep the database in step with the code. Before it, take a `db` `snapshot`, and when worktrees share this database and it is about to change (new migrations or a restore), give them their own copy with `worktree` `db_isolate` with `source` main (its default is an empty database). After it, compare the two branches' migrations. If `db` `snapshots` lists one whose git_branch is the new branch, offer to `restore` it. Either way run composer when composer.lock changed through `exec`, then its new migrations. Migrations only the old branch had mean the database is ahead of the code: say so and offer the snapshot, never fix it silently. After loading a site's pages in a browser (Playwright, Pest browser, a browser MCP), a clean page is not proof: turn on `diag` `browser_toggle` for the site before the run so its JavaScript errors are recorded too, then read each response's X-Lerd-Rid header (sent while `diag` `dumps_toggle` is on) and check it with `request` `lenses`, treating any issues it lists, N+1 and slow queries, exceptions, error logs, as unfinished work. Then read `diag` `browser_events` for the site, which also holds errors from single-page navigations that carry no request id. Run tests with the `test` tool and console commands and composer through `exec`, and manage services and workers through `service` and `worker`. Call `site` with action list first to find the site. For PHP code questions (where a class, method or function is defined, who calls it, what implements an interface, what type a value has) use an LSP tool before grep: `lerd lsp` is lerd's PHP language server: it follows Eloquent statics, scopes, relations and inheritance, and lists only real calls where grep lists every method of the same name. Calls through a facade come from references on the facade's `@method` docblock line, not on the method behind it, and calls on untyped properties such as Pest's `$this->x` are missed, so finish a callers question with a grep. In Claude Code it comes from the `lerd-php` plugin as the `LSP` tool, which is often deferred, so load it first. Grep stays right for macros, strings, config and non-PHP files, or when no LSP tool exists. When the user wants lerd to do something it does not, build them a plugin: read `plugin` `guide` first and follow it."

// knownServices returns the default-preset names. Wrapper so the existing
// MCP call sites (`for _, s := range knownServices`) keep compiling.
func knownServices() []string { return config.DefaultPresetNames() }

// builtinServiceEnv returns the recommended Laravel .env KEY=VALUE pairs for
// a default-preset service, or nil for non-defaults. Reads from the preset
// YAML so it stays in sync with the env writer (lerd env).
func builtinServiceEnv(name string) []string { return config.DefaultPresetEnvVars(name) }

// phpVersionRe matches PHP version strings like "8.4" or "8.3" — digits only, no domain names.
var phpVersionRe = regexp.MustCompile(`^\d+\.\d+$`)

// defaultSitePath is resolved at startup: LERD_SITE_PATH takes precedence when set
// (honoured for hand-written configs and older injected files), otherwise the working
// directory is used. lerd no longer writes LERD_SITE_PATH into project configs — both
// global and project scopes resolve from the directory the assistant is opened in, so a
// committed config stays portable across machines.
var defaultSitePath = func() string {
	if p := os.Getenv("LERD_SITE_PATH"); p != "" {
		return p
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return ""
}()

// resolvedPath returns the "path" argument from args, falling back to defaultSitePath.
func resolvedPath(args map[string]any) string {
	if p := strArg(args, "path"); p != "" {
		return p
	}
	return defaultSitePath
}

// ---- JSON-RPC wire types ----

type rpcRequest struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method"`
	Params  json.RawMessage  `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id"`
	Result  any              `json:"result,omitempty"`
	Error   *rpcError        `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ---- MCP schema types ----

type mcpTool struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	InputSchema mcpSchema `json:"inputSchema"`
}

type mcpSchema struct {
	Type       string             `json:"type"`
	Properties map[string]mcpProp `json:"properties"`
	Required   []string           `json:"required,omitempty"`
}

type mcpProp struct {
	Type        string    `json:"type"`
	Description string    `json:"description,omitempty"`
	Enum        []string  `json:"enum,omitempty"`
	Items       *mcpItems `json:"items,omitempty"`
}

// mcpItems is the element schema for an array-typed property. Pick the one
// matching what the handler actually parses: a strict client validates against
// this, and an element the handler cannot assert is dropped without an error.
type mcpItems struct {
	Type string `json:"type"`
}

var (
	stringItems = &mcpItems{Type: "string"}
	objectItems = &mcpItems{Type: "object"}
)

// Serve runs the MCP server, reading JSON-RPC messages from stdin and writing responses to stdout.
// All diagnostic output goes to stderr so it never corrupts the JSON-RPC stream on stdout.
func Serve() error {
	// The JSON-RPC encoder owns the real stdout. Repoint os.Stdout at stderr for
	// the session so any in-process handler that still prints to stdout — a service
	// port-shift notice, the host-proxy .env refresh, a shelled-out `lerd env` that
	// inherits os.Stdout — lands on stderr instead of corrupting a protocol frame.
	stdout, restore := guardStdout()
	defer restore()

	enc := json.NewEncoder(stdout)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sessionCtx = ctx
	lines, scanErr := readRequests(os.Stdin, cancel)

	for raw := range lines {
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}

		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}

		// Notifications have no id field — do not respond.
		if req.ID == nil {
			continue
		}

		// A client that cancelled is no longer waiting for an answer.
		id := string(*req.ID)
		if !calls.begin(id) {
			continue
		}
		result, rpcErr := dispatch(&req)
		if calls.end(id) {
			continue
		}
		resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
		if rpcErr != nil {
			resp.Error = rpcErr
		} else {
			resp.Result = result
		}
		_ = enc.Encode(resp)
	}
	return *scanErr
}

// sessionCtx ends when the client closes stdin, so a call still running then,
// an artisan command that never returns, is stopped rather than keeping the
// server and what it started in the container alive.
var sessionCtx = context.Background()

// maxQueued caps what a client may send while a call runs; past it the session
// is cancelled, the call with it, and nothing more is served.
const maxQueued = 256

// readRequests reads stdin on its own and queues what it reads, so requests sent
// while a call runs never hold it back from seeing a closed session; cancel runs
// at EOF or on overflow. The error is set once lines closes.
func readRequests(r io.Reader, cancel func()) (<-chan []byte, *error) {
	in := make(chan []byte)
	lines := make(chan []byte)
	var scanErr error
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024) // 1 MB — handle large artisan output
	go func() {
		defer close(in)
		defer cancel()
		for scanner.Scan() {
			noteCancelled(scanner.Bytes())
			in <- append([]byte(nil), scanner.Bytes()...)
		}
		scanErr = scanner.Err()
	}()
	go func() {
		defer close(lines)
		src := in
		var queue [][]byte
		// Past the cap the rest is read and dropped, so EOF still closes lines
		// after the scan error is set.
		overflowed := false
		for src != nil || len(queue) > 0 {
			var out chan []byte
			var head []byte
			if len(queue) > 0 {
				out, head = lines, queue[0]
			}
			select {
			case l, ok := <-src:
				if !ok {
					src = nil
					continue
				}
				if overflowed {
					continue
				}
				queue = append(queue, l)
				if len(queue) > maxQueued {
					fmt.Fprintf(os.Stderr, "lerd mcp: over %d requests queued behind a running call, ending the session\n", maxQueued)
					cancel()
					overflowed, queue = true, nil
				}
			case out <- head:
				queue = queue[1:]
			}
		}
	}()
	return lines, &scanErr
}

// guardStdout repoints os.Stdout at os.Stderr and returns the prior stdout (for
// the JSON-RPC encoder) plus a restore func. Any in-process diagnostic that still
// prints to stdout — or a child process that inherits it — then writes to stderr
// instead of corrupting the protocol stream the server keeps on the real stdout.
func guardStdout() (real *os.File, restore func()) {
	real = os.Stdout
	os.Stdout = os.Stderr
	return real, func() { os.Stdout = real }
}

func dispatch(req *rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "lerd", "version": version.Version},
			"instructions":    serverInstructions,
		}, nil
	case "tools/list":
		return map[string]any{"tools": allTools()}, nil
	case "tools/call":
		return handleToolCall(req.Params)
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found: " + req.Method}
	}
}

// ToolNames returns the names of every registered MCP tool. Exported so
// documentation drift tests in other packages can assert each tool is covered
// by the injected skill and guidelines files.
func ToolNames() []string {
	tools := toolList()
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	return names
}

// ---- Tool dispatch ----

type callParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ---- Helpers ----

func toolOK(text string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
	}
}

func toolErr(text string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": true,
	}
}

// toolJSON renders a structured value as indented JSON inside a text content
// block. Tool results must carry a "content" array for the host to display
// anything; returning a bare map produces a silent "no output" response.
func toolJSON(v any) map[string]any {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolErr("marshal result: " + err.Error())
	}
	return toolOK(string(data))
}

func stripANSI(s string) string {
	return logsource.StripANSI(s)
}

// requireSite reads the required "site" argument and finds that site, or
// returns the tool error to answer with instead.
func requireSite(args map[string]any) (string, *config.Site, any) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return "", nil, toolErr("site is required")
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return "", nil, toolErr("site not found: " + siteName)
	}
	return siteName, site, nil
}

func strArg(args map[string]any, key string) string {
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func intArg(args map[string]any, key string, def int) int {
	if v, ok := args[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		}
	}
	return def
}

func strSliceArg(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok {
		return nil
	}
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func boolArg(args map[string]any, key string) bool {
	v, _ := args[key].(bool)
	return v
}

func isKnownService(name string) bool { return config.IsDefaultPreset(name) }

// ---- Tool implementations ----

// ensureFPMStartedMCP auto-starts a stopped FPM container before an exec, the
// MCP-side equivalent of the CLI's ensureFPMStarted. It shares phpDet.StartFPM
// with the CLI so both auto-start identically. On a TTY-less MCP connection it
// never prompts: it starts an installed-but-stopped container, or returns a
// tool-error body (install hint / start failure) for the caller to hand back to
// the client. Returns nil when the container is already running or just started.
// wakeSiteServicesMCP wakes what a project's code is about to reach: the
// activity ping every call sends wakes it too, but in the background, and the
// command would race it.
var wakeSiteServicesMCP = serviceops.WakeSiteServices

func ensureFPMStartedMCP(phpVersion, short, container string) map[string]any {
	err := phpDet.StartFPM(phpVersion, container)
	if err == nil {
		return nil
	}
	if errors.Is(err, phpDet.ErrFPMNotInstalled) {
		return toolErr(fmt.Sprintf("PHP %s is not installed — install it with `lerd install`, or start it with service_start(name: \"php%s\")", phpVersion, short))
	}
	return toolErr(fmt.Sprintf("could not start the PHP %s FPM container: %v", phpVersion, err))
}

func execArtisan(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	artisanArgs := strSliceArg(args, "args")
	if len(artisanArgs) == 0 {
		return toolErr("args is required and must be a non-empty array"), nil
	}

	consoleCmd, err := config.GetConsoleCommand(projectPath)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	out, errBody, err := runProjectPHP(projectPath, append([]string{consoleCmd}, artisanArgs...))
	if errBody != nil {
		return errBody, nil
	}
	if err != nil {
		return toolErr(fmt.Sprintf("artisan failed (%v):\n%s", err, out)), nil
	}
	return toolOK(out), nil
}

func execSites() (any, *rpcError) {
	enriched, err := siteinfo.LoadAll(siteinfo.EnrichMCP)
	if err != nil {
		return toolErr("failed to load sites: " + err.Error()), nil
	}

	type workerStatus struct {
		Name    string `json:"name"`
		Running bool   `json:"running"`
	}
	type siteInfoResp struct {
		Name            string         `json:"name"`
		Domain          string         `json:"domain"`
		Domains         []string       `json:"domains"`
		Path            string         `json:"path"`
		PHPVersion      string         `json:"php_version"`
		NodeVersion     string         `json:"node_version"`
		TLS             bool           `json:"tls"`
		Framework       string         `json:"framework,omitempty"`
		CustomContainer bool           `json:"custom_container,omitempty"`
		ContainerPort   int            `json:"container_port,omitempty"`
		ContainerSSL    bool           `json:"container_ssl,omitempty"`
		BuildFailed     bool           `json:"container_build_failed,omitempty"`
		Workers         []workerStatus `json:"workers,omitempty"`
	}

	var out []siteInfoResp
	for _, e := range enriched {
		var workers []workerStatus
		// Collect all worker statuses from enriched data
		for _, w := range []struct {
			name    string
			running bool
		}{
			{"queue", e.QueueRunning},
			{"schedule", e.ScheduleRunning},
			{"reverb", e.ReverbRunning},
			{"horizon", e.HorizonRunning},
		} {
			// Only include if the site has this worker
			switch w.name {
			case "queue":
				if !e.HasQueueWorker {
					continue
				}
			case "schedule":
				if !e.HasScheduleWorker {
					continue
				}
			case "reverb":
				if !e.HasReverb {
					continue
				}
			case "horizon":
				if !e.HasHorizon {
					continue
				}
			}
			workers = append(workers, workerStatus{Name: w.name, Running: w.running})
		}
		for _, fw := range e.FrameworkWorkers {
			workers = append(workers, workerStatus{Name: fw.Name, Running: fw.Running})
		}

		out = append(out, siteInfoResp{
			Name:            e.Name,
			Domain:          e.PrimaryDomain(),
			Domains:         e.Domains,
			Path:            e.Path,
			PHPVersion:      e.PHPVersion,
			NodeVersion:     e.NodeVersion,
			TLS:             e.Secured,
			Framework:       e.FrameworkName,
			CustomContainer: e.ContainerPort > 0,
			ContainerPort:   e.ContainerPort,
			ContainerSSL:    e.ContainerSSL,
			BuildFailed:     e.ContainerBuildFailed,
			Workers:         workers,
		})
	}
	if out == nil {
		out = []siteInfoResp{}
	}
	data, _ := json.MarshalIndent(out, "", "  ")
	return toolOK(string(data)), nil
}

func execServiceStart(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	pending, _ := serviceops.ActionDownload(name, "start", "")
	if gate := downloadGate(args, pending, "Starting "+name); gate != nil {
		return gate, nil
	}
	if err := serviceops.StartService(name); err != nil {
		return toolErr("starting " + name + ": " + err.Error()), nil
	}
	return toolOK(name + " started"), nil
}

func execServiceStop(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	if err := serviceops.StopService(name); err != nil {
		return toolErr("stopping " + name + ": " + err.Error()), nil
	}
	return toolOK(name + " stopped"), nil
}

func execServiceRestart(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	if err := serviceops.RestartService(name); err != nil {
		return toolErr("restarting " + name + ": " + err.Error()), nil
	}
	return toolOK(name + " restarted"), nil
}

// resolveNginxDomain turns the site/branch args into the domain whose custom
// nginx override to operate on. site defaults to the current context;
// branch resolves to that worktree's subdomain like the daemon does.
func resolveNginxDomain(args map[string]any) (string, error) {
	siteName := strArg(args, "site")
	var site *config.Site
	var err error
	if siteName != "" {
		if site, err = config.FindSite(siteName); err != nil {
			return "", fmt.Errorf("site not found: %s", siteName)
		}
	} else if defaultSitePath != "" {
		if site, err = config.FindSiteByPath(defaultSitePath); err != nil {
			return "", fmt.Errorf("no site for the current path; pass site=")
		}
	} else {
		return "", fmt.Errorf("site is required")
	}
	return siteops.WorktreeDomain(site, strArg(args, "branch"))
}

func execSiteNginxRead(args map[string]any) (any, *rpcError) {
	domain, err := resolveNginxDomain(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	scope, err := siteops.ParseNginxScope(strArg(args, "scope"))
	if err != nil {
		return toolErr(err.Error()), nil
	}
	got, err := siteops.ReadCustomNginx(domain, scope)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	state := "saved override"
	if !got.Exists {
		state = "no override yet — showing the template"
	}
	return toolOK(fmt.Sprintf("# %s (%s scope, %s)\n%s", domain, scope, state, got.Body)), nil
}

func execSiteNginxWrite(args map[string]any) (any, *rpcError) {
	domain, err := resolveNginxDomain(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	scope, err := siteops.ParseNginxScope(strArg(args, "scope"))
	if err != nil {
		return toolErr(err.Error()), nil
	}
	res, err := siteops.SaveCustomNginx(domain, scope, strArg(args, "content"), true)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if !res.OK {
		msg := res.Error
		if res.ValidationOutput != "" {
			msg += "\n" + res.ValidationOutput
		}
		return toolErr(msg), nil
	}
	return toolOK(fmt.Sprintf("Saved nginx override for %s and reloaded nginx.", domain)), nil
}

func execSiteNginxReset(args map[string]any) (any, *rpcError) {
	domain, err := resolveNginxDomain(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	scope, err := siteops.ParseNginxScope(strArg(args, "scope"))
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if err := siteops.ResetCustomNginx(domain, scope); err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Reset the %s scope override for %s to the bundled nginx defaults.", scope, domain)), nil
}

func execReverbStart(args map[string]any) (any, *rpcError) {
	siteName, site, errResp := requireSite(args)
	if errResp != nil {
		return errResp, nil
	}
	phpVersion := phpDet.SiteVersion(site.Path, site.PHPVersion)
	// A custom-FPM site runs its own image, so the unit binds to and execs into
	// the per-site container rather than the shared one it is never served by.
	fpmUnit := podman.FPMContainerName(*site, phpVersion)
	container := fpmUnit
	unitName := "lerd-reverb-" + siteName

	unit := fmt.Sprintf(`[Unit]
Description=Lerd Reverb (%s)
After=network.target %s.service
BindsTo=%s.service

[Service]
Type=simple
Restart=on-failure
RestartSec=5
ExecStart=%s exec -w %s %s php artisan reverb:start

[Install]
WantedBy=default.target
`, siteName, fpmUnit, fpmUnit, podman.PodmanBin(), site.Path, container)

	if err := lerdSystemd.WriteService(unitName, unit); err != nil {
		return toolErr("writing service unit: " + err.Error()), nil
	}
	if err := podman.DaemonReloadFn(); err != nil {
		return toolErr("daemon-reload: " + err.Error()), nil
	}
	_ = lerdSystemd.SyncBootArming(unitName)
	if err := lerdSystemd.StartService(unitName); err != nil {
		return toolErr("starting reverb: " + err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Reverb started for %s\nLogs: journalctl --user -u %s -f", siteName, unitName)), nil
}

func execReverbStop(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	unitName := "lerd-reverb-" + siteName
	unitFile := filepath.Join(config.SystemdUserDir(), unitName+".service")
	_ = lerdSystemd.DisableService(unitName)
	_ = podman.StopUnit(unitName)
	if err := os.Remove(unitFile); err != nil && !os.IsNotExist(err) {
		return toolErr("removing unit file: " + err.Error()), nil
	}
	_ = podman.DaemonReloadFn()
	return toolOK("Reverb stopped for " + siteName), nil
}

func execHorizonStart(args map[string]any) (any, *rpcError) {
	siteName, site, errResp := requireSite(args)
	if errResp != nil {
		return errResp, nil
	}
	// Check composer.json for laravel/horizon
	composerData, readErr := os.ReadFile(filepath.Join(site.Path, "composer.json"))
	if readErr != nil || !strings.Contains(string(composerData), `"laravel/horizon"`) {
		return toolErr("laravel/horizon is not installed in " + siteName), nil
	}
	phpVersion := phpDet.SiteVersion(site.Path, site.PHPVersion)
	// A custom-FPM site runs its own image, so the unit binds to and execs into
	// the per-site container rather than the shared one it is never served by.
	fpmUnit := podman.FPMContainerName(*site, phpVersion)
	container := fpmUnit
	unitName := "lerd-horizon-" + siteName

	unit := fmt.Sprintf(`[Unit]
Description=Lerd Horizon (%s)
After=network.target %s.service
BindsTo=%s.service

[Service]
Type=simple
Restart=always
RestartSec=5
ExecStart=%s exec -w %s %s php artisan horizon

[Install]
WantedBy=default.target
`, siteName, fpmUnit, fpmUnit, podman.PodmanBin(), site.Path, container)

	if err := lerdSystemd.WriteService(unitName, unit); err != nil {
		return toolErr("writing service unit: " + err.Error()), nil
	}
	if err := podman.DaemonReloadFn(); err != nil {
		return toolErr("daemon-reload: " + err.Error()), nil
	}
	_ = lerdSystemd.SyncBootArming(unitName)
	if err := lerdSystemd.StartService(unitName); err != nil {
		return toolErr("starting horizon: " + err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Horizon started for %s\nLogs: journalctl --user -u %s -f", siteName, unitName)), nil
}

func execHorizonStop(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	unitName := "lerd-horizon-" + siteName
	unitFile := filepath.Join(config.SystemdUserDir(), unitName+".service")
	_ = lerdSystemd.DisableService(unitName)
	_ = podman.StopUnit(unitName)
	if err := os.Remove(unitFile); err != nil && !os.IsNotExist(err) {
		return toolErr("removing unit file: " + err.Error()), nil
	}
	_ = podman.DaemonReloadFn()
	return toolOK("Horizon stopped for " + siteName), nil
}

func execScheduleStart(args map[string]any) (any, *rpcError) {
	siteName, site, errResp := requireSite(args)
	if errResp != nil {
		return errResp, nil
	}
	phpVersion := phpDet.SiteVersion(site.Path, site.PHPVersion)
	// A custom-FPM site runs its own image, so the unit binds to and execs into
	// the per-site container rather than the shared one it is never served by.
	fpmUnit := podman.FPMContainerName(*site, phpVersion)
	container := fpmUnit
	unitName := "lerd-schedule-" + siteName

	unit := fmt.Sprintf(`[Unit]
Description=Lerd Scheduler (%s)
After=network.target %s.service
BindsTo=%s.service

[Service]
Type=simple
Restart=always
RestartSec=5
ExecStart=%s exec -w %s %s php artisan schedule:work

[Install]
WantedBy=default.target
`, siteName, fpmUnit, fpmUnit, podman.PodmanBin(), site.Path, container)

	if err := lerdSystemd.WriteService(unitName, unit); err != nil {
		return toolErr("writing service unit: " + err.Error()), nil
	}
	if err := podman.DaemonReloadFn(); err != nil {
		return toolErr("daemon-reload: " + err.Error()), nil
	}
	_ = lerdSystemd.SyncBootArming(unitName)
	if err := lerdSystemd.StartService(unitName); err != nil {
		return toolErr("starting scheduler: " + err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Scheduler started for %s\nLogs: journalctl --user -u %s -f", siteName, unitName)), nil
}

func execScheduleStop(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	unitName := "lerd-schedule-" + siteName
	unitFile := filepath.Join(config.SystemdUserDir(), unitName+".service")
	_ = lerdSystemd.DisableService(unitName)
	_ = podman.StopUnit(unitName)
	if err := os.Remove(unitFile); err != nil && !os.IsNotExist(err) {
		return toolErr("removing unit file: " + err.Error()), nil
	}
	_ = podman.DaemonReloadFn()
	return toolOK("Scheduler stopped for " + siteName), nil
}

func execStripeListen(args map[string]any) (any, *rpcError) {
	siteName, site, errResp := requireSite(args)
	if errResp != nil {
		return errResp, nil
	}
	apiKey := strArg(args, "api_key")
	if apiKey != "" && strings.ContainsAny(apiKey, " \t\r\n") {
		// Interpolated into the listener unit's ExecStart line alongside
		// --forward-to; whitespace/newline would inject a stripe-cli argument
		// or a systemd directive, the same vector the webhook path guards.
		return toolErr("invalid api_key: must not contain whitespace"), nil
	}
	auth := config.StripeAuth{APIKey: apiKey}
	if apiKey == "" {
		var err error
		if auth, err = config.ResolveStripeAuth(site.Path); err != nil {
			return toolErr(err.Error() + "; pass api_key or set project_name with stripe_config"), nil
		}
	}
	// Validate as the CLI does: an unchecked path interpolates straight into
	// the unit's ExecStart, where a space adds a stripe-cli argument and a
	// newline ends the systemd directive.
	webhookPath, err := config.ValidateStripeWebhookPath(strArg(args, "webhook_path"))
	if err != nil {
		return toolErr(err.Error()), nil
	}
	scheme := "http"
	if site.Secured {
		scheme = "https"
	}
	forward, err := config.ResolveStripeForward(site.Path, scheme+"://"+site.PrimaryDomain(), webhookPath)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	unitName := "lerd-stripe-" + siteName
	unit := podman.StripeListenUnit(siteName, auth, forward)

	if err := lerdSystemd.WriteService(unitName, unit); err != nil {
		return toolErr("writing service unit: " + err.Error()), nil
	}
	if err := podman.DaemonReloadFn(); err != nil {
		return toolErr("daemon-reload: " + err.Error()), nil
	}
	_ = lerdSystemd.SyncBootArming(unitName)
	// A restart, so a listener already running picks up the new settings.
	if err := lerdSystemd.RestartService(unitName); err != nil {
		return toolErr("starting stripe listener: " + err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Stripe listener started for %s\n%s\nLogs: journalctl --user -u %s -f", siteName, strings.Join(forward.Describe(), "\n"), unitName)), nil
}

func execStripeListenStop(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	unitName := "lerd-stripe-" + siteName
	unitFile := filepath.Join(config.SystemdUserDir(), unitName+".service")
	_ = lerdSystemd.DisableService(unitName)
	_ = podman.StopUnit(unitName)
	if err := os.Remove(unitFile); err != nil && !os.IsNotExist(err) {
		return toolErr("removing unit file: " + err.Error()), nil
	}
	_ = podman.DaemonReloadFn()
	return toolOK("Stripe listener stopped for " + siteName), nil
}

func execStripeConfig(args map[string]any) (any, *rpcError) {
	siteName, site, errResp := requireSite(args)
	if errResp != nil {
		return errResp, nil
	}
	webhookPath := strArg(args, "webhook_path")
	secretEnvKey := strArg(args, "secret_env_key")
	// Presence, not value: an empty project_name clears it.
	_, hasProject := args["project_name"]
	update := config.StripeUpdate{Path: webhookPath, SecretEnvKey: secretEnvKey}
	// An empty value clears these, so one of the wrong type must not read as empty.
	if raw, ok := args["thin_events"]; ok {
		list, isList := raw.([]any)
		events := strSliceArg(args, "thin_events")
		if !isList || len(events) != len(list) {
			return toolErr("thin_events must be a list of event type strings"), nil
		}
		update.ThinEvents = &events
	}
	if raw, ok := args["thin_path"]; ok {
		thinPath, isString := raw.(string)
		if !isString {
			return toolErr("thin_path must be a string"), nil
		}
		update.ThinPath = &thinPath
	}

	// No fields: report current settings instead of writing.
	if webhookPath == "" && secretEnvKey == "" && !hasProject && update.ThinEvents == nil && update.ThinPath == nil {
		key, _ := config.ResolveStripeSecret(site.Path)
		if key == "" {
			key = "(none found; looked for " + strings.Join(config.StripeSecretEnvCandidates, ", ") + ")"
		}
		project := config.StripeProjectName(site.Path)
		if project == "" {
			project = "(none, the .env key is used)"
		}
		thin := "(none)"
		if events, thinPath := config.StripeThinSettings(site.Path); len(events) > 0 {
			if thinPath == "" {
				thinPath = "the webhook path, which gets no other events"
			}
			thin = strings.Join(events, ", ") + " to " + thinPath
		}
		return toolOK(fmt.Sprintf("Stripe config for %s\nWebhook path: %s\nSecret env key: %s\nCLI project: %s\nThin events: %s",
			siteName, config.StripeWebhookPath(site.Path), key, project, thin)), nil
	}

	if err := config.ValidateStripeSettings(webhookPath, strArg(args, "project_name")); err != nil {
		return toolErr(err.Error()), nil
	}
	if err := config.SetProjectStripe(site.Path, update); err != nil {
		return toolErr("saving stripe config: " + err.Error()), nil
	}
	if hasProject {
		if err := gitpkg.ExcludeLocalOverride(site.Path); err != nil {
			return toolErr("excluding " + config.LocalOverrideFile + " from git: " + err.Error()), nil
		}
		if err := config.SetProjectStripeProjectName(site.Path, strArg(args, "project_name")); err != nil {
			return toolErr("saving stripe config: " + err.Error()), nil
		}
	}

	// Re-forward a running listener to the new route by rewriting + restarting
	// its unit; the start path reads the freshly saved path from .lerd.yaml.
	if lerdSystemd.IsServiceActive("lerd-stripe-" + siteName) {
		return execStripeListen(args)
	}
	return toolOK(fmt.Sprintf("Updated Stripe config for %s\nWebhook path: %s",
		siteName, config.StripeWebhookPath(site.Path))), nil
}

// composerExecArgs builds the podman exec argv for a composer run in a project's
// container. It runs lerd's own phar rather than the composer the image carries,
// so an assistant and the CLI are on the same version of it, and forwards the
// host variables an external environment provider asked lerd to pass on.
func composerExecArgs(container, workdir string, env, composerArgs []string) []string {
	args := []string{"exec", "-w", workdir,
		"--env", "HOME=" + os.Getenv("HOME"),
		"--env", "COMPOSER_HOME=" + composer.HomeDir(),
	}
	for _, e := range append(composer.Env(workdir), env...) {
		args = append(args, "--env", e)
	}
	args = append(args, envpass.Args(workdir, os.Environ())...)
	args = append(args, phpDet.SiteEnvArgs(workdir)...)
	args = append(args, containerNodeEnvArgs(workdir)...)
	args = append(args, container, "php", composer.PharPath())
	return append(args, composerArgs...)
}

func execComposer(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	composerArgs := strSliceArg(args, "args")
	if len(composerArgs) == 0 {
		return toolErr("args is required and must be a non-empty array"), nil
	}

	phpVersion, err := phpDet.VersionForDir(projectPath)
	if err != nil {
		return toolErr(err.Error()), nil
	}

	if nativeRuntime() {
		var out bytes.Buffer
		if err := runOnHost(projectPath, append([]string{"php", composer.PharPath()}, composerArgs...), &out, composer.Env(projectPath)...); err != nil {
			return toolErr(fmt.Sprintf("composer failed (%v):\n%s", err, stripANSI(out.String()))), nil
		}
		return toolOK(stripANSI(strings.TrimSpace(out.String()))), nil
	}

	short := strings.ReplaceAll(phpVersion, ".", "")
	container := phpDet.FPMContainerForDir(projectPath, phpVersion)
	if errBody := ensureFPMStartedMCP(phpVersion, short, container); errBody != nil {
		return errBody, nil
	}
	if err := wakeSiteServicesMCP(projectPath); err != nil {
		return toolErr(err.Error()), nil
	}

	cmdArgs := composerExecArgs(container, projectPath, agentenv.MCPInject(os.Environ()), composerArgs)

	var out bytes.Buffer
	writeImageNodeWarning(&out, projectPath)
	cmd := podman.Cmd(cmdArgs...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := runCall(cmd, container); err != nil {
		return toolErr(fmt.Sprintf("composer failed (%v):\n%s", err, stripANSI(out.String()))), nil
	}
	return toolOK(stripANSI(strings.TrimSpace(out.String()))), nil
}

func execVendorBins(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	dir := filepath.Join(projectPath, "vendor", "bin")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return toolErr("no vendor/bin directory — run composer install first"), nil
		}
		return toolErr("failed to read vendor/bin: " + err.Error()), nil
	}
	var bins []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		bins = append(bins, e.Name())
	}
	sort.Strings(bins)
	if len(bins) == 0 {
		return toolOK("vendor/bin is empty"), nil
	}
	return toolOK(strings.Join(bins, "\n")), nil
}

func execVendorRun(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	bin := strArg(args, "bin")
	if bin == "" {
		return toolErr("bin is required"), nil
	}
	// Reject path separators — composer bins are flat filenames.
	if strings.ContainsAny(bin, "/\\") {
		return toolErr("bin must be a plain filename, not a path"), nil
	}
	binPath := filepath.Join(projectPath, "vendor", "bin", bin)
	info, statErr := os.Stat(binPath)
	if statErr != nil || info.IsDir() {
		return toolErr(fmt.Sprintf("vendor/bin/%s not found in %s", bin, projectPath)), nil
	}
	binArgs := strSliceArg(args, "args")

	out, errBody, err := runProjectPHP(projectPath, append([]string{"vendor/bin/" + bin}, binArgs...))
	if errBody != nil {
		return errBody, nil
	}
	if err != nil {
		return toolErr(fmt.Sprintf("vendor/bin/%s failed (%v):\n%s", bin, err, out)), nil
	}
	return toolOK(out), nil
}

// runProjectPHP runs php with argv where the project's PHP runs, returning its
// output. errBody is the tool error to answer with when it could not start.
func runProjectPHP(projectPath string, argv []string) (text string, errBody any, runErr error) {
	phpVersion, err := phpDet.VersionForDir(projectPath)
	if err != nil {
		return "", toolErr(err.Error()), nil
	}
	var out bytes.Buffer
	if nativeRuntime() {
		err := runOnHost(projectPath, append([]string{"php"}, argv...), &out)
		return stripANSI(strings.TrimSpace(out.String())), nil, err
	}

	short := strings.ReplaceAll(phpVersion, ".", "")
	container := phpDet.FPMContainerForDir(projectPath, phpVersion)
	if body := ensureFPMStartedMCP(phpVersion, short, container); body != nil {
		return "", body, nil
	}
	if err := wakeSiteServicesMCP(projectPath); err != nil {
		return "", toolErr(err.Error()), nil
	}

	writeImageNodeWarning(&out, projectPath)
	cmd := podman.Cmd(projectPHPArgs(container, projectPath, argv)...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = runCall(cmd, container)
	return stripANSI(strings.TrimSpace(out.String())), nil, err
}

// projectPHPArgs is the podman exec that runs php with argv in container.
func projectPHPArgs(container, projectPath string, argv []string) []string {
	args := []string{"exec", "-w", projectPath}
	for _, e := range agentenv.MCPInject(os.Environ()) {
		args = append(args, "--env", e)
	}
	args = append(args, envpass.Args(projectPath, os.Environ())...)
	args = append(args, phpDet.SiteEnvArgs(projectPath)...)
	args = append(args, containerNodeEnvArgs(projectPath)...)
	args = append(args, container, "php")
	args = append(args, config.CLIIniArgsForDir(projectPath)...)
	return append(args, argv...)
}

// writeImageNodeWarning puts the image's-Node notice at the top of a run's
// output, where the assistant reading it sees why node is not the site's.
func writeImageNodeWarning(out *bytes.Buffer, dir string) {
	if w := phpDet.ImageNodeWarning(dir); w != "" {
		out.WriteString(w + "\n")
	}
}

// containerNodeEnvArgs leads the exec's PATH with the site's Node when its musl
// build is on disk, as the CLI's execs do; nothing otherwise.
func containerNodeEnvArgs(dir string) []string {
	if path := phpDet.WithContainerNode(dir, podman.ContainerPath); path != podman.ContainerPath {
		return []string{"--env", "PATH=" + path}
	}
	return nil
}

func execNodeInstall(args map[string]any) (any, *rpcError) {
	version := strArg(args, "version")
	if version == "" {
		return toolErr("version is required"), nil
	}

	mgr := lerdNode.Active()
	if !mgr.Available() {
		return toolErr(mgr.Name() + " not found — run 'lerd install' to set up Node.js management"), nil
	}
	if err := mgr.Install(version); err != nil {
		return toolErr(fmt.Sprintf("node install %s failed: %v", version, err)), nil
	}
	return toolOK("installed Node " + version), nil
}

func execNodeUninstall(args map[string]any) (any, *rpcError) {
	version := strArg(args, "version")
	if version == "" {
		return toolErr("version is required"), nil
	}

	mgr := lerdNode.Active()
	if !mgr.Available() {
		return toolErr(mgr.Name() + " not found — run 'lerd install' to set up Node.js management"), nil
	}
	if err := mgr.Uninstall(version); err != nil {
		return toolErr(fmt.Sprintf("node uninstall %s failed: %v", version, err)), nil
	}
	return toolOK("uninstalled Node " + version), nil
}

func execRuntimeVersions() (any, *rpcError) {
	cfg, _ := config.LoadGlobal()

	// PHP versions
	phpVersions, _ := phpDet.ListInstalled()
	defaultPHP := ""
	if cfg != nil {
		defaultPHP = cfg.PHP.DefaultVersion
	}

	// Node.js versions via the active version manager. Goes through the shared
	// internal/node helper so the MCP and the web UI (/api/node-versions)
	// return the same shape: major-only deduped majors like "20", "18".
	defaultNode := ""
	if cfg != nil {
		defaultNode = cfg.Node.DefaultVersion
	}
	nodeVersions := lerdNode.ListInstalled()

	type runtimeEntry struct {
		Installed      []string `json:"installed"`
		DefaultVersion string   `json:"default_version"`
	}
	type runtimeResult struct {
		PHP  runtimeEntry `json:"php"`
		Node runtimeEntry `json:"node"`
	}

	if phpVersions == nil {
		phpVersions = []string{}
	}
	if nodeVersions == nil {
		nodeVersions = []string{}
	}

	data, _ := json.MarshalIndent(runtimeResult{
		PHP:  runtimeEntry{Installed: phpVersions, DefaultVersion: defaultPHP},
		Node: runtimeEntry{Installed: nodeVersions, DefaultVersion: defaultNode},
	}, "", "  ")
	return toolOK(string(data)), nil
}

func execStatus() (any, *rpcError) {
	cfg, _ := config.LoadGlobal()
	tld := "test"
	if cfg != nil && cfg.DNS.TLD != "" {
		tld = cfg.DNS.TLD
	}

	type phpStatus struct {
		Version string `json:"version"`
		Running bool   `json:"running"`
	}
	type result struct {
		DNS struct {
			OK  bool   `json:"ok"`
			TLD string `json:"tld"`
		} `json:"dns"`
		Nginx struct {
			Running bool `json:"running"`
		} `json:"nginx"`
		Watcher struct {
			Running bool `json:"running"`
		} `json:"watcher"`
		PHPFPMs []phpStatus `json:"php_fpms"`
		// Tools are the managed host binaries against their pinned versions;
		// ToolsHint tells the assistant how to apply a pending update.
		Tools     []tools.ToolStatus `json:"tools"`
		ToolsHint string             `json:"tools_hint,omitempty"`
	}

	var r result
	r.DNS.TLD = tld
	r.DNS.OK, _ = dns.Check(tld)
	r.Nginx.Running = webserver.Running()
	r.Watcher.Running = exec.Command("systemctl", "--user", "is-active", "--quiet", "lerd-watcher").Run() == nil

	versions, _ := phpDet.ListInstalled()
	for _, v := range versions {
		short := strings.ReplaceAll(v, ".", "")
		running, _ := podman.ContainerRunning("lerd-php" + short + "-fpm")
		r.PHPFPMs = append(r.PHPFPMs, phpStatus{Version: v, Running: running})
	}
	for _, s := range tools.StatusAll(context.Background()) {
		if s.UpdateAvailable {
			r.ToolsHint = "a tool differs from its pinned version; the user can apply it with `lerd tools:update` (CLI-only)"
		}
		r.Tools = append(r.Tools, s)
	}

	data, _ := json.MarshalIndent(r, "", "  ")
	return toolOK(string(data)), nil
}

func execDoctor() (any, *rpcError) {
	self, err := os.Executable()
	if err != nil {
		return toolErr("could not resolve lerd executable: " + err.Error()), nil
	}

	// Reuse the CLI's structured diagnostic so the check set and its fix tiers
	// stay single-sourced, then wrap it with instructions the assistant can act on.
	var out bytes.Buffer
	cmd := exec.Command(self, "doctor", "--json")
	cmd.Stdout = &out
	cmd.Stderr = &out
	if runErr := cmd.Run(); runErr != nil {
		return toolErr(fmt.Sprintf("doctor failed (%v):\n%s", runErr, stripANSI(out.String()))), nil
	}

	var report map[string]any
	if jsonErr := json.Unmarshal(out.Bytes(), &report); jsonErr != nil {
		return toolOK(stripANSI(strings.TrimSpace(out.String()))), nil
	}

	report["how_to_fix"] = "Each finding carries fix.tier. 'auto': call diag action doctor_fix to apply the safe repairs (it runs the non-sudo fixes and re-checks), then call doctor again to confirm. 'manual': the repair needs sudo, so give the user the finding's hint as the exact command to run, never run sudo yourself. 'none': external state (a foreign process on a port, a config syntax error) to explain to the user. If a finding is unclear or cannot be fixed here, offer to file it on GitHub with diag action bug_report (an anonymised report to attach to a new issue at https://github.com/lerd-env/lerd/issues)."

	data, _ := json.MarshalIndent(report, "", "  ")
	return toolOK(string(data)), nil
}

func execWhich(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}

	self, err := os.Executable()
	if err != nil {
		return toolErr("could not resolve lerd executable: " + err.Error()), nil
	}

	var out bytes.Buffer
	cmd := exec.Command(self, "which")
	cmd.Dir = projectPath
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return toolErr(fmt.Sprintf("which failed (%v):\n%s", err, stripANSI(out.String()))), nil
	}
	return toolOK(stripANSI(strings.TrimSpace(out.String()))), nil
}

func execDoctorFix() (any, *rpcError) {
	self, err := os.Executable()
	if err != nil {
		return toolErr("could not resolve lerd executable: " + err.Error()), nil
	}

	// Reuse the CLI fix path. With no tty the confirm prompts read EOF and fall
	// back to their default, so only the safe (non-heavy) automatic fixes run;
	// install and cleanup are left for the user to run interactively.
	var out bytes.Buffer
	cmd := exec.Command(self, "doctor", "--fix", "--yes")
	cmd.Stdout = &out
	cmd.Stderr = &out
	_ = cmd.Run()
	return toolOK(stripANSI(strings.TrimSpace(out.String()))), nil
}

func execCheck(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}

	path := filepath.Join(projectPath, ".lerd.yaml")
	_, baseErr := os.Stat(path)
	_, localErr := os.Stat(config.LocalOverridePath(projectPath))
	if os.IsNotExist(baseErr) && os.IsNotExist(localErr) {
		return toolErr("no .lerd.yaml found in " + projectPath), nil
	}

	cfg, err := config.LoadProjectConfig(projectPath)
	if err != nil {
		return toolErr("invalid .lerd.yaml: " + err.Error()), nil
	}

	type checkItem struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		Detail string `json:"detail,omitempty"`
	}
	type checkResult struct {
		Valid    bool        `json:"valid"`
		Errors   int         `json:"errors"`
		Warnings int         `json:"warnings"`
		Items    []checkItem `json:"items"`
	}

	var r checkResult
	add := func(name, status, detail string) {
		r.Items = append(r.Items, checkItem{Name: name, Status: status, Detail: detail})
		switch status {
		case "fail":
			r.Errors++
		case "warn":
			r.Warnings++
		}
	}

	// PHP version
	if cfg.PHPVersion != "" {
		if err := validatePHPVersionMCP(cfg.PHPVersion); err != nil {
			add("php_version", "fail", cfg.PHPVersion+" — "+err.Error())
		} else if !phpDet.IsInstalled(cfg.PHPVersion) {
			add("php_version", "warn", cfg.PHPVersion+" not installed")
		} else {
			add("php_version", "ok", cfg.PHPVersion)
		}
	}

	// Node version
	if cfg.NodeVersion != "" {
		add("node_version", "ok", cfg.NodeVersion)
	}

	// Request timeout
	if cfg.RequestTimeout != 0 {
		if cfg.RequestTimeout < 0 {
			add("request_timeout", "fail", fmt.Sprintf("%d — must be a positive number of seconds", cfg.RequestTimeout))
		} else {
			add("request_timeout", "ok", fmt.Sprintf("%ds", cfg.RequestTimeout))
		}
	}

	// Framework
	if cfg.Framework != "" {
		if cfg.FrameworkDef != nil {
			add("framework", "ok", cfg.Framework+" (inline)")
		} else if _, ok := config.GetFramework(cfg.Framework); ok {
			add("framework", "ok", cfg.Framework)
		} else {
			add("framework", "warn", cfg.Framework+" is not a known framework")
		}
	}

	// Workers
	if len(cfg.Workers) > 0 {
		if cfg.Container != nil {
			// Custom container site: workers must be defined in custom_workers.
			for _, w := range cfg.Workers {
				if _, ok := cfg.CustomWorkers[w]; ok {
					add("worker_"+w, "ok", "")
				} else {
					add("worker_"+w, "fail", "not defined in custom_workers")
				}
			}
		} else {
			fwName := cfg.Framework
			if fwName == "" {
				fwName, _ = config.DetectFrameworkForDir(projectPath)
			}
			fw, hasFw := config.GetFramework(fwName)

			hasQueue, hasHorizon := false, false
			for _, w := range cfg.Workers {
				if w == "queue" {
					hasQueue = true
				}
				if w == "horizon" {
					hasHorizon = true
				}
				switch w {
				case "horizon":
					if !siteHasComposerPkg(projectPath, `"laravel/horizon"`) {
						add("worker_"+w, "warn", "laravel/horizon not installed")
					} else {
						add("worker_"+w, "ok", "")
					}
				case "reverb":
					if !siteUsesReverb(projectPath) {
						add("worker_"+w, "warn", "reverb not configured")
					} else {
						add("worker_"+w, "ok", "")
					}
				case "queue", "schedule":
					if hasFw && fw.Workers != nil {
						if _, ok := fw.Workers[w]; ok {
							add("worker_"+w, "ok", "")
						} else {
							add("worker_"+w, "warn", "not defined for framework "+fwName)
						}
					} else {
						add("worker_"+w, "warn", "no framework detected")
					}
				default:
					if hasFw && fw.Workers != nil {
						if _, ok := fw.Workers[w]; ok {
							add("worker_"+w, "ok", "")
						} else {
							add("worker_"+w, "fail", "not defined for framework "+fwName)
						}
					} else {
						add("worker_"+w, "fail", "no framework worker definition found")
					}
				}
			}
			if hasQueue && hasHorizon {
				add("workers_conflict", "warn", "both queue and horizon listed — horizon manages queues")
			}
			if hasQueue && siteHasComposerPkg(projectPath, `"laravel/horizon"`) {
				add("workers_conflict", "warn", "queue listed but horizon installed — horizon will be started instead")
			}
		}
	}

	// Services
	for _, svc := range cfg.Services {
		if svc.Custom != nil {
			if svc.Custom.Image == "" {
				add("service_"+svc.Name, "fail", "inline definition missing image")
			} else {
				add("service_"+svc.Name, "ok", "inline, image: "+svc.Custom.Image)
			}
			continue
		}
		if svc.Preset != "" {
			if _, err := config.LoadPreset(svc.Preset); err != nil {
				add("service_"+svc.Name, "fail", fmt.Sprintf("unknown preset %q", svc.Preset))
			} else if !serviceops.ServiceInstalled(svc.Name) {
				add("service_"+svc.Name, "warn", fmt.Sprintf("preset %q not installed — run: lerd service preset install %s", svc.Preset, svc.Preset))
			} else {
				add("service_"+svc.Name, "ok", "preset: "+svc.Preset)
			}
			continue
		}
		if isKnownService(svc.Name) {
			add("service_"+svc.Name, "ok", "")
			continue
		}
		if serviceops.ServiceInstalled(svc.Name) {
			add("service_"+svc.Name, "ok", "custom")
		} else {
			add("service_"+svc.Name, "fail", fmt.Sprintf("not installed — run `lerd service preset install %s` (if it's a bundled preset) or `lerd service add --name %s ...`", svc.Name, svc.Name))
		}
	}

	// Container
	if cfg.Container != nil {
		if cfg.Container.Port <= 0 || cfg.Container.Port > 65535 {
			add("container.port", "fail", "required and must be 1–65535")
		} else {
			add("container.port", "ok", fmt.Sprintf("%d", cfg.Container.Port))
		}
		cfPath := cfg.Container.Containerfile
		if cfPath == "" {
			cfPath = "Containerfile.lerd"
		}
		if _, err := os.Stat(filepath.Join(projectPath, cfPath)); os.IsNotExist(err) {
			add("container.containerfile", "warn", cfPath+" not found — lerd link will fail")
		} else {
			add("container.containerfile", "ok", cfPath)
		}
		if cfg.Container.BuildContext != "" {
			if _, err := os.Stat(filepath.Join(projectPath, cfg.Container.BuildContext)); os.IsNotExist(err) {
				add("container.build_context", "warn", cfg.Container.BuildContext+" not found")
			} else {
				add("container.build_context", "ok", cfg.Container.BuildContext)
			}
		}
		if cfg.Container.SSL {
			add("container.ssl", "ok", "nginx will proxy_pass via HTTPS with ssl_verify off; only right when the app serves TLS itself, the site's HTTPS is secured")
		}
	}

	// custom_workers
	for name, w := range cfg.CustomWorkers {
		if w.Command == "" {
			add("custom_worker."+name, "fail", "command is required")
		} else {
			add("custom_worker."+name, "ok", "")
		}
	}

	// db
	if cfg.DB.Service != "" {
		if isKnownService(cfg.DB.Service) {
			add("db.service", "ok", cfg.DB.Service)
		} else if serviceops.ServiceInstalled(cfg.DB.Service) {
			add("db.service", "ok", cfg.DB.Service+" (custom)")
		} else {
			add("db.service", "fail", cfg.DB.Service+" is not a known service")
		}
	}

	r.Valid = r.Errors == 0
	data, _ := json.MarshalIndent(r, "", "  ")
	return toolOK(string(data)), nil
}

func validatePHPVersionMCP(s string) error {
	if !config.ValidPHPVersion(s) {
		return fmt.Errorf("must be MAJOR.MINOR format")
	}
	return nil
}

func siteHasComposerPkg(sitePath, pkg string) bool {
	data, err := os.ReadFile(filepath.Join(sitePath, "composer.json"))
	if err != nil {
		return false
	}
	return strings.Contains(string(data), pkg)
}

func siteUsesReverb(sitePath string) bool {
	if siteHasComposerPkg(sitePath, `"laravel/reverb"`) {
		return true
	}
	for _, name := range []string{".env", ".env.example"} {
		if envfile.ReadKey(filepath.Join(sitePath, name), "BROADCAST_CONNECTION") == "reverb" {
			return true
		}
	}
	return false
}

func execServiceAdd(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	image := strArg(args, "image")
	if image == "" {
		return toolErr("image is required"), nil
	}

	if isKnownService(name) {
		return toolErr(name + " is a built-in service and cannot be redefined"), nil
	}
	if serviceops.ServiceInstalled(name) {
		return toolErr("custom service " + name + " already exists; remove it first with service_remove"), nil
	}

	svc := &config.CustomService{
		Name:        name,
		Image:       image,
		Ports:       strSliceArg(args, "ports"),
		EnvVars:     strSliceArg(args, "env_vars"),
		Description: strArg(args, "description"),
		Dashboard:   strArg(args, "dashboard"),
		DataDir:     strArg(args, "data_dir"),
		DependsOn:   strSliceArg(args, "depends_on"),
		Init:        boolArg(args, "init"),
	}

	if envList := strSliceArg(args, "environment"); len(envList) > 0 {
		svc.Environment = make(map[string]string, len(envList))
		for _, kv := range envList {
			k, v, _ := strings.Cut(kv, "=")
			svc.Environment[k] = v
		}
	}

	if err := config.SaveCustomService(svc); err != nil {
		return toolErr("saving service config: " + err.Error()), nil
	}
	_ = config.SetServiceRemoved(svc.Name, false)

	if err := serviceops.EnsureCustomServiceQuadlet(svc); err != nil {
		return toolErr("writing quadlet: " + err.Error()), nil
	}

	return toolOK(fmt.Sprintf("Custom service %q added. Start it with service_start(name: %q).", name, name)), nil
}

func execServiceRemove(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	removeData := boolArg(args, "remove_data")

	opts := serviceops.RemoveOptions{RemoveData: removeData, SkipSnapshot: boolArg(args, "no_snapshot")}
	taken := ""
	if err := serviceops.RemoveService(name, opts, snapshotNoter(&taken)); err != nil {
		return toolErr(err.Error()), nil
	}

	if removeData {
		return toolOK(fmt.Sprintf("Service %q removed. Data renamed aside as %s.pre-remove-<ts>.%s", name, config.DataSubDir(name), taken)), nil
	}
	return toolOK(fmt.Sprintf("Service %q removed. Persistent data was NOT deleted.", name)), nil
}

func execServiceReinstall(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	pending, _ := serviceops.ActionDownload(name, "reinstall", "")
	if gate := downloadGate(args, pending, "Reinstalling "+name); gate != nil {
		return gate, nil
	}
	resetData := boolArg(args, "reset_data")
	opts := serviceops.ReinstallOptions{ResetData: resetData, SkipSnapshot: boolArg(args, "no_snapshot")}
	taken := ""
	if err := serviceops.ReinstallService(name, opts, snapshotNoter(&taken)); err != nil {
		return toolErr(err.Error()), nil
	}
	if resetData {
		return toolOK(fmt.Sprintf("Service %q reinstalled with fresh data; linked sites' DBs/buckets were recreated.%s", name, taken)), nil
	}
	return toolOK(fmt.Sprintf("Service %q reinstalled (data preserved).", name)), nil
}

// snapshotNoter collects the safety-snapshot line off the phase stream, so the
// tool result can tell the caller what to restore from rather than leaving the
// snapshot to be discovered in db:snapshots.
func snapshotNoter(out *string) func(serviceops.PhaseEvent) {
	return func(e serviceops.PhaseEvent) {
		if e.Phase == "snapshot_taken" {
			*out = " " + e.Message
		}
	}
}

// resolveTunableService returns the resolved service definition + the
// in-container mount target, or a typed MCP error mapping the sentinel
// errors from serviceops. Used as the shared preamble of every
// service_config action so install / family checks stay in sync with
// the HTTP handlers.
func resolveTunableService(name string) (*config.CustomService, string, map[string]any) {
	if name == "" {
		return nil, "", toolErr("name is required")
	}
	if !serviceops.ServiceInstalled(name) {
		return nil, "", toolErr(fmt.Sprintf("service %q is not installed; run `lerd service preset install %s` first", name, name))
	}
	svc, err := config.ResolveServiceForTuning(name)
	if err != nil {
		return nil, "", toolErr(fmt.Sprintf("service %q: %v", name, err))
	}
	target, ok := config.ServiceTuningMount(svc)
	if !ok {
		return nil, "", toolErr(fmt.Sprintf("service %q does not support tuning (family %q). Built-in tunable families: %s. Custom services can opt in via a `tuning:` block in the service YAML.", name, config.FamilyOf(svc), strings.Join(config.TuningFamilies(), ", ")))
	}
	return svc, target, nil
}

func execServiceConfigRead(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	svc, target, errResp := resolveTunableService(name)
	if errResp != nil {
		return errResp, nil
	}
	if err := config.MaterializeServiceTuning(svc); err != nil {
		return toolErr("creating tuning file: " + err.Error()), nil
	}
	body, err := os.ReadFile(config.ServiceTuningFile(name))
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return toolErr("reading tuning file: " + err.Error()), nil
	}
	backups, _ := serviceops.ListTuningBackups(name)
	backupNames := make([]string, 0, len(backups))
	for _, b := range backups {
		backupNames = append(backupNames, b.Name)
	}
	payload, _ := json.MarshalIndent(map[string]any{
		"name":    name,
		"target":  target,
		"path":    config.ServiceTuningFile(name),
		"exists":  exists,
		"content": string(body),
		"backups": backupNames,
	}, "", "  ")
	return toolOK(string(payload)), nil
}

func execServiceConfigWrite(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	content := strArg(args, "content")
	backup := boolArg(args, "backup")
	if _, _, errResp := resolveTunableService(name); errResp != nil {
		return errResp, nil
	}
	res, err := serviceops.SaveTuningOverride(name, content, backup)
	if err != nil {
		// The save may have auto-rolled back; surface that distinctly so
		// callers know the running service is back on its prior bytes
		// rather than wedged on the broken save.
		msg := err.Error()
		if res.RolledBack {
			msg = "save reverted (prior config restored): " + msg
		}
		return toolErr(msg), nil
	}
	out := fmt.Sprintf("Saved tuning override for %q. ", name)
	if res.BackupName != "" {
		out += "Backup staged as " + res.BackupName + ". "
	}
	out += "Service restarted and ready."
	return toolOK(out), nil
}

func execServiceConfigListBackups(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if _, _, errResp := resolveTunableService(name); errResp != nil {
		return errResp, nil
	}
	backups, err := serviceops.ListTuningBackups(name)
	if err != nil {
		return toolErr("listing backups: " + err.Error()), nil
	}
	if backups == nil {
		backups = []serviceops.TuningBackup{}
	}
	payload, _ := json.MarshalIndent(map[string]any{
		"name":    name,
		"backups": backups,
	}, "", "  ")
	return toolOK(string(payload)), nil
}

func execServiceConfigRestore(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	backupName := strArg(args, "backup_name")
	if _, _, errResp := resolveTunableService(name); errResp != nil {
		return errResp, nil
	}
	// Resolve "newest" server-side so callers that omit backup_name still
	// hit the same code path as the HTTP handler, and the response can
	// report exactly which backup was consumed.
	if backupName == "" {
		list, err := serviceops.ListTuningBackups(name)
		if err != nil {
			return toolErr("listing backups: " + err.Error()), nil
		}
		if len(list) == 0 {
			return toolErr("no backup available for " + name), nil
		}
		backupName = list[0].Name
	}
	res, err := serviceops.RestoreTuningFromBackup(name, backupName)
	if err != nil {
		msg := err.Error()
		if res.RolledBack {
			msg = "restore reverted (prior config restored): " + msg
		}
		return toolErr(msg), nil
	}
	return toolOK(fmt.Sprintf("Restored %q from %s. Service restarted and ready.", name, backupName)), nil
}

func execServiceConfigReset(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if _, _, errResp := resolveTunableService(name); errResp != nil {
		return errResp, nil
	}
	res, err := serviceops.ResetTuningOverride(name)
	if err != nil {
		msg := err.Error()
		if res.RolledBack {
			msg = "reset reverted (prior config restored): " + msg
		}
		return toolErr(msg), nil
	}
	out := fmt.Sprintf("Reset %q to the bundled template; service restarted.", name)
	if res.AutoBackupName != "" {
		out += " Prior config staged as " + res.AutoBackupName + " (use action=restore to recover)."
	}
	return toolOK(out), nil
}

type presetVersionEntry struct {
	Tag       string `json:"tag"`
	Label     string `json:"label,omitempty"`
	Image     string `json:"image"`
	Installed bool   `json:"installed"`
}

// presetEntry is the preset as an assistant sees it. Category, Icon and AdminFor
// are what a preset declares about itself for discovery: AdminFor names the
// services this preset's UI administers, which is not DependsOn (phpMyAdmin
// starts after mysql but administers mariadb too).
type presetEntry struct {
	Name           string               `json:"name"`
	Label          string               `json:"label,omitempty"`
	Description    string               `json:"description,omitempty"`
	Image          string               `json:"image,omitempty"`
	Category       string               `json:"category,omitempty"`
	Icon           string               `json:"icon,omitempty"`
	Dashboard      string               `json:"dashboard,omitempty"`
	AdminFor       []string             `json:"admin_for,omitempty"`
	SuggestFor     []string             `json:"suggest_for,omitempty"`
	DependsOn      []string             `json:"depends_on,omitempty"`
	Installed      bool                 `json:"installed"`
	DefaultVersion string               `json:"default_version,omitempty"`
	Versions       []presetVersionEntry `json:"versions,omitempty"`
}

func newPresetEntry(p config.PresetMeta) presetEntry {
	return presetEntry{
		Name:           p.Name,
		Label:          p.Label,
		Description:    p.Description,
		Image:          p.Image,
		Category:       p.Category,
		Icon:           p.Icon,
		Dashboard:      p.Dashboard,
		AdminFor:       p.AdminFor,
		SuggestFor:     p.SuggestFor,
		DependsOn:      p.DependsOn,
		DefaultVersion: p.DefaultVersion,
	}
}

func execServicePresetList(_ map[string]any) (any, *rpcError) {
	presets, err := config.ListPresets()
	if err != nil {
		return toolErr("listing presets: " + err.Error()), nil
	}
	out := make([]presetEntry, 0, len(presets))
	for _, p := range presets {
		e := newPresetEntry(p)
		if len(p.Versions) == 0 {
			if serviceops.ServiceInstalled(p.Name) {
				e.Installed = true
			}
		} else {
			anyInstalled := false
			for _, v := range p.Versions {
				vi := presetVersionEntry{
					Tag:       v.Tag,
					Label:     v.Label,
					Image:     v.Image,
					Installed: serviceops.ServiceInstalled(config.PresetVersionServiceName(p.Name, v)),
				}
				if vi.Installed {
					anyInstalled = true
				}
				e.Versions = append(e.Versions, vi)
			}
			e.Installed = anyInstalled
		}
		out = append(out, e)
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return toolErr("encoding presets: " + err.Error()), nil
	}
	return toolOK(string(data)), nil
}

func execServicePresetSearch(args map[string]any) (any, *rpcError) {
	results, err := store.NewServiceClient().SearchServices(strArg(args, "name"))
	if err != nil {
		return toolErr("searching the service store: " + err.Error()), nil
	}
	type entry struct {
		Name        string   `json:"name"`
		Description string   `json:"description,omitempty"`
		Family      string   `json:"family,omitempty"`
		Dashboard   string   `json:"dashboard,omitempty"`
		DependsOn   []string `json:"depends_on,omitempty"`
		Installed   bool     `json:"installed"`
		Local       bool     `json:"local"`
	}
	out := make([]entry, 0, len(results))
	for _, e := range results {
		out = append(out, entry{
			Name:        e.Name,
			Description: e.Description,
			Family:      e.Family,
			Dashboard:   e.Dashboard,
			DependsOn:   e.DependsOn,
			Installed:   serviceops.ServiceInstalled(e.Name),
			Local:       config.PresetExists(e.Name),
		})
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return toolErr("encoding search results: " + err.Error()), nil
	}
	return toolOK(string(data)), nil
}

func execServicePresetInstall(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	version := strArg(args, "version")
	pending, _ := serviceops.PresetDownload(name, version)
	if gate := downloadGate(args, pending, "Installing the "+name+" preset"); gate != nil {
		return gate, nil
	}
	svc, err := serviceops.InstallPresetByName(name, version)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	msg := fmt.Sprintf("Installed preset %q. Start it with service_start(name: %q).", svc.Name, svc.Name)
	if svc.Dashboard != "" {
		msg += " Dashboard: " + svc.Dashboard
	}
	if len(svc.DependsOn) > 0 {
		msg += " Dependencies (auto-started on start): " + strings.Join(serviceops.DependencyDisplayNames(svc.DependsOn), ", ")
	}
	return toolOK(msg), nil
}

func execServiceCheckUpdates(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	var names []string
	if name != "" {
		names = []string{name}
	} else {
		for _, s := range knownServices() {
			unit := "lerd-" + s
			if status, _ := podman.UnitStatus(unit); status == "active" {
				names = append(names, s)
			}
		}
	}
	results := make([]map[string]any, 0, len(names))
	for _, n := range names {
		avail, err := serviceops.CheckUpdateAvailable(n)
		if err != nil || avail == nil {
			continue
		}
		entry := map[string]any{
			"service":       n,
			"current_image": avail.CurrentImage,
			"current_tag":   avail.CurrentTag,
			"strategy":      avail.Strategy,
			"available":     avail.Available,
		}
		if avail.LatestTag != "" {
			entry["latest_tag"] = avail.LatestTag
		}
		if avail.UpgradeTag != "" {
			entry["upgrade_tag"] = avail.UpgradeTag
		}
		results = append(results, entry)
	}
	return toolJSON(map[string]any{"services": results}), nil
}

func execServiceUpdate(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	tag := strArg(args, "tag")
	targetImage := ""
	if tag != "" {
		avail, err := serviceops.CheckUpdateAvailable(name)
		if err != nil || avail == nil || avail.CurrentImage == "" {
			return toolErr("could not resolve current image for " + name), nil
		}
		targetImage = serviceops.RetagImage(avail.CurrentImage, tag)
	}
	pending, _ := serviceops.ActionDownload(name, "update", tag)
	if gate := downloadGate(args, pending, "Updating "+name); gate != nil {
		return gate, nil
	}
	var lastImage string
	emit := func(ev serviceops.PhaseEvent) {
		if ev.Image != "" {
			lastImage = ev.Image
		}
	}
	if err := serviceops.UpdateServiceStreaming(name, targetImage, emit); err != nil {
		return toolErr(err.Error()), nil
	}
	if lastImage == "" {
		return toolOK("already up to date"), nil
	}
	return toolOK("Updated " + name + " to " + lastImage), nil
}

func execServiceMigrate(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	tag := strArg(args, "tag")
	if name == "" || tag == "" {
		return toolErr("name and tag are required"), nil
	}
	avail, err := serviceops.CheckUpdateAvailable(name)
	if err != nil || avail.CurrentImage == "" {
		return toolErr("could not resolve current image for " + name), nil
	}
	target, err := serviceops.ResolveMigrateTarget(name, avail.CurrentImage, tag)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if gate := downloadGate(args, podman.DescribeDownload(target), "Migrating "+name+" to "+tag); gate != nil {
		return gate, nil
	}
	var lastImage string
	emit := func(ev serviceops.PhaseEvent) {
		if ev.Image != "" {
			lastImage = ev.Image
		}
	}
	if err := serviceops.MigrateService(name, target, emit); err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK("Migrated " + name + " to " + lastImage + ". Backup preserved in ~/.local/share/lerd/backups."), nil
}

func execServiceRollback(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	pending, _ := serviceops.ActionDownload(name, "rollback", "")
	if gate := downloadGate(args, pending, "Rolling "+name+" back"); gate != nil {
		return gate, nil
	}
	var lastImage string
	emit := func(ev serviceops.PhaseEvent) {
		if ev.Image != "" {
			lastImage = ev.Image
		}
	}
	if err := serviceops.RollbackService(name, emit); err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK("Rolled back " + name + " to " + lastImage), nil
}

func execServiceExpose(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	port := strArg(args, "port")
	if name == "" {
		return toolErr("name is required"), nil
	}
	if port == "" {
		return toolErr("port is required"), nil
	}
	if boolArg(args, "remove") {
		if err := serviceops.RemoveExtraPort(name, port); err != nil {
			return toolErr(err.Error()), nil
		}
		return toolOK(fmt.Sprintf("Port %s removed from %s.", port, name)), nil
	}
	if err := serviceops.AddExtraPort(name, port); err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Port %s added to %s.", port, name)), nil
}

func execServiceEnv(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}

	// Check built-in (default-preset) services first.
	if pairs := builtinServiceEnv(name); pairs != nil {
		vars := make(map[string]string, len(pairs))
		for _, kv := range pairs {
			k, v, _ := strings.Cut(kv, "=")
			vars[k] = v
		}
		return toolJSON(map[string]any{"service": name, "vars": vars}), nil
	}

	// Fall back to custom service env_vars.
	svc, err := config.LoadCustomService(name)
	if err != nil {
		return toolErr(fmt.Sprintf("unknown service %q — not a built-in and no custom service registered with that name", name)), nil
	}
	vars := make(map[string]string, len(svc.EnvVars))
	for _, kv := range svc.EnvVars {
		k, v, _ := strings.Cut(kv, "=")
		vars[k] = v
	}
	return toolJSON(map[string]any{"service": name, "vars": vars}), nil
}

func execEnvSetup(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}

	self, err := os.Executable()
	if err != nil {
		return toolErr("could not resolve lerd executable: " + err.Error()), nil
	}

	var out bytes.Buffer
	cmd := exec.Command(self, "env", "--verbose")
	cmd.Dir = projectPath
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return toolErr(fmt.Sprintf("env setup failed (%v):\n%s", err, stripANSI(out.String()))), nil
	}
	return toolOK(stripANSI(strings.TrimSpace(out.String()))), nil
}

// execEnvOverride scaffolds/seeds the personal .env.lerd_override file by
// shelling out to `lerd env:override` (same path as the CLI), then returns the
// resulting file contents so the agent can see the current overrides.
func execEnvOverride(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}

	self, err := os.Executable()
	if err != nil {
		return toolErr("could not resolve lerd executable: " + err.Error()), nil
	}

	cmdArgs := append([]string{"env:override"}, strSliceArg(args, "set")...)
	var out bytes.Buffer
	cmd := exec.Command(self, cmdArgs...)
	cmd.Dir = projectPath
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return toolErr(fmt.Sprintf("env:override failed (%v):\n%s", err, stripANSI(out.String()))), nil
	}

	body, _ := os.ReadFile(filepath.Join(projectPath, ".env.lerd_override"))
	msg := stripANSI(strings.TrimSpace(out.String()))
	if len(body) > 0 {
		msg += "\n\n--- .env.lerd_override ---\n" + strings.TrimSpace(string(body))
	}
	return toolOK(msg), nil
}

// execDbSet sets the database for a Laravel project: persists the choice to
// .lerd.yaml (replacing any existing sqlite/mysql/postgres entry) and re-runs
// `lerd env` so the .env file is rewritten and any required service is started
// + database created (or, for sqlite, the database file is touched).
func execDbSet(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	choice := strings.ToLower(strings.TrimSpace(strArg(args, "database")))
	if choice == "" {
		return toolErr("database is required — pass sqlite, a built-in (mysql/postgres), or an installed family alternate (e.g. mariadb, postgres-pgvector, mysql-5-7)"), nil
	}
	if !config.IsDBServiceName(choice) {
		return toolErr(fmt.Sprintf("invalid database %q — must be sqlite or a service in the mysql/mariadb/postgres/mongo families (install the preset with `lerd service preset %s` first if needed)", choice, choice)), nil
	}

	// Check existing DB for the summary message.
	previous := ""
	if proj, _ := config.LoadProjectConfig(projectPath); proj != nil {
		for _, svc := range proj.Services {
			if config.IsDBServiceName(svc.Name) {
				previous = svc.Name
				break
			}
		}
	}
	if err := config.ReplaceProjectDBService(projectPath, choice); err != nil {
		return toolErr("saving .lerd.yaml: " + err.Error()), nil
	}

	// Re-exec `lerd env` so the choice is applied to .env immediately. We
	// shell out to the same binary so the existing service-loop, sqlite file
	// creation, and database provisioning logic all run unchanged.
	self, err := os.Executable()
	if err != nil {
		return toolErr("could not resolve lerd executable: " + err.Error()), nil
	}
	var out bytes.Buffer
	cmd := exec.Command(self, "env", "--verbose")
	cmd.Dir = projectPath
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return toolErr(fmt.Sprintf("db_set saved .lerd.yaml but lerd env failed (%v):\n%s", err, out.String())), nil
	}

	summary := fmt.Sprintf("Database set to %s", choice)
	if previous != "" && previous != choice {
		summary = fmt.Sprintf("Database changed from %s to %s", previous, choice)
	}
	return toolOK(summary + "\n\n" + strings.TrimSpace(out.String())), nil
}

func execDbMove(args map[string]any) (any, *rpcError) {
	from := strings.TrimSpace(strArg(args, "from"))
	to := strings.TrimSpace(strArg(args, "to"))
	if from == "" || to == "" {
		return toolErr("from and to are required (e.g. from=postgres, to=postgres-18)"), nil
	}
	sites := strSliceArg(args, "sites")
	all := boolArg(args, "all")
	if !all && len(sites) == 0 {
		return toolErr("pass sites (a list of site names) or all=true"), nil
	}

	// Re-exec the CLI so the move runs through the same code path as
	// `lerd db:move`. --force skips the prompt; output is captured rather than
	// written to the MCP stdio channel.
	self, err := os.Executable()
	if err != nil {
		return toolErr("could not resolve lerd executable: " + err.Error()), nil
	}
	cmdArgs := []string{"db:move", "--from", from, "--to", to, "--force"}
	if all {
		cmdArgs = append(cmdArgs, "--all")
	}
	for _, s := range sites {
		cmdArgs = append(cmdArgs, "--site", s)
	}
	var out bytes.Buffer
	cmd := exec.Command(self, cmdArgs...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return toolErr(fmt.Sprintf("db_move failed (%v):\n%s", err, strings.TrimSpace(out.String()))), nil
	}
	return toolOK(strings.TrimSpace(out.String())), nil
}

func execEnvCheck(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}

	examplePath := filepath.Join(projectPath, ".env.example")
	if _, err := os.Stat(examplePath); os.IsNotExist(err) {
		return toolErr("no .env.example found in " + projectPath), nil
	}

	exampleKeys, err := envfile.ReadKeys(examplePath)
	if err != nil {
		return toolErr("reading .env.example: " + err.Error()), nil
	}
	exampleSet := make(map[string]bool, len(exampleKeys))
	for _, k := range exampleKeys {
		exampleSet[k] = true
	}

	// Find all .env* files (excluding .env.example).
	entries, err := os.ReadDir(projectPath)
	if err != nil {
		return toolErr("reading directory: " + err.Error()), nil
	}
	type fileInfo struct {
		name   string
		keySet map[string]bool
		keys   []string
	}
	var files []fileInfo
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, ".env") || e.IsDir() || name == ".env.example" {
			continue
		}
		keys, err := envfile.ReadKeys(filepath.Join(projectPath, name))
		if err != nil {
			continue
		}
		set := make(map[string]bool, len(keys))
		for _, k := range keys {
			set[k] = true
		}
		files = append(files, fileInfo{name: name, keySet: set, keys: keys})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })

	if len(files) == 0 {
		return toolErr("no .env files found — run env_setup first"), nil
	}

	// Build per-key status across all files.
	type keyStatus struct {
		Key     string          `json:"key"`
		Example bool            `json:"in_example"`
		Files   map[string]bool `json:"files"`
	}

	// Collect keys with at least one mismatch.
	mismatched := make(map[string]bool)
	for _, k := range exampleKeys {
		for _, f := range files {
			if !f.keySet[k] {
				mismatched[k] = true
				break
			}
		}
	}
	for _, f := range files {
		for _, k := range f.keys {
			if !exampleSet[k] {
				mismatched[k] = true
			}
		}
	}

	var keys []keyStatus
	sortedKeys := make([]string, 0, len(mismatched))
	for k := range mismatched {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	for _, k := range sortedKeys {
		fs := make(map[string]bool, len(files))
		for _, f := range files {
			fs[f.name] = f.keySet[k]
		}
		keys = append(keys, keyStatus{Key: k, Example: exampleSet[k], Files: fs})
	}

	type result struct {
		InSync bool        `json:"in_sync"`
		Keys   []keyStatus `json:"keys,omitempty"`
		Count  int         `json:"out_of_sync_count"`
	}
	r := result{
		InSync: len(keys) == 0,
		Keys:   keys,
		Count:  len(keys),
	}

	data, _ := json.MarshalIndent(r, "", "  ")
	return toolOK(string(data)), nil
}

// execSiteLink registers a project as a site by delegating to `lerd link`, so
// an assistant gets exactly what the CLI does: name and domain resolution, the
// framework and PHP detection, every serving mode, and the services a framework
// requires. Running it as a subprocess with no terminal is also what refuses a
// repository's dev command rather than approving it on the user's behalf.
func execSiteLink(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	if info, err := os.Stat(projectPath); err != nil || !info.IsDir() {
		return toolErr("not a directory: " + projectPath), nil
	}

	// Strip styling: a subcommand that renders with lipgloss rather than the
	// feedback layer colours its output even into a pipe, and escape codes are
	// noise in a tool result.
	out, err := runIn(projectPath, lerdSelf(), siteLinkArgs(strArg(args, "name"))...)
	out = strings.TrimSpace(stripANSI(out))
	if err != nil {
		if out == "" {
			out = err.Error()
		}
		return toolErr(out), nil
	}
	return toolOK(out), nil
}

// siteLinkArgs builds the `lerd link` invocation. A requested name is passed as
// the positional, which makes it the site's primary domain. Without one the
// positional is omitted, so a project's committed .lerd.yaml domains are
// honoured verbatim rather than having a directory-derived name prepended.
func siteLinkArgs(name string) []string {
	if name == "" {
		return []string{"link"}
	}
	return []string{"link", name}
}

func execSiteUnlink(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}

	site, err := config.FindSiteByPath(projectPath)
	if err != nil {
		return toolErr(fmt.Sprintf("no site registered for %s", projectPath)), nil
	}

	cfg, _ := config.LoadGlobal()
	var parkedDirs []string
	if cfg != nil {
		parkedDirs = cfg.ParkedDirectories
	}

	if err := siteops.UnlinkSiteCore(site, parkedDirs); err != nil {
		return toolErr("unlinking site: " + err.Error()), nil
	}

	return toolOK(fmt.Sprintf("Unlinked %s (%s)", site.Name, strings.Join(site.Domains, ", "))), nil
}

func execSiteDomainAdd(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	domainName := strArg(args, "domain")
	if domainName == "" {
		return toolErr("domain is required"), nil
	}

	site, err := config.FindSiteByPath(projectPath)
	if err != nil {
		return toolErr(fmt.Sprintf("no site registered for %s", projectPath)), nil
	}

	cfg, err := config.LoadGlobal()
	if err != nil {
		return toolErr("loading config: " + err.Error()), nil
	}

	fullDomain := strings.ToLower(domainName) + "." + cfg.DNS.TLD

	if site.HasDomain(fullDomain) {
		return toolErr(fmt.Sprintf("site %q already has domain %q", site.Name, fullDomain)), nil
	}
	if existing, err := config.IsDomainUsed(fullDomain); err == nil && existing != nil {
		return toolErr(fmt.Sprintf("domain %q is already used by site %q", fullDomain, existing.Name)), nil
	}

	oldPrimary := site.PrimaryDomain()
	site.Domains = append(site.Domains, fullDomain)

	if err := config.AddSite(*site); err != nil {
		return toolErr("updating site: " + err.Error()), nil
	}

	_ = config.SyncProjectDomains(site.Path, site.Domains, cfg.DNS.TLD)

	// Worktrees and group secondaries too: their URLs hang off the primary.
	if _, err := grouping.ApplyDomainChange(site, oldPrimary); err != nil {
		return toolErr("regenerating vhost: " + err.Error()), nil
	}

	return toolOK(fmt.Sprintf("Added domain %s to site %s", fullDomain, site.Name)), nil
}

func execSiteDomainRemove(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	domainName := strArg(args, "domain")
	if domainName == "" {
		return toolErr("domain is required"), nil
	}

	site, err := config.FindSiteByPath(projectPath)
	if err != nil {
		return toolErr(fmt.Sprintf("no site registered for %s", projectPath)), nil
	}

	cfg, err := config.LoadGlobal()
	if err != nil {
		return toolErr("loading config: " + err.Error()), nil
	}

	fullDomain := strings.ToLower(domainName) + "." + cfg.DNS.TLD

	if !site.HasDomain(fullDomain) {
		return toolErr(fmt.Sprintf("site %q does not have domain %q", site.Name, fullDomain)), nil
	}
	if len(site.Domains) <= 1 {
		return toolErr(fmt.Sprintf("cannot remove the last domain from site %q", site.Name)), nil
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
		return toolErr("updating site: " + err.Error()), nil
	}

	_ = config.ReplaceProjectDomain(site.Path, site.Domains, fullDomain, cfg.DNS.TLD)

	// Worktrees and group secondaries too: their URLs hang off the primary.
	if _, err := grouping.ApplyDomainChange(site, oldPrimary); err != nil {
		return toolErr("regenerating vhost: " + err.Error()), nil
	}

	return toolOK(fmt.Sprintf("Removed domain %s from site %s", fullDomain, site.Name)), nil
}

func execSecure(args map[string]any) (any, *rpcError) {
	return execToggleSecure(args, true)
}

func execUnsecure(args map[string]any) (any, *rpcError) {
	return execToggleSecure(args, false)
}

// execRenew force-reissues a secured site's certificate through
// siteops.RenewCert, the same path `lerd secure --renew` uses, so the manual
// reset-the-clock behaviour is identical across MCP and CLI.
func execRenew(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr(fmt.Sprintf("site %q not found", siteName)), nil
	}
	if err := siteops.RenewCert(site); err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Renewed certificate: https://%s", site.PrimaryDomain())), nil
}

// execToggleSecure is the MCP entry-point shared by site_secure / site_unsecure.
// It funnels through siteops.SetSecured, the single source of truth shared
// with CLI and UI. All post-toggle work (Stripe restart, LAN share refresh)
// lives inside SetSecured so MCP, CLI, and UI all do exactly the same thing.
func execToggleSecure(args map[string]any, secured bool) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr(fmt.Sprintf("site %q not found", siteName)), nil
	}
	if err := siteops.SetSecured(site, secured); err != nil {
		return toolErr(err.Error()), nil
	}
	scheme := "http"
	state := "Unsecured"
	if secured {
		scheme = "https"
		state = "Secured"
	}
	return toolOK(fmt.Sprintf("%s: %s://%s", state, scheme, site.PrimaryDomain())), nil
}

func execXdebugToggle(args map[string]any, enable bool) (any, *rpcError) {
	version := strArg(args, "version")
	if version == "" {
		cfg, err := config.LoadGlobal()
		if err != nil {
			return toolErr("loading config: " + err.Error()), nil
		}
		version = cfg.PHP.DefaultVersion
	}

	applyMode := ""
	if enable {
		applyMode = strArg(args, "mode")
		if applyMode == "" {
			applyMode = "debug"
		}
	}

	res, err := xdebugops.Apply(version, applyMode)
	if err != nil {
		return toolErr(err.Error()), nil
	}

	if res.NoChange {
		if res.Enabled {
			return toolOK(fmt.Sprintf("Xdebug is already enabled (mode=%s) for PHP %s", res.Mode, version)), nil
		}
		return toolOK(fmt.Sprintf("Xdebug is already disabled for PHP %s", version)), nil
	}

	summary := fmt.Sprintf("Xdebug disabled for PHP %s", version)
	if res.Enabled {
		summary = fmt.Sprintf("Xdebug enabled for PHP %s (mode=%s, port 9003, host.containers.internal)", version, res.Mode)
	}
	if res.RestartErr != nil {
		unit := xdebugops.FPMUnit(version)
		return toolOK(fmt.Sprintf("%s\n[WARN] FPM restart failed: %v\nRun: systemctl --user restart %s", summary, res.RestartErr, unit)), nil
	}
	return toolOK(summary), nil
}

func execXdebugStatus() (any, *rpcError) {
	versions, err := phpDet.ListInstalled()
	if err != nil {
		return toolErr("listing PHP versions: " + err.Error()), nil
	}
	if len(versions) == 0 {
		return toolOK("No PHP versions installed."), nil
	}

	cfg, err := config.LoadGlobal()
	if err != nil {
		return toolErr("loading config: " + err.Error()), nil
	}

	type entry struct {
		Version string `json:"version"`
		Enabled bool   `json:"enabled"`
		Mode    string `json:"mode,omitempty"`
	}
	result := make([]entry, 0, len(versions))
	for _, v := range versions {
		mode := cfg.GetXdebugMode(v)
		result = append(result, entry{Version: v, Enabled: mode != "", Mode: mode})
	}
	data, _ := json.MarshalIndent(result, "", "  ")
	return toolOK(string(data)), nil
}

func execDBExport(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}

	env, err := readDBEnv(projectPath)
	if err != nil {
		return toolErr(err.Error()), nil
	}

	if db := strArg(args, "database"); db != "" {
		env.database = db
	}

	svc := mcpDBService(env)
	output := strArg(args, "output")
	if output == "" {
		output = filepath.Join(projectPath, serviceops.ExportFilename(svc, env.database))
	}

	f, err := os.Create(output)
	if err != nil {
		return toolErr(fmt.Sprintf("creating %s: %v", output, err)), nil
	}
	defer f.Close()

	if err := serviceops.ExportDatabase(svc, env.database, f); err != nil {
		_ = os.Remove(output)
		return toolErr(fmt.Sprintf("export failed: %v", err)), nil
	}
	return toolOK(fmt.Sprintf("Exported %s (%s) to %s", env.database, svc, output)), nil
}

type mcpDBEnv struct {
	// service is set when the project chose an external server, whose host names
	// no lerd service.
	service    string
	connection string
	host       string
	database   string
	username   string
	password   string
}

// mcpDBService resolves which installed engine a project's .env points at: a
// lerd-<service> DB_HOST names the exact instance (including alternates like
// mysql-5-7), with the connection's canonical family service as the fallback.
func mcpDBService(env *mcpDBEnv) string {
	if env != nil {
		if env.service != "" {
			return env.service
		}
		if s := strings.TrimPrefix(env.host, "lerd-"); s != env.host && s != "" {
			return s
		}
		switch strings.ToLower(env.connection) {
		case "pgsql", "postgres", "postgresql":
			return "postgres"
		}
	}
	return "mysql"
}

func readDBEnv(projectPath string) (*mcpDBEnv, error) {
	envPath := filepath.Join(projectPath, ".env")
	data, err := os.ReadFile(envPath)
	if err != nil {
		return nil, fmt.Errorf("no .env found in %s", projectPath)
	}
	vals := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		vals[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	conn := vals["DB_CONNECTION"]
	if conn == "" {
		return nil, fmt.Errorf("DB_CONNECTION not set in .env")
	}
	service := ""
	if svc := config.ExternalDBServiceFor(projectPath); svc != nil {
		service = svc.Name
	} else if err := refuseExternalDB(projectPath, conn); err != nil {
		return nil, err
	}
	return &mcpDBEnv{
		service:    service,
		connection: conn,
		host:       vals["DB_HOST"],
		database:   vals["DB_DATABASE"],
		username:   vals["DB_USERNAME"],
		password:   vals["DB_PASSWORD"],
	}, nil
}

// ---- Framework management tools ----

func execFrameworkList() (any, *rpcError) {
	frameworks := config.ListFrameworks()
	type checkInfo struct {
		File     string `json:"file,omitempty"`
		Composer string `json:"composer,omitempty"`
	}
	type workerInfo struct {
		Label   string     `json:"label,omitempty"`
		Command string     `json:"command"`
		Restart string     `json:"restart,omitempty"`
		Check   *checkInfo `json:"check,omitempty"`
	}
	type setupInfo struct {
		Label   string     `json:"label"`
		Command string     `json:"command"`
		Default bool       `json:"default,omitempty"`
		Check   *checkInfo `json:"check,omitempty"`
	}
	type logSourceInfo struct {
		Path   string `json:"path"`
		Format string `json:"format,omitempty"`
	}
	type frameworkInfo struct {
		Name      string                `json:"name"`
		Label     string                `json:"label"`
		PublicDir string                `json:"public_dir"`
		EnvFile   string                `json:"env_file"`
		EnvFormat string                `json:"env_format"`
		BuiltIn   bool                  `json:"built_in"`
		Workers   map[string]workerInfo `json:"workers,omitempty"`
		Setup     []setupInfo           `json:"setup,omitempty"`
		Logs      []logSourceInfo       `json:"logs,omitempty"`
	}
	var result []frameworkInfo
	for _, fw := range frameworks {
		// For laravel, use the merged definition (includes user-defined workers)
		merged := fw
		if fw.Name == "laravel" {
			if m, ok := config.GetFramework("laravel"); ok {
				merged = m
			}
		}
		ef := merged.Env.File
		if ef == "" {
			ef = ".env"
		}
		efmt := merged.Env.Format
		if efmt == "" {
			efmt = "dotenv"
		}
		var workers map[string]workerInfo
		if len(merged.Workers) > 0 {
			workers = make(map[string]workerInfo, len(merged.Workers))
			for n, w := range merged.Workers {
				wi := workerInfo{Label: w.Label, Command: w.Command, Restart: w.Restart}
				if w.Check != nil {
					wi.Check = &checkInfo{File: w.Check.File, Composer: w.Check.Composer}
				}
				workers[n] = wi
			}
		}
		var setup []setupInfo
		for _, sc := range merged.Setup {
			si := setupInfo{Label: sc.Label, Command: sc.Command, Default: sc.Default}
			if sc.Check != nil {
				si.Check = &checkInfo{File: sc.Check.File, Composer: sc.Check.Composer}
			}
			setup = append(setup, si)
		}
		var logSources []logSourceInfo
		for _, ls := range merged.Logs {
			logSources = append(logSources, logSourceInfo{Path: ls.Path, Format: ls.Format})
		}
		result = append(result, frameworkInfo{
			Name:      merged.Name,
			Label:     merged.Label,
			PublicDir: merged.PublicDir,
			EnvFile:   ef,
			EnvFormat: efmt,
			BuiltIn:   merged.Name == "laravel",
			Workers:   workers,
			Setup:     setup,
			Logs:      logSources,
		})
	}
	if result == nil {
		result = []frameworkInfo{}
	}
	data, _ := json.MarshalIndent(result, "", "  ")
	return toolOK(string(data)), nil
}

// frameworkAddIsAuthoring reports whether the request carries any field that
// only makes sense when defining a framework by hand, which is what separates
// authoring from a plain store install of a published name.
func frameworkAddIsAuthoring(args map[string]any) bool {
	for _, k := range []string{"workers", "setup", "logs", "detect_files", "detect_packages"} {
		if v, ok := args[k]; ok && v != nil {
			return true
		}
	}
	for _, k := range []string{"label", "public_dir", "env_file", "env_format", "env_fallback_file", "env_fallback_format"} {
		if strArg(args, k) != "" {
			return true
		}
	}
	return false
}

// frameworkAddFromStore installs a published definition, resolving the version
// from the active site when there is one and otherwise the latest. A name the
// store does not publish points back at search and at authoring by hand.
func frameworkAddFromStore(name, version string) (any, *rpcError) {
	client := store.NewClient()
	idx, err := client.FetchIndex()
	if err != nil {
		return toolErr(fmt.Sprintf("fetching store index: %v", err)), nil
	}
	var entry *store.IndexEntry
	for i := range idx.Frameworks {
		if idx.Frameworks[i].Name == name {
			entry = &idx.Frameworks[i]
			break
		}
	}
	if entry == nil {
		return toolErr(fmt.Sprintf("framework %q is not in the store — use framework_search to see published names, or provide public_dir and detection fields to author one by hand", name)), nil
	}

	if version == "" {
		if defaultSitePath != "" {
			version = store.ResolveVersion(defaultSitePath, entry.Detect, entry.Versions, entry.Latest)
		} else {
			version = entry.Latest
		}
	}
	remote, err := client.FetchFramework(name, version)
	if err != nil {
		return toolErr(fmt.Sprintf("fetching framework: %v", err)), nil
	}
	if err := config.SaveStoreFramework(remote); err != nil {
		return toolErr(fmt.Sprintf("saving framework: %v", err)), nil
	}
	config.RemoveUserFramework(name)

	installed := remote.Version
	if installed == "" {
		installed = version
	}
	return toolOK(fmt.Sprintf("Installed %s@%s (%s) from the store. Use site_link to register a project using this framework.", remote.Name, installed, remote.Label)), nil
}

func execFrameworkAdd(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}

	// A bare name with no authoring fields is a request to install a published
	// definition, not to hand-author a hollow stub that would shadow the store's.
	if !frameworkAddIsAuthoring(args) {
		return frameworkAddFromStore(name, strArg(args, "version"))
	}

	// Parse workers map if provided
	var workers map[string]config.FrameworkWorker
	if raw, ok := args["workers"]; ok {
		if wmap, ok := raw.(map[string]any); ok {
			workers = make(map[string]config.FrameworkWorker, len(wmap))
			for wname, wval := range wmap {
				if wobj, ok := wval.(map[string]any); ok {
					label, _ := wobj["label"].(string)
					command, _ := wobj["command"].(string)
					restart, _ := wobj["restart"].(string)
					w := config.FrameworkWorker{Label: label, Command: command, Restart: restart}
					if chk, ok := wobj["check"].(map[string]any); ok {
						rule := &config.FrameworkRule{}
						rule.File, _ = chk["file"].(string)
						rule.Composer, _ = chk["composer"].(string)
						if rule.File != "" || rule.Composer != "" {
							w.Check = rule
						}
					}
					workers[wname] = w
				}
			}
		}
	}

	// Parse setup commands if provided
	var setup []config.FrameworkSetupCmd
	if raw, ok := args["setup"]; ok {
		if arr, ok := raw.([]any); ok {
			for _, item := range arr {
				if obj, ok := item.(map[string]any); ok {
					label, _ := obj["label"].(string)
					command, _ := obj["command"].(string)
					dflt, _ := obj["default"].(bool)
					if label != "" && command != "" {
						sc := config.FrameworkSetupCmd{Label: label, Command: command, Default: dflt}
						if chk, ok := obj["check"].(map[string]any); ok {
							rule := &config.FrameworkRule{}
							rule.File, _ = chk["file"].(string)
							rule.Composer, _ = chk["composer"].(string)
							if rule.File != "" || rule.Composer != "" {
								sc.Check = rule
							}
						}
						setup = append(setup, sc)
					}
				}
			}
		}
	}

	// Parse logs sources if provided
	var logs []config.FrameworkLogSource
	if raw, ok := args["logs"]; ok {
		if arr, ok := raw.([]any); ok {
			for _, item := range arr {
				if obj, ok := item.(map[string]any); ok {
					path, _ := obj["path"].(string)
					format, _ := obj["format"].(string)
					if path != "" {
						logs = append(logs, config.FrameworkLogSource{Path: path, Format: format})
					}
				}
			}
		}
	}

	if name == "laravel" {
		// For Laravel, only persist custom workers, setup, and logs (built-in handles everything else)
		if len(workers) == 0 && len(setup) == 0 && len(logs) == 0 {
			return toolErr("workers, setup, or logs is required when customising laravel"), nil
		}
		fw := &config.Framework{Name: "laravel", Workers: workers, Setup: setup, Logs: logs}
		if err := config.SaveFramework(fw); err != nil {
			return toolErr(fmt.Sprintf("saving framework: %v", err)), nil
		}
		var parts []string
		if len(workers) > 0 {
			names := make([]string, 0, len(workers))
			for n := range workers {
				names = append(names, n)
			}
			parts = append(parts, "Workers: "+strings.Join(names, ", "))
		}
		if len(setup) > 0 {
			names := make([]string, 0, len(setup))
			for _, s := range setup {
				names = append(names, s.Label)
			}
			parts = append(parts, "Setup commands: "+strings.Join(names, ", "))
		}
		return toolOK(fmt.Sprintf("Laravel customisations saved: %s\nWorkers are merged with built-in queue/schedule/reverb. Setup commands replace built-in storage:link/migrate/db:seed.", strings.Join(parts, ". "))), nil
	}

	label := strArg(args, "label")
	if label == "" {
		label = name
	}

	fw := &config.Framework{
		Name:      name,
		Label:     label,
		PublicDir: strArg(args, "public_dir"),
		Composer:  "auto",
		NPM:       "auto",
		Workers:   workers,
		Setup:     setup,
		Logs:      logs,
	}
	if fw.PublicDir == "" {
		fw.PublicDir = "public"
	}

	// Detection rules
	if files, ok := args["detect_files"]; ok {
		if fileSlice, ok := files.([]any); ok {
			for _, f := range fileSlice {
				if s, ok := f.(string); ok {
					fw.Detect = append(fw.Detect, config.FrameworkRule{File: s})
				}
			}
		}
	}
	if pkgs, ok := args["detect_packages"]; ok {
		if pkgSlice, ok := pkgs.([]any); ok {
			for _, p := range pkgSlice {
				if s, ok := p.(string); ok {
					fw.Detect = append(fw.Detect, config.FrameworkRule{Composer: s})
				}
			}
		}
	}

	// Env config
	fw.Env = config.FrameworkEnvConf{
		File:           strArg(args, "env_file"),
		Format:         strArg(args, "env_format"),
		FallbackFile:   strArg(args, "env_fallback_file"),
		FallbackFormat: strArg(args, "env_fallback_format"),
	}
	if fw.Env.File == "" {
		fw.Env.File = ".env"
	}

	if err := config.SaveFramework(fw); err != nil {
		return toolErr(fmt.Sprintf("saving framework: %v", err)), nil
	}

	return toolOK(fmt.Sprintf("Framework %q saved. Use site_link to register a project using this framework.", name)), nil
}

// resolveWorkerCwd picks the cwd to shell `lerd worker` into: site.Path for
// parent, worktree path when branch is set. The CLI's workerNames helper
// keys off cwd to pick parent vs per-worktree unit names.
func resolveWorkerCwd(site *config.Site, branch string) (string, map[string]any) {
	if branch == "" {
		return site.Path, nil
	}
	sanitized := gitpkg.SanitizeBranch(branch)
	wtPath := worktreePathFor(site, sanitized)
	if wtPath == "" {
		return "", toolErr(fmt.Sprintf("worktree branch %q not found on site %q", branch, site.Name))
	}
	return wtPath, nil
}

func execCommandsList(args map[string]any) (any, *rpcError) {
	_, site, errResp := requireSite(args)
	if errResp != nil {
		return errResp, nil
	}
	proj, _ := config.LoadProjectConfig(site.Path)
	var fw *config.Framework
	if site.Framework != "" {
		fw, _ = config.GetFrameworkForDir(site.Framework, site.Path)
	}
	cmds := sitetpl.ExpandCommands(config.ResolveCommands(fw, proj, site.Path), sitetpl.ForSite(site))
	if len(cmds) == 0 {
		return toolOK("(no commands defined for this site)"), nil
	}
	var b strings.Builder
	for _, c := range cmds {
		marker := " "
		if c.Confirm {
			marker = "*"
		}
		desc := c.Description
		if desc == "" {
			desc = c.Label
		}
		fmt.Fprintf(&b, "  %s %-30s  %s\n", marker, c.Name, desc)
	}
	b.WriteString("\n  * = asks for confirmation. Pass force: true to commands_run.\n")
	return toolOK(b.String()), nil
}

func execCommandsRun(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr("site not found: " + siteName), nil
	}
	proj, _ := config.LoadProjectConfig(site.Path)
	var fw *config.Framework
	if site.Framework != "" {
		fw, _ = config.GetFrameworkForDir(site.Framework, site.Path)
	}
	cmds := sitetpl.ExpandCommands(config.ResolveCommands(fw, proj, site.Path), sitetpl.ForSite(site))
	var target *config.FrameworkCommand
	for i := range cmds {
		if cmds[i].Name == name {
			target = &cmds[i]
			break
		}
	}
	if target == nil {
		return toolErr(fmt.Sprintf("command %q not found. Run commands_list(site: %q) to see available names", name, siteName)), nil
	}
	if target.Command == "" {
		return toolErr(fmt.Sprintf("command %q has no shell invocation", name)), nil
	}
	// A command from the project's untrusted .lerd.yaml runs on the host, so
	// require explicit consent (force: true) before running it; the approval is
	// remembered per site. Framework-provided commands are unaffected.
	if target.ProjectOrigin {
		allowed, disabled := config.HostCommandAllowed(siteName, target.Command)
		switch {
		case disabled:
			return toolErr(fmt.Sprintf("command %q is project-supplied and project host commands are disabled (host_commands.disabled)", name)), nil
		case !allowed:
			if force, _ := args["force"].(bool); !force {
				return toolErr(fmt.Sprintf("command %q comes from the project's .lerd.yaml and runs on your host. Re-run with force: true to approve it. Will execute: %s", name, target.Command)), nil
			}
			_ = config.ApproveSiteCommand(siteName, target.Command)
		}
	}
	if target.Confirm {
		force, _ := args["force"].(bool)
		if !force {
			return toolErr(fmt.Sprintf("command %q is destructive (confirm: true). Re-run with force: true to confirm. Will execute: %s", name, target.Command)), nil
		}
	}
	if target.Output == config.CommandOutputTerminal {
		return toolErr(fmt.Sprintf("command %q has output: terminal — only runnable from the dashboard or `lerd run`, not via MCP", name)), nil
	}
	cwd := site.Path
	if target.CWD != "" && target.CWD != "." {
		cwd = filepath.Join(site.Path, target.CWD)
	}
	cmd := exec.Command("sh", "-c", target.Command)
	cmd.Dir = cwd
	cmd.Env = hostCommandEnv()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	runErr := runCall(cmd, "")
	body := out.String()
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			return toolErr(fmt.Sprintf("exit %d:\n%s", ee.ExitCode(), body)), nil
		}
		return toolErr(fmt.Sprintf("run failed: %v\n%s", runErr, body)), nil
	}
	return toolOK(body), nil
}

func execCommandAdd(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr("site not found: " + siteName), nil
	}

	disabled := boolArg(args, "disabled")
	command := strArg(args, "command")
	if !disabled && command == "" {
		return toolErr("command is required (or set disabled: true to suppress a framework default)"), nil
	}

	cmd := config.FrameworkCommand{
		Name:        name,
		Label:       strArg(args, "label"),
		Command:     command,
		Description: strArg(args, "description"),
		Output:      strArg(args, "output"),
		Confirm:     boolArg(args, "confirm"),
		Icon:        strArg(args, "icon"),
		CWD:         strArg(args, "cwd"),
		Disabled:    disabled,
	}
	if checkFile, checkComposer := strArg(args, "check_file"), strArg(args, "check_composer"); checkFile != "" || checkComposer != "" {
		cmd.Check = &config.FrameworkRule{File: checkFile, Composer: checkComposer}
	}

	// Detect whether this name overwrites an existing project entry vs replacing
	// a framework default vs being net-new, to give the agent a useful response.
	proj, _ := config.LoadProjectConfig(site.Path)
	action := "added"
	for _, c := range proj.Commands {
		if c.Name == name {
			action = "updated"
			break
		}
	}

	if err := config.SetProjectCommand(site.Path, cmd); err != nil {
		return toolErr("saving .lerd.yaml: " + err.Error()), nil
	}
	hint := ""
	if disabled {
		hint = " (suppresses framework default)"
	}
	return toolOK(fmt.Sprintf("Command %q %s in .lerd.yaml%s. Run it via commands_run(site: %q, name: %q) or `lerd run %s`.", name, action, hint, siteName, name, name)), nil
}

func execCommandRemove(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr("site not found: " + siteName), nil
	}
	if err := config.RemoveProjectCommand(site.Path, name); err != nil {
		if _, ok := err.(*config.CommandNotFoundError); ok {
			return toolErr(fmt.Sprintf("command %q not found in .lerd.yaml for site %q", name, siteName)), nil
		}
		return toolErr("saving .lerd.yaml: " + err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Command %q removed from .lerd.yaml.", name)), nil
}

func execWorkerStart(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	workerName := strArg(args, "worker")
	if workerName == "" {
		return toolErr("worker is required"), nil
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr("site not found: " + siteName), nil
	}
	cwd, errResp := resolveWorkerCwd(site, strArg(args, "branch"))
	if errResp != nil {
		return errResp, nil
	}
	argv := []string{"worker", "start", workerName}
	if options := strSliceArg(args, "options"); len(options) > 0 {
		w, ok := siteWorkers(site, cwd)[workerName]
		if !ok {
			return toolErr(fmt.Sprintf("site %q has no worker named %q; worker(action: \"list\") reports the ones it has", siteName, workerName)), nil
		}
		flags, err := workerTuneArgs(w, workerName, options)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		// The generated `<worker>:start` is where the CLI renders one flag per
		// tune_command placeholder, so the tuning goes through that surface
		// rather than a second implementation of it.
		argv = append([]string{workerName + ":start"}, flags...)
	}
	out, err := runIn(cwd, lerdSelf(), argv...)
	if err != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = err.Error()
		}
		return toolErr(fmt.Sprintf("starting worker %q: %s", workerName, msg)), nil
	}
	return toolOK(out), nil
}

func execWorkerStop(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	workerName := strArg(args, "worker")
	if workerName == "" {
		return toolErr("worker is required"), nil
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr("site not found: " + siteName), nil
	}
	cwd, errResp := resolveWorkerCwd(site, strArg(args, "branch"))
	if errResp != nil {
		return errResp, nil
	}
	out, err := runIn(cwd, lerdSelf(), "worker", "stop", workerName)
	if err != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = err.Error()
		}
		return toolErr(fmt.Sprintf("stopping worker %q: %s", workerName, msg)), nil
	}
	return toolOK(out), nil
}

func execWorkerList(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}

	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr("site not found: " + siteName), nil
	}

	workers := siteWorkers(site, site.Path)
	if len(workers) == 0 {
		data, _ := json.MarshalIndent([]struct{}{}, "", "  ")
		return toolOK(string(data)), nil
	}

	branchArg := strArg(args, "branch")
	var unitSuffix string
	optionsDir := site.Path
	if branchArg != "" {
		sanitized := gitpkg.SanitizeBranch(branchArg)
		optionsDir = worktreePathFor(site, sanitized)
		if optionsDir == "" {
			return toolErr(fmt.Sprintf("worktree branch %q not found on site %q", branchArg, siteName)), nil
		}
		unitSuffix = "-" + sanitized
	}

	type workerInfo struct {
		Name          string `json:"name"`
		Label         string `json:"label"`
		Command       string `json:"command"`
		Restart       string `json:"restart"`
		Running       bool   `json:"running"`
		Unit          string `json:"unit"`
		Branch        string `json:"branch,omitempty"`
		Host          bool   `json:"host,omitempty"`
		PerWorktree   bool   `json:"per_worktree,omitempty"`
		ReplacesBuild bool   `json:"replaces_build,omitempty"`
		Orphaned      bool   `json:"orphaned,omitempty"`
		// Options are the values the worker's tune_command declares, each with
		// the default the definition runs and what the project committed, so an
		// assistant sees what it may pass to start without any of them being
		// written into this tool's schema by hand.
		Options []config.WorkerTuneOption `json:"options,omitempty"`
	}

	known := make(map[string]bool, len(workers))
	var result []workerInfo
	for wname, w := range workers {
		known[wname] = true
		unitName := "lerd-" + wname + "-" + siteName + unitSuffix
		status, _ := podman.UnitStatus(unitName)
		label := w.Label
		if label == "" {
			label = wname
		}
		restart := w.Restart
		if restart == "" {
			restart = "always"
		}
		result = append(result, workerInfo{
			Name:          wname,
			Label:         label,
			Command:       w.Command,
			Restart:       restart,
			Running:       status == "active",
			Unit:          unitName,
			Branch:        branchArg,
			Host:          w.Host,
			PerWorktree:   w.IsPerWorktree(),
			ReplacesBuild: w.ReplacesBuild,
			Options:       config.WorkerTuneOptions(optionsDir, wname, w),
		})
	}

	// Skip orphan detection when scoped to a worktree — FindOrphanedWorkers
	// walks the parent site only.
	if branchArg == "" {
		orphans := lerdSystemd.FindOrphanedWorkers(siteName, known)
		for _, wname := range orphans {
			unitName := "lerd-" + wname + "-" + siteName
			result = append(result, workerInfo{
				Name:     wname,
				Label:    wname + " (orphaned)",
				Running:  true,
				Unit:     unitName,
				Orphaned: true,
			})
		}
	}

	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })

	data, _ := json.MarshalIndent(result, "", "  ")
	return toolOK(string(data)), nil
}

// execWorkersHealth returns every worker unit currently in the systemd
// "failed" state, grouped per site. Read-only counterpart to workers_heal.
func execWorkersHealth() (any, *rpcError) {
	unhealthy, err := workerheal.Detect()
	if err != nil {
		return toolErr("detecting workers: " + err.Error()), nil
	}
	if unhealthy == nil {
		unhealthy = []workerheal.UnhealthyWorker{}
	}
	data, _ := json.MarshalIndent(unhealthy, "", "  ")
	return toolOK(string(data)), nil
}

// execWorkersHeal heals every failed worker (or the named one if `unit` is
// passed). Returns a per-unit summary so the agent can report what was
// fixed without re-querying. Mirrors `lerd worker heal` exactly: no
// .lerd.yaml writes, no unit-file rewrites.
func execWorkersHeal(args map[string]any) (any, *rpcError) {
	if unit := strArg(args, "unit"); unit != "" {
		if err := workerheal.HealUnit(unit); err != nil {
			return toolErr("heal " + unit + ": " + err.Error()), nil
		}
		return toolOK("Healed " + unit + "."), nil
	}
	report, err := workerheal.HealAll(nil)
	if err != nil {
		return toolErr("heal: " + err.Error()), nil
	}
	out := map[string]any{
		"summary": workerheal.Summary(report),
		"healed":  report.Healed,
		"failed":  report.Failed,
	}
	data, _ := json.MarshalIndent(out, "", "  ")
	return toolOK(string(data)), nil
}

// execWorkersMode shells out to `lerd workers mode` so the same migration
// path that restarts active workers in their new shape on macOS runs from
// MCP too. Linux is a no-op at the CLI layer.
func execWorkersMode(args map[string]any) (any, *rpcError) {
	action := strArg(args, "action")
	switch action {
	case "get":
		out, err := runIn("", lerdSelf(), "workers", "mode")
		if err != nil {
			msg := strings.TrimSpace(out)
			if msg == "" {
				msg = err.Error()
			}
			return toolErr("workers mode: " + msg), nil
		}
		return toolOK(out), nil
	case "set":
		mode := strArg(args, "mode")
		if mode != "exec" && mode != "container" {
			return toolErr("mode must be exec or container"), nil
		}
		out, err := runIn("", "lerd", "workers", "mode", mode)
		if err != nil {
			msg := strings.TrimSpace(out)
			if msg == "" {
				msg = err.Error()
			}
			return toolErr("workers mode " + mode + ": " + msg), nil
		}
		return toolOK(out), nil
	default:
		return toolErr("action must be get or set"), nil
	}
}

// execBugReport shells out to `lerd bug-report` rather than re-implementing
// the doctor-output / config-collection logic. Returns the file path so the
// agent can read or upload it; flags map 1:1 onto the CLI.
func execBugReport(args map[string]any) (any, *rpcError) {
	cmd := []string{"bug-report"}
	if out := strArg(args, "output"); out != "" {
		cmd = append(cmd, "--output", out)
	}
	if v, ok := args["log_lines"]; ok {
		switch n := v.(type) {
		case float64:
			cmd = append(cmd, "--log-lines", fmt.Sprintf("%d", int(n)))
		case int:
			cmd = append(cmd, "--log-lines", fmt.Sprintf("%d", n))
		}
	}
	if v, ok := args["show_real_names"].(bool); ok && v {
		cmd = append(cmd, "--show-real-names")
	}
	output, err := runIn("", "lerd", cmd...)
	if err != nil {
		msg := strings.TrimSpace(output)
		if msg == "" {
			msg = err.Error()
		}
		return toolErr("bug-report: " + msg), nil
	}
	return toolOK(output), nil
}

func execWorkerAdd(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	command := strArg(args, "command")
	if command == "" {
		return toolErr("command is required"), nil
	}

	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr("site not found: " + siteName), nil
	}

	w := config.FrameworkWorker{
		Label:   strArg(args, "label"),
		Command: command,
		Restart: strArg(args, "restart"),
	}
	checkFile := strArg(args, "check_file")
	checkComposer := strArg(args, "check_composer")
	if checkFile != "" || checkComposer != "" {
		w.Check = &config.FrameworkRule{File: checkFile, Composer: checkComposer}
	}
	if cw := strSliceArg(args, "conflicts_with"); len(cw) > 0 {
		w.ConflictsWith = cw
	}
	proxyPath := strArg(args, "proxy_path")
	if proxyPath != "" {
		w.Proxy = &config.WorkerProxy{
			Path:        proxyPath,
			PortEnvKey:  strArg(args, "proxy_port_env_key"),
			DefaultPort: intArg(args, "proxy_default_port", 0),
		}
	}

	action := "added"
	if boolArg(args, "global") {
		fwName := site.Framework
		if fwName == "" {
			return toolErr("site has no framework assigned"), nil
		}
		fw := config.LoadUserFramework(fwName)
		if fw == nil {
			fw = &config.Framework{Name: fwName}
		}
		if fw.Workers == nil {
			fw.Workers = make(map[string]config.FrameworkWorker)
		}
		if _, exists := fw.Workers[name]; exists {
			action = "updated"
		}
		fw.Workers[name] = w
		if err := config.SaveFramework(fw); err != nil {
			return toolErr("saving framework overlay: " + err.Error()), nil
		}
		return toolOK(fmt.Sprintf("Custom worker %q %s in global %s overlay. Start it with worker_start(site: %q, worker: %q).", name, action, fwName, siteName, name)), nil
	}

	if proj, _ := config.LoadProjectConfig(site.Path); proj.CustomWorkers != nil {
		if _, exists := proj.CustomWorkers[name]; exists {
			action = "updated"
		}
	}
	if err := config.SetProjectCustomWorker(site.Path, name, w); err != nil {
		return toolErr("saving .lerd.yaml: " + err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Custom worker %q %s in .lerd.yaml. Start it with worker_start(site: %q, worker: %q).", name, action, siteName, name)), nil
}

func execWorkerRemove(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}

	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr("site not found: " + siteName), nil
	}

	// Stop the worker if running.
	unitName := "lerd-" + name + "-" + siteName
	if status, _ := podman.UnitStatus(unitName); status == "active" {
		_ = lerdSystemd.DisableService(unitName)
		podman.StopUnit(unitName) //nolint:errcheck
		unitFile := filepath.Join(config.SystemdUserDir(), unitName+".service")
		_ = os.Remove(unitFile)
		_ = podman.DaemonReloadFn()
	}

	if boolArg(args, "global") {
		fwName := site.Framework
		if fwName == "" {
			return toolErr("site has no framework assigned"), nil
		}
		fw := config.LoadUserFramework(fwName)
		if fw == nil || fw.Workers == nil {
			return toolErr(fmt.Sprintf("no global overlay for framework %q", fwName)), nil
		}
		if _, exists := fw.Workers[name]; !exists {
			return toolErr(fmt.Sprintf("worker %q not found in global %s overlay", name, fwName)), nil
		}
		delete(fw.Workers, name)
		if len(fw.Workers) == 0 {
			fw.Workers = nil
		}
		if err := config.SaveFramework(fw); err != nil {
			return toolErr("saving framework overlay: " + err.Error()), nil
		}
		return toolOK(fmt.Sprintf("Custom worker %q removed from global %s overlay", name, fwName)), nil
	}

	if err := config.RemoveProjectCustomWorker(site.Path, name); err != nil {
		if _, ok := err.(*config.WorkerNotFoundError); ok {
			return toolErr(fmt.Sprintf("custom worker %q not found in .lerd.yaml for site %q", name, siteName)), nil
		}
		return toolErr("saving .lerd.yaml: " + err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Custom worker %q removed from %s", name, siteName)), nil
}

func execFrameworkRemove(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	version := strArg(args, "version")

	if name == "laravel" {
		if err := config.RemoveFramework(name); err != nil {
			if os.IsNotExist(err) {
				return toolErr("no custom workers defined for laravel"), nil
			}
			return toolErr(fmt.Sprintf("removing framework: %v", err)), nil
		}
		return toolOK("Custom Laravel worker additions removed. Built-in queue/schedule/reverb workers remain."), nil
	}

	// Version-specific removal deletes one cached definition, not the framework,
	// so the name-level in-use guard does not apply.
	if version != "" {
		files := config.ListFrameworkFiles(name)
		for _, f := range files {
			if f.Version == version {
				if err := config.RemoveFrameworkFile(f.Path); err != nil {
					return toolErr(fmt.Sprintf("removing framework: %v", err)), nil
				}
				return toolOK(fmt.Sprintf("Removed %s@%s.", name, version)), nil
			}
		}
		return toolErr(fmt.Sprintf("framework %q version %q not found", name, version)), nil
	}

	// Built-in frameworks keep working from the binary definition after their
	// overlay is removed, so only third-party definitions need the guard.
	if !boolArg(args, "force") && !config.IsBuiltinFramework(name) {
		if sites := config.SitesUsingFramework(name); len(sites) > 0 {
			return toolErr(fmt.Sprintf("framework %q is still used by: %s. Pass force=true to remove it anyway.",
				name, strings.Join(sites, ", "))), nil
		}
	}

	if err := config.RemoveFramework(name); err != nil {
		if os.IsNotExist(err) {
			return toolErr(fmt.Sprintf("framework %q not found", name)), nil
		}
		return toolErr(fmt.Sprintf("removing framework: %v", err)), nil
	}
	note := ""
	if config.IsBuiltinFramework(name) {
		note = " (built-in definition remains)"
	}
	return toolOK(fmt.Sprintf("Framework %q removed%s.", name, note)), nil
}

func execFrameworkPrune(_ map[string]any) (any, *rpcError) {
	unused := config.UnusedInstalledFrameworks()
	if len(unused) == 0 {
		return toolOK("No unused frameworks to prune."), nil
	}

	removed, failed := config.RemoveFrameworks(unused)
	if len(removed) == 0 {
		return toolErr(fmt.Sprintf("could not prune any of: %s", strings.Join(failed, ", "))), nil
	}
	msg := fmt.Sprintf("Pruned %d unused framework(s): %s.", len(removed), strings.Join(removed, ", "))
	if len(failed) > 0 {
		msg += fmt.Sprintf(" Failed: %s.", strings.Join(failed, ", "))
	}
	return toolOK(msg), nil
}

func execFrameworkSearch(args map[string]any) (any, *rpcError) {
	query := strArg(args, "query")
	if query == "" {
		return toolErr("query is required"), nil
	}

	client := store.NewClient()
	results, err := client.Search(query)
	if err != nil {
		return toolErr(fmt.Sprintf("searching store: %v", err)), nil
	}

	type searchResult struct {
		Name     string   `json:"name"`
		Label    string   `json:"label"`
		Versions []string `json:"versions"`
		Latest   string   `json:"latest"`
	}
	out := make([]searchResult, len(results))
	for i, r := range results {
		out[i] = searchResult{
			Name:     r.Name,
			Label:    r.Label,
			Versions: r.Versions,
			Latest:   r.Latest,
		}
	}
	data, _ := json.Marshal(out)
	return toolOK(string(data)), nil
}

func execFrameworkUpdate(args map[string]any) (any, *rpcError) {
	client := store.NewClient()
	name := strArg(args, "name")

	// No name: refresh the cached catalogue and re-fetch every installed
	// definition. Definitions otherwise auto-fetch on link and self-refresh, so
	// this is the manual trigger.
	if name == "" {
		idx, err := client.RefreshIndex()
		if err != nil {
			return toolErr(fmt.Sprintf("refreshing store index: %v", err)), nil
		}
		updated := 0
		for _, info := range config.ListFrameworksDetailed() {
			if info.Source == config.SourceBuiltIn {
				continue
			}
			inIndex := false
			for _, entry := range idx.Frameworks {
				if entry.Name == info.Name {
					inIndex = true
					break
				}
			}
			if !inIndex {
				continue
			}
			remote, ferr := client.FetchFramework(info.Name, info.Version)
			if ferr != nil {
				continue
			}
			if config.SaveStoreFramework(remote) == nil {
				config.RemoveUserFramework(info.Name)
				updated++
			}
		}
		return toolOK(fmt.Sprintf("Refreshed store catalogue and updated %d framework definition(s).", updated)), nil
	}

	version := strArg(args, "version")
	if version == "" {
		sitePath := defaultSitePath
		if sitePath != "" {
			if idx, err := client.FetchIndex(); err == nil {
				for _, entry := range idx.Frameworks {
					if entry.Name == name {
						version = store.ResolveVersion(sitePath, entry.Detect, entry.Versions, "")
						break
					}
				}
			}
		}
	}

	fw, err := client.FetchFramework(name, version)
	if err != nil {
		return toolErr(fmt.Sprintf("fetching framework: %v", err)), nil
	}
	if err := config.SaveStoreFramework(fw); err != nil {
		return toolErr(fmt.Sprintf("saving framework: %v", err)), nil
	}
	config.RemoveUserFramework(name)

	versionStr := fw.Version
	if versionStr == "" {
		versionStr = "latest"
	}
	return toolOK(fmt.Sprintf("Updated %s@%s (%s).", fw.Name, versionStr, fw.Label)), nil
}

func execProjectNew(args map[string]any) (any, *rpcError) {
	projectPath := strArg(args, "path")
	if projectPath == "" {
		return toolErr("path is required — provide an absolute path for the new project directory"), nil
	}
	frameworkName := strArg(args, "framework")
	frameworkVersion := strArg(args, "version")
	if frameworkName == "" {
		if frameworkVersion != "" {
			return toolErr("version needs a framework to apply it to — pass framework alongside it"), nil
		}
		if strArg(args, "starter") != "" {
			return toolErr("starter needs a framework to apply it to — pass framework alongside it"), nil
		}
		frameworkName = "laravel"
	}
	extraArgs := strSliceArg(args, "args")

	fw, ok := config.GetFrameworkForScaffold(frameworkName, frameworkVersion)
	if !ok {
		return toolErr(fmt.Sprintf("unknown framework %q — use framework_list to see available frameworks", frameworkName)), nil
	}
	// A major nothing publishes resolves to the current one rather than failing,
	// which is right for a person who picked from a list and wrong here: the
	// caller asked for a major and would otherwise be handed another one.
	if frameworkVersion != "" && fw.Version != frameworkVersion {
		return toolErr(fmt.Sprintf("framework %q does not publish major %q (the store serves %q) — use framework_list to see the majors it publishes", frameworkName, frameworkVersion, fw.Version)), nil
	}
	var starter *config.Starter
	if name := strArg(args, "starter"); name != "" {
		s, err := store.NewClient().ResolveStarter(frameworkName, fw.Version, name)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		starter = s
	}
	create := fw.ScaffoldCommand()
	if starter != nil && starter.Create != "" {
		create = starter.Create
	}
	if create == "" {
		return toolErr(fmt.Sprintf("framework %q has no create command — add a 'create' field to its YAML definition", frameworkName)), nil
	}

	parts := strings.Fields(create)
	// Run from the parent by name, as lerd new does: not every scaffold takes an
	// absolute path.
	parts = append(parts, filepath.Base(projectPath))
	parts = append(parts, extraArgs...)

	var out bytes.Buffer
	cmd := exec.Command(parts[0], parts[1:]...)
	cmd.Dir = filepath.Dir(projectPath)
	cmd.Env = append(os.Environ(), composer.MemoryLimitEnv(fw)...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return toolErr(fmt.Sprintf("scaffold command failed (%v):\n%s", err, stripANSI(out.String()))), nil
	}
	if starter != nil && len(starter.Require) > 0 {
		out.WriteString("\n\n--- composer require ---\n")
		if err := runProjectComposer(projectPath, starter.RequireArgs(projectPath), &out); err != nil {
			return toolErr(fmt.Sprintf("scaffold succeeded but requiring the %s starter's packages failed: %v\n%s", starter.Label, err, stripANSI(out.String()))), nil
		}
	}

	// Framework create commands use --no-install --no-plugins --no-scripts so
	// the scaffolder doesn't race with lerd's post-link setup. Chase with
	// `composer install` in the FPM container so project_new returns a
	// ready-to-work vendor/ directory and any post-install scripts fire.
	if composerErr := runComposerInstallIfNeeded(projectPath, &out); composerErr != nil {
		return toolErr(fmt.Sprintf("scaffold succeeded but composer install failed: %v\n%s", composerErr, stripANSI(out.String()))), nil
	}

	return toolOK(fmt.Sprintf("Project created at %s\n\nNext steps:\n  site_link(path: %q)\n  env_setup(path: %q)\n\n%s",
		projectPath, projectPath, projectPath, stripANSI(strings.TrimSpace(out.String())))), nil
}

// runComposerInstallIfNeeded runs `composer install` inside the FPM container
// matching projectPath's PHP version when composer.json exists but vendor/
// does not. Output is appended to the provided buffer.
func runComposerInstallIfNeeded(projectPath string, out *bytes.Buffer) error {
	if _, err := os.Stat(filepath.Join(projectPath, "composer.json")); err != nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(projectPath, "vendor")); err == nil {
		return nil
	}
	out.WriteString("\n\n--- composer install ---\n")
	return runProjectComposer(projectPath, []string{"install", "--no-interaction"}, out)
}

// runProjectComposer runs composer with args in the PHP the project at
// projectPath resolves to, appending its output to out.
func runProjectComposer(projectPath string, args []string, out *bytes.Buffer) error {
	phpVersion, err := phpDet.VersionForDir(projectPath)
	if err != nil || phpVersion == "" {
		return fmt.Errorf("could not determine PHP version: %w", err)
	}
	if nativeRuntime() {
		return runOnHost(projectPath, append([]string{"php", composer.PharPath()}, args...), out, composer.Env(projectPath)...)
	}
	container := phpDet.FPMContainerForDir(projectPath, phpVersion)
	cmd := podman.Cmd(composerExecArgs(container, projectPath, nil, args)...)
	cmd.Stdout = out
	cmd.Stderr = out
	return runCall(cmd, container)
}

// execSetup runs every Default: true entry in the site framework's Setup list
// whose Check rule passes, mirroring what the `lerd setup` CLI does when the
// user keeps the default selections. Commands run in the site's PHP-FPM
// container via `podman exec`. A single step failure is reported but doesn't
// abort the rest — these commands are idempotent by convention.
func execSetup(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	site, err := config.FindSiteByPath(projectPath)
	if err != nil || site == nil {
		return toolErr("no site registered at " + projectPath + " — run site_link first"), nil
	}
	fwName := site.Framework
	if fwName == "" {
		fwName, _ = config.DetectFrameworkForDir(projectPath)
	}
	if fwName == "" {
		return toolErr("no framework detected — nothing to set up"), nil
	}
	fw, ok := config.GetFramework(fwName)
	if !ok {
		return toolErr(fmt.Sprintf("framework %q is not defined", fwName)), nil
	}

	phpVersion, phpErr := phpDet.VersionForDir(projectPath)
	if phpErr != nil || phpVersion == "" {
		return toolErr("could not determine PHP version"), nil
	}
	native := nativeRuntime()
	container := phpDet.FPMContainerForDir(projectPath, phpVersion)
	if !native {
		if errBody := ensureFPMStartedMCP(phpVersion, strings.ReplaceAll(phpVersion, ".", ""), container); errBody != nil {
			return errBody, nil
		}
	}
	if err := wakeSiteServicesMCP(projectPath); err != nil {
		return toolErr(err.Error()), nil
	}

	var out bytes.Buffer
	ran, skipped, failed := 0, 0, 0
	for _, step := range fw.Setup {
		if calls.context().Err() != nil {
			return toolErr("setup cancelled:\n" + stripANSI(strings.TrimSpace(out.String()))), nil
		}
		if !step.Default {
			skipped++
			continue
		}
		if step.Check != nil && !config.MatchesRule(projectPath, *step.Check) {
			skipped++
			continue
		}
		parts := strings.Fields(step.Command)
		if len(parts) == 0 {
			continue
		}
		fmt.Fprintf(&out, "\n--- %s ---\n", step.Label)
		var runErr error
		if native {
			runErr = runOnHost(projectPath, parts, &out)
		} else {
			cmd := podman.Cmd(append([]string{"exec", "-i", "-w", projectPath, container}, parts...)...)
			cmd.Stdout = &out
			cmd.Stderr = &out
			runErr = runCall(cmd, container)
		}
		if err := runErr; err != nil {
			fmt.Fprintf(&out, "[WARN] %s failed: %v\n", step.Label, err)
			failed++
			continue
		}
		ran++
	}

	if ran == 0 && failed == 0 {
		return toolOK(fmt.Sprintf("No default setup steps to run for %s.", fw.Label)), nil
	}
	summary := fmt.Sprintf("%s setup: %d ran, %d skipped, %d failed.", fw.Label, ran, skipped, failed)
	return toolOK(summary + "\n" + stripANSI(strings.TrimSpace(out.String()))), nil
}

func execSitePHP(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	version := strArg(args, "version")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	if version == "" {
		return toolErr("version is required"), nil
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr(fmt.Sprintf("site %q not found — run sites to list registered sites", siteName)), nil
	}

	res, err := siteops.SetSitePHPVersion(site, version, siteops.PHPVersionOpts{Branch: strArg(args, "branch")})
	if err != nil {
		return toolErr(err.Error()), nil
	}

	// The image gap is the whole reason a version switch loses an extension, so
	// it is reported before the runtime-specific tail.
	msg := fmt.Sprintf("PHP version for %s set to %s.", siteName, res.Version) + sitePHPGapNote(res)
	if res.Demoted {
		return toolOK(msg + " FrankenPHP has no image for it, so the site was switched to FPM."), nil
	}
	if site.IsFrankenPHP() {
		return toolOK(msg + " (FrankenPHP image updated)"), nil
	}
	if res.Native {
		return toolOK(msg), nil
	}
	return toolOK(msg + fmt.Sprintf(" The FPM container for PHP %s must be running — use service_start(name: \"php%s\") if it isn't.", res.Version, res.Version)), nil
}

// sitePHPGapNote says what the version switched to is missing, if anything.
func sitePHPGapNote(res siteops.PHPVersionResult) string {
	switch {
	case res.NotInstalled && res.Native:
		return fmt.Sprintf(" PHP %s has no native build yet; run `lerd isolate %s` in the site's directory to fetch it.", res.Version, res.Version)
	case res.NotInstalled:
		return fmt.Sprintf(" PHP %s has no image yet — run php_rebuild(version: \"%s\") to build it.", res.Version, res.Version)
	case res.Stale:
		return fmt.Sprintf(" Its image predates your custom extensions and packages — run php_rebuild(version: \"%s\") to bring it up to date.", res.Version)
	case len(res.Missing) > 0:
		return fmt.Sprintf(" It cannot load: %s. They did not build on this version, and a rebuild will not change that.",
			strings.Join(res.Missing, ", "))
	}
	return ""
}

func execSiteNode(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	version := strArg(args, "version")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	if version == "" {
		return toolErr("version is required"), nil
	}

	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr(fmt.Sprintf("site %q not found — run sites to list registered sites", siteName)), nil
	}

	if branch := strArg(args, "branch"); branch != "" {
		cwd, errResp := resolveWorkerCwd(site, branch)
		if errResp != nil {
			return errResp, nil
		}
		out, runErr := runIn(cwd, "lerd", "isolate:node", version)
		if runErr != nil {
			msg := strings.TrimSpace(out)
			if msg == "" {
				msg = runErr.Error()
			}
			return toolErr(fmt.Sprintf("isolate Node %s on %s: %s", version, branch, msg)), nil
		}
		return toolOK(out), nil
	}

	if owns, err := config.LocalOverrideOwns(site.Path, "node_version"); err != nil {
		return toolErr(err.Error()), nil
	} else if owns {
		return toolErr(config.LocalOverrideRefusal("node_version").Error()), nil
	}

	// Write .node-version pin file in the project.
	nodeVersionFile := filepath.Join(site.Path, ".node-version")
	if err := os.WriteFile(nodeVersionFile, []byte(version+"\n"), 0644); err != nil {
		return toolErr("writing .node-version: " + err.Error()), nil
	}
	// .lerd.yaml node_version outranks .node-version in detection.
	if err := config.SetProjectNodeVersion(site.Path, version); err != nil {
		return toolErr("updating .lerd.yaml: " + err.Error()), nil
	}

	// Install the version via the active manager (non-fatal if already installed
	// or the manager is unavailable).
	if mgr := lerdNode.Active(); mgr.Available() {
		_ = mgr.Install(version)
	}

	// Update the site registry.
	site.NodeVersion = version
	if err := config.AddSite(*site); err != nil {
		return toolErr("updating site registry: " + err.Error()), nil
	}

	return toolOK(fmt.Sprintf("Node.js version for %s set to %s. Run npm install inside the project if dependencies need rebuilding.", siteName, version)), nil
}

func execSitePause(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	return runLerdCmd("pause", siteName)
}

func execSiteUnpause(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	return runLerdCmd("unpause", siteName)
}

func execSiteRestart(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	return runLerdCmd("restart", siteName)
}

func execSiteRebuild(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	return runLerdCmd("rebuild", siteName)
}

func execSiteRuntime(args map[string]any) (any, *rpcError) {
	siteName := strArg(args, "site")
	if siteName == "" {
		return toolErr("site is required"), nil
	}
	runtime := strArg(args, "runtime")
	if runtime != "fpm" && runtime != "frankenphp" {
		return toolErr("runtime must be 'fpm' or 'frankenphp'"), nil
	}
	worker := boolArg(args, "worker")

	site, err := config.FindSite(siteName)
	if err != nil {
		return toolErr(fmt.Sprintf("site %q not found", siteName)), nil
	}
	if site.IsCustomContainer() {
		return toolErr("site uses a custom Containerfile; runtime is defined by Containerfile.lerd"), nil
	}
	if site.IsHostProxy() {
		return toolErr("host-proxy sites run your dev command on the host, not a PHP runtime"), nil
	}
	wasNative := site.IsNative()

	if runtime == "fpm" {
		if !site.IsFrankenPHP() {
			return toolOK(fmt.Sprintf("%s already on fpm runtime", siteName)), nil
		}
		_ = podman.StopUnit(podman.FrankenPHPContainerName(site.Name))
		_ = podman.RemoveFrankenPHPQuadlet(site.Name)
		_ = podman.DaemonReloadFn()
		site.Runtime = ""
		site.RuntimeWorker = false
		if err := config.AddSite(*site); err != nil {
			return toolErr("updating site: " + err.Error()), nil
		}
		_ = config.SetProjectRuntime(site.Path, "", false)
		siteops.SyncEnvAfterRuntimeSwitch(site, wasNative)
		if err := webserver.ApplySite(*site); err != nil {
			return toolErr("regenerating vhost: " + err.Error()), nil
		}
		_ = webserver.Reload()
		return toolOK(fmt.Sprintf("%s: runtime set to fpm", siteName)), nil
	}

	// FrankenPHP only publishes images for released PHP >= 8.2; without this
	// guard the build normalizes the version up (e.g. 8.1 -> 8.5) and silently
	// runs a different PHP than the site reports. Mirror the `lerd runtime` guard.
	if reason := config.FrankenPHPUnavailableReason(site.PHPVersion); reason != "" {
		if config.FrankenPHPTooNew(site.PHPVersion) {
			return toolErr(reason + " — this site runs on FPM until it does."), nil
		}
		return toolErr(reason + " — bump it first."), nil
	}

	site.Runtime = "frankenphp"
	site.RuntimeWorker = worker
	if err := webserver.RefuseContainerSite(*site); err != nil {
		return toolErr(err.Error()), nil
	}
	if err := config.AddSite(*site); err != nil {
		return toolErr("updating site: " + err.Error()), nil
	}
	_ = config.SetProjectRuntime(site.Path, "frankenphp", worker)
	if err := siteops.FinishFrankenPHPLink(*site); err != nil {
		return toolErr("linking FrankenPHP site: " + err.Error()), nil
	}
	siteops.SyncEnvAfterRuntimeSwitch(site, wasNative)
	label := "frankenphp"
	if worker {
		label = "frankenphp (worker mode)"
	}
	return toolOK(fmt.Sprintf("%s: runtime set to %s", siteName, label)), nil
}

func execServicePin(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	return runLerdCmd("service", "pin", name)
}

func execServiceUnpin(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	return runLerdCmd("service", "unpin", name)
}

// execServicePort moves a service's published host port through the shared
// serviceops.SetPublishedPort, so the CLI, MCP and Web UI enforce the same
// gate, pre-flight, fail-closed persistence and host-proxy refresh.
// published_port sets the port (0 resets); reset:true is shorthand for the default.
// container_port targets a specific mapping of a multi-port service (else the primary).
func execServicePort(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	port := 0
	if !boolArg(args, "reset") {
		port = intArg(args, "published_port", -1)
		if port < 0 {
			return toolErr("provide published_port (0 to reset), or set reset: true"), nil
		}
	}
	var res serviceops.PortChange
	var err error
	if cport := intArg(args, "container_port", 0); cport > 0 {
		res, err = serviceops.SetPublishedPortFor(name, cport, port)
	} else {
		res, err = serviceops.SetPublishedPort(name, port)
	}
	if err != nil {
		return toolErr(err.Error()), nil
	}
	switch {
	case res.NoOp && res.Actual == 0:
		return toolOK(name + " already uses its default published port."), nil
	case res.NoOp:
		return toolOK(fmt.Sprintf("%s is already published on port %d.", name, res.Actual)), nil
	case !res.Installed:
		return toolOK(fmt.Sprintf("%s is not installed; saved published-port override (%d).", name, res.Requested)), nil
	case res.Actual == 0:
		return toolOK("Reset " + name + " to its default published port."), nil
	default:
		return toolOK(fmt.Sprintf("%s now publishes 127.0.0.1:%d (container-internal port unchanged).", name, res.Actual)), nil
	}
}

// runLerdCmd runs the lerd binary with the given arguments and returns its
// combined stdout+stderr output as a tool result.
func runLerdCmd(cmdArgs ...string) (any, *rpcError) {
	self, err := os.Executable()
	if err != nil {
		return toolErr("could not resolve lerd executable: " + err.Error()), nil
	}
	var out bytes.Buffer
	cmd := exec.Command(self, cmdArgs...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return toolErr(fmt.Sprintf("command failed (%v):\n%s", err, stripANSI(out.String()))), nil
	}
	return toolOK(stripANSI(strings.TrimSpace(out.String()))), nil
}

// ---- DB import / create ----

func execDBImport(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}

	file := strArg(args, "file")
	if file == "" {
		return toolErr("file is required"), nil
	}

	env, err := readDBEnv(projectPath)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if db := strArg(args, "database"); db != "" {
		env.database = db
	}

	f, err := os.Open(file)
	if err != nil {
		return toolErr(fmt.Sprintf("opening %s: %v", file, err)), nil
	}
	defer f.Close()

	svc := mcpDBService(env)
	rep, err := serviceops.ImportDatabase(svc, env.database, f, serviceops.ImportOptions{Fresh: boolArg(args, "fresh")})
	if err != nil {
		return toolErr(fmt.Sprintf("import failed: %v", err)), nil
	}
	msg := fmt.Sprintf("Imported %s into %s (%s)", file, env.database, svc)
	for _, note := range []string{rep.CreatedSummary(), rep.SkippedSummary(), rep.Summary()} {
		if note != "" {
			msg += ", " + note
		}
	}
	return toolOK(msg), nil
}

// mcpSnapshotTarget resolves a snapshot target from MCP args. It honours an
// explicit service override, then the project's .lerd.yaml db block (what
// db_set persists), then falls back to .env — the same priority the CLI uses.
func mcpSnapshotTarget(args map[string]any) (serviceops.SnapshotTarget, error) {
	all := boolArg(args, "all_databases")
	dbOverride := strArg(args, "database")
	build := func(service, database string) serviceops.SnapshotTarget {
		family := config.FamilyOfName(service)
		if family == "" {
			family = service
		}
		if dbOverride != "" {
			database = dbOverride
		}
		return serviceops.SnapshotTarget{Service: service, Family: family, Database: database, AllDatabases: all}
	}

	if svc := strArg(args, "service"); svc != "" {
		return build(svc, ""), nil
	}
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return serviceops.SnapshotTarget{}, fmt.Errorf("pass a path argument (project root) or a service argument")
	}
	if pc, err := config.LoadProjectConfig(projectPath); err == nil && pc.DB.Service != "" {
		return build(pc.DB.Service, pc.DB.Database), nil
	}
	env, err := readDBEnvLenient(projectPath)
	if err != nil || env == nil {
		return serviceops.SnapshotTarget{}, fmt.Errorf("no .lerd.yaml db block or .env found in %s — pass a service argument", projectPath)
	}
	return build(mcpDBService(env), env.database), nil
}

func execDBSnapshot(args map[string]any) (any, *rpcError) {
	target, err := mcpSnapshotTarget(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if !serviceops.SnapshotSupported(target.Service, target.AllDatabases) {
		return toolErr(fmt.Sprintf("the %s service does not declare database snapshots", target.Service)), nil
	}
	if !target.AllDatabases && target.Database == "" {
		return toolErr("database is required — pass database, or all_databases:true"), nil
	}
	snap, err := serviceops.CreateSnapshot(target, strArg(args, "name"), snapshotMetaFor(resolvedPath(args)), nil)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	scope := snap.Database
	if snap.AllDatabases {
		scope = "all databases"
	}
	return toolOK(fmt.Sprintf("Created snapshot %q for %s (%d bytes) on %s", snap.Name, scope, snap.SizeBytes, snap.Service)), nil
}

// snapshotMetaFor names the site and branch checked out at path, as the CLI
// does, so snapshots lists which branch's schema a copy holds.
func snapshotMetaFor(path string) serviceops.SnapshotMeta {
	if path == "" {
		return serviceops.SnapshotMeta{}
	}
	meta := serviceops.SnapshotMeta{}
	if site, err := config.FindSiteByPath(path); err == nil {
		meta.Site = site.Name
	}
	if out, err := gitpkg.Output(path, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		meta.GitBranch = strings.TrimSpace(out)
	}
	return meta
}

func execDBSnapshots(args map[string]any) (any, *rpcError) {
	target, err := mcpSnapshotTarget(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	database := target.Database
	if boolArg(args, "all") {
		database = ""
	}
	snaps, err := serviceops.ListSnapshots(target.Service, database, true)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	data, _ := json.MarshalIndent(snapshotsWithRetention(snaps), "", "  ")
	return toolOK(string(data)), nil
}

func execDBList(args map[string]any) (any, *rpcError) {
	target, err := mcpSnapshotTarget(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	command := serviceops.IntrospectCommand(target.Service)
	if command == "" {
		return toolOK(fmt.Sprintf("%s declares no database introspection, so its databases cannot be listed", target.Service)), nil
	}
	dbs, err := serviceops.ListDatabases(target.Service, command)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if len(dbs) == 0 {
		return toolOK(fmt.Sprintf("%s holds no user databases", target.Service)), nil
	}
	data, _ := json.MarshalIndent(dbs, "", "  ")
	return toolOK(string(data)), nil
}

func execDBRestore(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	target, err := mcpSnapshotTarget(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if !serviceops.SnapshotSupported(target.Service, target.AllDatabases) {
		return toolErr(fmt.Sprintf("the %s service does not declare database snapshots", target.Service)), nil
	}
	if !target.AllDatabases && target.Database == "" {
		return toolErr("database is required — pass database, or all_databases:true"), nil
	}
	rep, err := serviceops.RestoreSnapshot(target, name, nil)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if rep.Errors > 0 {
		return toolOK(fmt.Sprintf("Restored snapshot %q, but %s", name, rep.Summary())), nil
	}
	return toolOK(fmt.Sprintf("Restored snapshot %q", name)), nil
}

func execDBSnapshotDelete(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required"), nil
	}
	target, err := mcpSnapshotTarget(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if err := serviceops.DeleteSnapshot(target.Service, target.Database, name, target.AllDatabases); err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Deleted snapshot %q", name)), nil
}

func execDBCreate(args map[string]any) (any, *rpcError) {
	projectPath := resolvedPath(args)
	if projectPath == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}

	env, _ := readDBEnvLenient(projectPath)

	dbName := strArg(args, "name")
	if dbName == "" {
		if env != nil && env.database != "" {
			dbName = env.database
		} else {
			base := filepath.Base(projectPath)
			dbName = config.SiteSlug(base)
		}
	}

	svc := mcpDBService(env)
	var results []string
	for _, name := range config.DatabasesToCreate(projectPath, dbName, nil) {
		created, err := serviceops.CreateDatabase(svc, name)
		if err != nil {
			return toolErr(fmt.Sprintf("creating %q: %v", name, err)), nil
		}
		if created {
			results = append(results, fmt.Sprintf("Created database %q", name))
		} else {
			results = append(results, fmt.Sprintf("Database %q already exists", name))
		}
	}
	return toolOK(strings.Join(results, "\n")), nil
}

// refuseExternalDB stops a tool that runs in lerd's container when the site's
// database is on a server lerd does not run, which that tool cannot reach.
func refuseExternalDB(projectPath, connection string) error {
	if !config.IsServerDBDriver(connection) {
		return nil
	}
	service := "mysql"
	if strings.HasPrefix(strings.ToLower(connection), "p") {
		service = "postgres"
	}
	if host, external := config.ExternalDBHost(projectPath, service); external {
		return fmt.Errorf("this project's database is on %s, which lerd does not run, so lerd's database tools cannot reach it", host)
	}
	return nil
}

// readDBEnvLenient reads DB connection info from .env without requiring DB_DATABASE.
func readDBEnvLenient(projectPath string) (*mcpDBEnv, error) {
	envPath := filepath.Join(projectPath, ".env")
	data, err := os.ReadFile(envPath)
	if err != nil {
		return nil, fmt.Errorf("no .env found in %s", projectPath)
	}
	vals := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		vals[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	service := ""
	if svc := config.ExternalDBServiceFor(projectPath); svc != nil {
		service = svc.Name
	} else if err := refuseExternalDB(projectPath, vals["DB_CONNECTION"]); err != nil {
		return nil, err
	}
	return &mcpDBEnv{
		service:    service,
		connection: vals["DB_CONNECTION"],
		host:       vals["DB_HOST"],
		database:   vals["DB_DATABASE"],
		username:   vals["DB_USERNAME"],
		password:   vals["DB_PASSWORD"],
	}, nil
}

// ---- PHP list / extensions ----

func execPHPList() (any, *rpcError) {
	versions, err := phpDet.ListInstalled()
	if err != nil {
		return toolErr("listing PHP versions: " + err.Error()), nil
	}

	cfg, err := config.LoadGlobal()
	if err != nil {
		return toolErr("loading config: " + err.Error()), nil
	}

	if len(versions) == 0 {
		return toolOK("No PHP versions installed. Run 'lerd install' to set up PHP."), nil
	}

	type entry struct {
		Version string `json:"version"`
		Default bool   `json:"default"`
		// BaseUpdate is set when the prebuilt base this version's image was
		// built from has been republished since, so a rebuild would bring in a
		// newer PHP/Alpine. Absent when there is nothing to report.
		BaseUpdate bool `json:"base_update,omitempty"`
	}
	result := make([]entry, 0, len(versions))
	for _, v := range versions {
		base := podman.CheckBaseImageFreshness(v)
		result = append(result, entry{
			Version:    v,
			Default:    v == cfg.PHP.DefaultVersion,
			BaseUpdate: base != nil && base.Stale,
		})
	}
	data, _ := json.MarshalIndent(result, "", "  ")
	return toolOK(string(data)), nil
}

func execPHPExtList(args map[string]any) (any, *rpcError) {
	version, err := resolvePHPVersion(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}

	cfg, err := config.LoadGlobal()
	if err != nil {
		return toolErr("loading config: " + err.Error()), nil
	}

	exts := cfg.GetExtensions()
	if len(exts) == 0 {
		return toolOK("No custom extensions configured."), nil
	}

	// Declared is what the user asked for everywhere. A stale image's realised
	// record describes an older set, so its gaps are reported as "rebuild this"
	// rather than as extensions the version cannot have.
	out := map[string]any{"version": version, "declared": exts}
	if podman.FPMImageStale(version) {
		out["stale"] = true
		out["note"] = fmt.Sprintf("the PHP %s image predates this set; run php_rebuild(version: %q) to bring it up to date", version, version)
	} else if missing := cfg.MissingFromImage(version, exts); len(missing) > 0 {
		out["cannot_load"] = missing
		out["note"] = "these did not build on this version; a rebuild will not change that"
	}
	data, _ := json.MarshalIndent(out, "", "  ")
	return toolOK(string(data)), nil
}

func execPHPExtAdd(args map[string]any) (any, *rpcError) {
	ext := strArg(args, "extension")
	if ext == "" {
		return toolErr("extension is required"), nil
	}

	version, err := resolvePHPVersion(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}

	// Declaring a bundled extension makes every build rebuild it on top of the
	// base image, which loses the configure flags that build gave it (#1576).
	if len(podman.WithoutBundled(version, []string{ext})) == 0 {
		return toolErr(fmt.Sprintf("extension %q already ships in the PHP %s image, nothing to add", ext, version)), nil
	}

	deps, err := podman.ParseApkDeps(strArg(args, "apk_deps"))
	if err != nil {
		return toolErr(err.Error()), nil
	}

	if gate := downloadGate(args, podman.PHPDownload(version), "Rebuilding the PHP "+version+" image"); gate != nil {
		return gate, nil
	}

	// Re-adding an already-declared extension must not let a failed verify
	// remove the working one on the way out.
	alreadyDeclared := false
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) {
		alreadyDeclared = slices.Contains(c.GetExtensions(), ext)
		c.AddExtension(ext)
		if len(deps) > 0 {
			c.SetExtApkDeps(ext, deps)
		}
	}); err != nil {
		return toolErr("saving config: " + err.Error()), nil
	}

	var out bytes.Buffer
	if err := podman.RebuildFPMImageTo(version, false, &out); err != nil {
		return toolErr(fmt.Sprintf("rebuilding PHP %s image (%v):\n%s", version, err, out.String())), nil
	}

	// The build records what this version realised, so the revert re-reads
	// rather than saving a copy loaded before the build.
	if err := podman.VerifyExtensionLoaded(version, ext); err != nil {
		if alreadyDeclared {
			return toolErr(fmt.Sprintf("extension %q did not load on PHP %s: %v", ext, version, err)), nil
		}
		_ = config.UpdateGlobal(func(c *config.GlobalConfig) { c.RemoveExtension(ext) })
		return toolErr(fmt.Sprintf("extension %q was not installed for PHP %s (config reverted): %v", ext, version, err)), nil
	}

	short := strings.ReplaceAll(version, ".", "")
	unit := "lerd-php" + short + "-fpm"
	if err := podman.RestartUnit(unit); err != nil {
		return toolOK(fmt.Sprintf("Extension %q added to PHP %s.\n[WARN] FPM restart failed: %v\nRun: systemctl --user restart %s", ext, version, err, unit)), nil
	}
	return toolOK(fmt.Sprintf("Extension %q added to PHP %s. FPM container restarted.", ext, version)), nil
}

func execPHPExtRemove(args map[string]any) (any, *rpcError) {
	ext := strArg(args, "extension")
	if ext == "" {
		return toolErr("extension is required"), nil
	}

	version, err := resolvePHPVersion(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	// Same refusal as the CLI: a bundled extension survives the rebuild, so
	// removing it would report a change that did not happen.
	if len(podman.WithoutBundled(version, []string{ext})) == 0 {
		return toolErr(fmt.Sprintf("extension %q ships in the PHP %s image and cannot be removed", ext, version)), nil
	}

	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.RemoveExtension(ext) }); err != nil {
		return toolErr("saving config: " + err.Error()), nil
	}

	var out bytes.Buffer
	if err := podman.RebuildFPMImageTo(version, false, &out); err != nil {
		return toolErr(fmt.Sprintf("rebuilding PHP %s image (%v):\n%s", version, err, out.String())), nil
	}

	short := strings.ReplaceAll(version, ".", "")
	unit := "lerd-php" + short + "-fpm"
	if err := podman.RestartUnit(unit); err != nil {
		return toolOK(fmt.Sprintf("Extension %q removed from PHP %s.\n[WARN] FPM restart failed: %v\nRun: systemctl --user restart %s", ext, version, err, unit)), nil
	}
	return toolOK(fmt.Sprintf("Extension %q removed from PHP %s. FPM container restarted.", ext, version)), nil
}

func execPHPPortsList(args map[string]any) (any, *rpcError) {
	version, err := resolvePHPVersion(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	ports := config.FPMPortsFor(version)
	if len(ports) == 0 {
		return toolOK(fmt.Sprintf("No shell ports published for PHP %s.", version)), nil
	}
	data, _ := json.MarshalIndent(map[string]any{
		"version": version,
		"ports":   ports,
	}, "", "  ")
	return toolOK(string(data)), nil
}

func execPHPPortsAdd(args map[string]any) (any, *rpcError) {
	version, err := resolvePHPVersion(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	host := intArg(args, "host", 0)
	if host < 1 || host > 65535 {
		return toolErr("host is required and must be 1-65535"), nil
	}
	container := intArg(args, "container", host)
	actual, aerr := podman.AddFPMPort(version, host, container)
	if aerr != nil {
		return toolErr(aerr.Error()), nil
	}
	if actual != host {
		return toolOK(fmt.Sprintf("Host port %d was in use; published on %d instead. PHP %s: localhost:%d -> container %d.", host, actual, version, actual, container)), nil
	}
	return toolOK(fmt.Sprintf("Published PHP %s shell port: localhost:%d -> container %d.", version, actual, container)), nil
}

func execPHPPortsRemove(args map[string]any) (any, *rpcError) {
	version, err := resolvePHPVersion(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	host := intArg(args, "host", 0)
	if host < 1 || host > 65535 {
		return toolErr("host is required and must be 1-65535"), nil
	}
	if err := podman.RemoveFPMPort(version, host); err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Unpublished PHP %s shell port %d.", version, host)), nil
}

// resolvePHPVersion picks the PHP version from args["version"], the site .php-version file, or the global default.
func resolvePHPVersion(args map[string]any) (string, error) {
	if v := strArg(args, "version"); v != "" {
		if !phpVersionRe.MatchString(v) {
			return "", fmt.Errorf("invalid PHP version %q — expected format like \"8.4\"", v)
		}
		return v, nil
	}
	if defaultSitePath != "" {
		if v, err := phpDet.VersionForDir(defaultSitePath); err == nil {
			return v, nil
		}
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return "", fmt.Errorf("loading config: %w", err)
	}
	return cfg.PHP.DefaultVersion, nil
}

// ---- Park / Unpark ----

func execPark(args map[string]any) (any, *rpcError) {
	path := resolvedPath(args)
	if path == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	return runLerdCmd("park", path)
}

func execUnpark(args map[string]any) (any, *rpcError) {
	path := strArg(args, "path")
	if path == "" {
		return toolErr("path is required"), nil
	}
	return runLerdCmd("unpark", path)
}

// hostCommandEnv is the environment for a framework command run on the host.
// Those strings all start with `php`, which resolves through lerd's shim dir,
// and `lerd path:disable` keeps that dir off the user's own PATH.
func hostCommandEnv() []string {
	return append(os.Environ(), "PATH="+config.PathWithBinDir())
}

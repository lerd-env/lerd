package mcp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/lifecycle"
	"github.com/geodro/lerd/internal/webserver"
)

// worktreeTool returns the MCP tool descriptor for the worktree dispatcher.
// Actions shell out to `git worktree …` and `lerd db:isolate` / `lerd
// db:share` so the cli stays the single source of truth for the lifecycle;
// directly importing cli here would create an import cycle (cli/mcp.go
// imports mcp for Serve()).
func worktreeTool() mcpTool {
	return mcpTool{
		Name:        "worktree",
		Description: "Manage git worktrees; use this, not git worktree add. add waits for the watcher's dep install, then runs the asset build and database setup (build/db params) and reports provisioned and ready; wait is that install check alone for a plain-git worktree. Never judge readiness from tree contents. Secured sites get per-worktree wildcard certs. .lerd.yaml env_overrides ({{domain}}/{{scheme}}/{{site}}) layers per-worktree env vars on the APP_URL rewrite. Workers with per_worktree:true run as lerd-<wname>-<site>-<wt>. Remove keeps isolated DB unless keep_db=false. SQLite: add copies main's db file.",
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action":          {Type: "string", Enum: []string{"list", "add", "remove", "wait", "db_isolate", "db_share"}},
				"site":            {Type: "string", Description: "Defaults to cwd's site."},
				"branch":          {Type: "string"},
				"base":            {Type: "string", Description: "add: new branch start point."},
				"git_args":        {Type: "array", Items: stringItems, Description: "Forwarded to git worktree."},
				"force":           {Type: "boolean", Description: "remove: --force."},
				"keep_db":         {Type: "boolean", Description: "remove: preserve DB (default true)."},
				"source":          {Type: "string", Description: "db_isolate seed."},
				"wait":            {Type: "boolean", Description: "add: wait for setup (default true)."},
				"timeout_seconds": {Type: "integer", Description: "add/wait: seconds, default 300."},
				"build":           {Type: "string", Description: "add: auto|skip|worker:<n>|script:<n>."},
				"db":              {Type: "string", Description: "add: share|empty|clone-main|clone-<branch>."},
			},
			Required: []string{"action"},
		},
	}
}

func dispatchWorktree(args map[string]any) (any, *rpcError) {
	switch strArg(args, "action") {
	case "list":
		return execWorktreeList(args)
	case "add":
		return execWorktreeAdd(args)
	case "remove":
		return execWorktreeRemove(args)
	case "wait":
		return execWorktreeWait(args)
	case "db_isolate":
		return execWorktreeDBIsolate(args)
	case "db_share":
		return execWorktreeDBShare(args)
	default:
		return toolErr("unknown action for tool \"worktree\""), nil
	}
}

// resolveSiteForWorktree returns the resolved site or an MCP-shaped error
// payload (the second return). When err is non-nil, callers should return
// (err, nil) verbatim — toolErr produces the JSON the MCP host expects.
func resolveSiteForWorktree(args map[string]any) (*config.Site, map[string]any) {
	if name := strArg(args, "site"); name != "" {
		s, err := config.FindSite(name)
		if err != nil {
			return nil, toolErr(fmt.Sprintf("unknown site %q: %v", name, err))
		}
		return s, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, toolErr("getwd: " + err.Error())
	}
	if s, err := config.FindSiteByPath(cwd); err == nil {
		return s, nil
	}
	if s, ok := config.ParentSiteForWorktreeDir(cwd); ok {
		return s, nil
	}
	return nil, toolErr("not inside a registered site or worktree (cwd=" + cwd + "); pass site=<name>")
}

type worktreeOut struct {
	Branch      string `json:"branch"`
	Domain      string `json:"domain,omitempty"`
	Path        string `json:"path,omitempty"`
	DBIsolated  bool   `json:"db_isolated,omitempty"`
	DBName      string `json:"db_name,omitempty"`
	DBService   string `json:"db_service,omitempty"`
	LANPort     int    `json:"lan_port,omitempty"`
	PreservedDB bool   `json:"preserved_db,omitempty"`
}

func execWorktreeList(args map[string]any) (any, *rpcError) {
	site, errResp := resolveSiteForWorktree(args)
	if errResp != nil {
		return errResp, nil
	}
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return toolErr("detect worktrees: " + err.Error()), nil
	}
	out := make([]worktreeOut, 0, len(worktrees))
	live := map[string]bool{}
	for _, wt := range worktrees {
		live[wt.Branch] = true
		entry := worktreeOut{Branch: wt.Branch, Domain: wt.Domain, Path: wt.Path}
		if e, ok, _ := config.FindWorktreeDB(site.Name, wt.Branch); ok {
			entry.DBIsolated = true
			entry.DBName = e.DBName
			entry.DBService = e.Service
		}
		if e, ok, _ := config.FindWorktreeLAN(site.Name, wt.Branch); ok {
			entry.LANPort = e.Port
		}
		out = append(out, entry)
	}
	if dbs, err := config.WorktreeDBsForSite(site.Name); err == nil {
		for _, e := range dbs {
			if live[e.Branch] {
				continue
			}
			out = append(out, worktreeOut{
				Branch:      e.Branch,
				DBIsolated:  true,
				DBName:      e.DBName,
				DBService:   e.Service,
				PreservedDB: true,
			})
		}
	}
	return toolJSON(map[string]any{"site": site.Name, "worktrees": out}), nil
}

func execWorktreeAdd(args map[string]any) (any, *rpcError) {
	site, errResp := resolveSiteForWorktree(args)
	if errResp != nil {
		return errResp, nil
	}
	if err := webserver.RefuseWorktree(*site); err != nil {
		return toolErr(err.Error()), nil
	}
	var addArgs []string
	extra, _ := args["git_args"].([]any)
	branch, base := strArg(args, "branch"), strArg(args, "base")
	if len(extra) > 0 && (branch != "" || base != "") {
		return toolErr("pass branch (and optionally base) or git_args, not both"), nil
	}
	if len(extra) == 0 {
		switch {
		case branch == "":
			return toolErr("branch or git_args required"), nil
		case !gitpkg.BranchExists(site.Path, branch):
			addArgs = []string{"-b", branch}
			if base != "" {
				addArgs = append(addArgs, base)
			}
		case base != "":
			return toolErr(fmt.Sprintf("branch %q already exists, so base does not apply; drop base to check it out", branch)), nil
		default:
			addArgs = []string{branch}
		}
	} else {
		for _, v := range extra {
			addArgs = append(addArgs, fmt.Sprint(v))
		}
	}
	addArgs, err := gitpkg.DeriveWorktreeAddArgs(site.Path, addArgs)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if path := gitpkg.WorktreeAddPath(addArgs); path != "" {
		if err := site.WorktreeUnitsFree(path); err != nil {
			return toolErr(fmt.Sprintf("not adding worktree %s: %v", filepath.Base(path), err)), nil
		}
	}
	gitArgs := append([]string{"worktree", "add"}, addArgs...)
	before := worktreePaths(site)
	out, err := runIn(site.Path, "git", gitArgs...)
	if err != nil {
		return toolErr("git " + strings.Join(gitArgs, " ") + ": " + out), nil
	}
	resp := map[string]any{"ok": true, "site": site.Name, "output": out}
	if err := gitpkg.EnsureNestedWorktreeExclude(site.Path); err != nil {
		resp["exclude_warning"] = err.Error()
	}
	// The watcher starts installing the moment git writes the worktree entry, so
	// returning here would hand back a tree being written underneath the caller.
	// Waiting is the default because acting on the tree is the whole point of
	// creating it; wait=false is for a caller that only wants the checkout.
	if path := addedWorktreePath(site, before); path != "" {
		resp["path"] = path
		switch {
		case !wantsWorktreeWait(args):
		case !watcherRunningFn():
			// Nothing will ever provision the tree, so waiting would just burn
			// the whole timeout before saying so.
			resp["provisioned"] = false
			resp["note"] = "lerd-watcher is not running, so setup will not start; run `lerd start`, then call action=wait"
		default:
			code, waitOut := worktreeWaitFn(path, worktreeWaitTimeout(args))
			resp["provisioned"] = code == 0
			if code != 0 {
				resp["note"] = "setup has not finished; call action=wait before writing to this tree"
				if waitOut != "" {
					resp["wait_output"] = waitOut
				}
				break
			}
			build := strArg(args, "build")
			if build == "" {
				build = "auto"
			}
			setupOut, err := worktreeSetupFn(path, build, strArg(args, "db"))
			resp["ready"] = err == nil
			if setupOut != "" {
				resp["setup_output"] = setupOut
			}
			if err != nil {
				resp["note"] = "dependencies are installed but setup failed: " + err.Error()
			}
		}
	}
	return toolJSON(resp), nil
}

// execWorktreeWait blocks until lerd's setup pipeline has settled for a
// worktree, so an assistant that created one with plain git (or declined the
// wait on add) can tell "safe to touch" from "still installing" instead of
// guessing from directory contents.
func execWorktreeWait(args map[string]any) (any, *rpcError) {
	site, errResp := resolveSiteForWorktree(args)
	if errResp != nil {
		return errResp, nil
	}
	branch := branchFromArgs(args, site)
	if branch == "" {
		return toolErr("branch required (or run from inside the worktree's checkout)"), nil
	}
	wtPath := worktreePathFor(site, branch)
	if wtPath == "" {
		return toolErr("worktree path for branch " + branch + " not on disk"), nil
	}
	code, out := worktreeWaitFn(wtPath, worktreeWaitTimeout(args))
	resp := map[string]any{
		"site":        site.Name,
		"branch":      branch,
		"path":        wtPath,
		"provisioned": code == 0,
	}
	if out != "" {
		resp["output"] = out
	}
	if code != 0 {
		resp["note"] = "setup has not finished; do not write to this tree yet"
	}
	return toolJSON(resp), nil
}

func execWorktreeRemove(args map[string]any) (any, *rpcError) {
	site, errResp := resolveSiteForWorktree(args)
	if errResp != nil {
		return errResp, nil
	}
	branch := strArg(args, "branch")
	if branch == "" {
		return toolErr("branch required"), nil
	}
	keepDB := true
	if v, ok := args["keep_db"].(bool); ok {
		keepDB = v
	}
	sanitized := gitpkg.SanitizeBranch(branch)

	// If the caller wants the DB dropped, do it FIRST while the worktree
	// path is still resolvable — `lerd db:share` needs the worktree dir on
	// disk to find the branch in the registry. After git removes the
	// worktree the path is gone, so a deferred drop wouldn't work.
	dbDropped := false
	dbError := ""
	if !keepDB {
		if wtPath := worktreePathFor(site, sanitized); wtPath != "" {
			out, err := worktreeDBShareFn(wtPath)
			if err != nil {
				dbError = out
				if dbError == "" {
					dbError = err.Error()
				}
			} else {
				dbDropped = true
			}
		}
	}

	// git knows worktrees by path, and a detached one's name here is synthetic.
	wtPath := worktreePathFor(site, sanitized)
	if wtPath == "" {
		return toolErr(fmt.Sprintf("no worktree for branch %q on site %q", branch, site.Name)), nil
	}
	gitArgs := []string{"worktree", "remove"}
	if boolArg(args, "force") {
		gitArgs = append(gitArgs, "--force")
	}
	gitArgs = append(gitArgs, wtPath)
	// A worker still running writes into the tree git is deleting (Vite's
	// cache) and makes the removal fail; the watcher removes the units after.
	lifecycle.StopWorktreeWorkerUnits(site.Name, filepath.Base(wtPath))
	out, err := runIn(site.Path, "git", gitArgs...)
	if err != nil {
		return toolErr("git " + strings.Join(gitArgs, " ") + ": " + out), nil
	}
	resp := map[string]any{
		"ok":                  true,
		"site":                site.Name,
		"output":              out,
		"isolated_db_dropped": dbDropped,
	}
	if dbError != "" {
		resp["isolated_db_error"] = dbError
	}
	return toolJSON(resp), nil
}

func execWorktreeDBIsolate(args map[string]any) (any, *rpcError) {
	site, errResp := resolveSiteForWorktree(args)
	if errResp != nil {
		return errResp, nil
	}
	branch := branchFromArgs(args, site)
	if branch == "" {
		return toolErr("branch required (or run from inside the worktree's checkout)"), nil
	}
	source := strArg(args, "source")
	if source == "" {
		source = "empty"
	}
	wtPath := worktreePathFor(site, branch)
	if wtPath == "" {
		return toolErr("worktree path for branch " + branch + " not on disk"), nil
	}
	cliArgs := []string{"db:isolate", "--source", source}
	out, err := runIn(wtPath, lerdSelf(), cliArgs...)
	if err != nil {
		return toolErr("lerd " + strings.Join(cliArgs, " ") + ": " + out), nil
	}
	resp := map[string]any{"ok": true, "site": site.Name, "branch": branch, "source": source, "output": out}
	if e, ok, _ := config.FindWorktreeDB(site.Name, branch); ok {
		resp["db_name"] = e.DBName
		resp["db_service"] = e.Service
	}
	return toolJSON(resp), nil
}

func execWorktreeDBShare(args map[string]any) (any, *rpcError) {
	site, errResp := resolveSiteForWorktree(args)
	if errResp != nil {
		return errResp, nil
	}
	branch := branchFromArgs(args, site)
	if branch == "" {
		return toolErr("branch required (or run from inside the worktree's checkout)"), nil
	}
	wtPath := worktreePathFor(site, branch)
	if wtPath == "" {
		return toolErr("worktree path for branch " + branch + " not on disk"), nil
	}
	out, err := runIn(wtPath, lerdSelf(), "db:share")
	if err != nil {
		return toolErr("lerd db:share: " + out), nil
	}
	return toolJSON(map[string]any{"ok": true, "site": site.Name, "branch": branch, "output": out}), nil
}

// lerdSelf resolves the running lerd binary for a subprocess call. The MCP
// server is started by an editor or an assistant whose PATH frequently lacks
// lerd's bin directory, so a bare "lerd" lookup is not dependable.
func lerdSelf() string {
	if self, err := os.Executable(); err == nil && self != "" {
		return self
	}
	return "lerd"
}

// runIn runs a command in dir; a var so tests need no lerd binary.
var runIn = func(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// worktreeDBShareFn drops a worktree's isolated database through db:share; a
// seam so tests need no lerd binary.
var worktreeDBShareFn = func(wtPath string) (string, error) {
	return runIn(wtPath, lerdSelf(), "db:share")
}

// worktreeWaitFn is the seam the wait goes through, so tests need neither a
// lerd binary on PATH nor a running watcher.
var worktreeWaitFn = shellWorktreeWait

// worktreeSetupFn finishes an installed worktree: asset build, database and the
// framework's setup commands. A seam so tests don't shell out to the binary.
var worktreeSetupFn = func(worktreePath, build, db string) (string, error) {
	args := []string{"worktree", "setup", "--build", build}
	if db != "" {
		args = append(args, "--db", db)
	}
	return runIn(worktreePath, lerdSelf(), args...)
}

// watcherRunningFn reports whether the watcher is up. A seam so tests don't
// depend on the caller's systemd state.
var watcherRunningFn = func() bool {
	return exec.Command("systemctl", "--user", "is-active", "--quiet", "lerd-watcher").Run() == nil
}

// shellWorktreeWait defers to `lerd worktree wait`, which is the only check that
// accounts for the install lock and not just the pipeline's outputs. Shelling
// out keeps cli the single source of truth for the lifecycle; importing it here
// would be an import cycle. Returns the exit status: 0 settled, 1 timed out,
// 3 not a worktree lerd manages.
func shellWorktreeWait(worktreePath string, timeout time.Duration) (int, string) {
	out, err := runIn(worktreePath, lerdSelf(), "worktree", "wait", "--timeout", timeout.String())
	if err == nil {
		return 0, out
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), out
	}
	return -1, out
}

// wantsWorktreeWait reports whether add should block on setup. Absent means
// yes: a caller that did not think about it is better served waiting.
func wantsWorktreeWait(args map[string]any) bool {
	if v, ok := args["wait"].(bool); ok {
		return v
	}
	return true
}

func worktreeWaitTimeout(args map[string]any) time.Duration {
	return time.Duration(intArg(args, "timeout_seconds", 300)) * time.Second
}

// worktreePaths returns the checkout paths currently on disk, so the caller can
// diff before and after a git call instead of re-parsing git_args to guess where
// the new worktree landed.
func worktreePaths(site *config.Site) map[string]bool {
	out := map[string]bool{}
	wts, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return out
	}
	for _, wt := range wts {
		out[wt.Path] = true
	}
	return out
}

// addedWorktreePath returns the one checkout that appeared since before.
func addedWorktreePath(site *config.Site, before map[string]bool) string {
	wts, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return ""
	}
	for _, wt := range wts {
		if !before[wt.Path] {
			return wt.Path
		}
	}
	return ""
}

func worktreePathFor(site *config.Site, sanitizedBranch string) string {
	wts, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return ""
	}
	for _, wt := range wts {
		if wt.Branch == sanitizedBranch {
			return wt.Path
		}
	}
	return ""
}

func branchFromArgs(args map[string]any, site *config.Site) string {
	if b := strArg(args, "branch"); b != "" {
		return gitpkg.SanitizeBranch(b)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	abs, _ := filepath.Abs(cwd)
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range wts {
		if config.SamePath(wt.Path, abs) {
			return wt.Branch
		}
	}
	return ""
}

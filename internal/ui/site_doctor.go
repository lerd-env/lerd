package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	lerdcli "github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/imagepull"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/sitedoctor"
)

// doctorRoute handles the doctor subroutes for a site. It requires
// dashboard-control authority because checks and fixes execute in containers.
// Returns true when it owns the request. The check logic itself lives in
// internal/sitedoctor so the TUI and CLI share it.
//
//	GET  /api/sites/{domain}/doctor                 → run checks
//	POST /api/sites/{domain}/doctor/fix/{key}/run   → run a package-manager fix
func doctorRoute(w http.ResponseWriter, r *http.Request, domain string, rest []string) bool {
	if len(rest) == 0 || rest[0] != "doctor" {
		return false
	}
	if !hasHostActionAuthority(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return true
	}
	site, err := config.FindSiteByDomain(domain)
	if err != nil {
		writeJSON(w, map[string]any{"error": "site not found: " + domain})
		return true
	}
	// A run or fix for the picked instance acts on it; refuse one the site lacks
	// here, before anything answers with the main's checks or runs on its database.
	if _, err := requestInstanceEnv(site, r); err != nil {
		writeJSON(w, map[string]any{"error": err.Error()})
		return true
	}
	switch {
	case len(rest) == 1 && r.Method == http.MethodGet:
		handleDoctorRun(w, r, site)
	case len(rest) == 4 && rest[1] == "fix" && rest[3] == "run" && r.Method == http.MethodPost:
		handleDoctorFixRun(w, r, site, rest[2])
	default:
		http.NotFound(w, r)
	}
	return true
}

func handleDoctorRun(w http.ResponseWriter, r *http.Request, site *config.Site) {
	branch := r.URL.Query().Get("branch")
	path, ok := resolveDoctorPath(w, site, branch)
	if !ok {
		return
	}
	// Freshly added worktrees don't carry .env (it's gitignored), so materialise
	// it first — otherwise every file check reads a missing .env and reports a
	// healthy worktree as broken. No-op for the parent and idempotent.
	ensureWorktreeEnvIfBranch(site, branch)
	instance := r.URL.Query().Get("instance")
	if r.URL.Query().Get("stream") != "1" {
		writeJSON(w, sitedoctor.RunForPathWith(r.Context(), path, site.Framework, sitedoctor.Options{Instance: instance}))
		return
	}
	streamDoctor(w, func(onCheck func(sitedoctor.Check)) sitedoctor.Response {
		return sitedoctor.RunForPathWith(r.Context(), path, site.Framework, sitedoctor.Options{OnCheck: onCheck, Instance: instance})
	})
}

// streamDoctor sends each check as a "check" event the moment run reports it,
// then the full report as "done", whose counts and order the panel settles on.
func streamDoctor(w http.ResponseWriter, run func(onCheck func(sitedoctor.Check)) sitedoctor.Response) {
	send, ok := sseSender(w)
	if !ok {
		return
	}
	resp := run(func(c sitedoctor.Check) {
		body, _ := json.Marshal(c)
		send("check", string(body))
	})
	body, _ := json.Marshal(resp)
	send("done", string(body))
}

// handleDoctorFixRun runs an allowlisted package-manager fix (composer
// install/update, npm install, npm audit fix) and streams its output as SSE,
// reusing the command runner's stream and per-site run lock.
func handleDoctorFixRun(w http.ResponseWriter, r *http.Request, site *config.Site, key string) {
	// Regenerating a vhost writes on the host and reloads nginx, so it never
	// reaches the container shell the package-manager fixes stream through.
	if key == sitedoctor.FixVhostRegenerate {
		err := sitedoctor.FixVhost(site.Path)
		streamHostAction(w, "regenerated the vhost for "+site.PrimaryDomain()+" and reloaded nginx", err)
		return
	}
	// Installing a service is a host action too, and a streaming one: the
	// pull can take minutes, so each phase is reported as it happens rather
	// than the request sitting silent until it finishes.
	if key == sitedoctor.FixInstallServices || key == sitedoctor.FixStartServices {
		handleDoctorServiceFix(w, r, site, key)
		return
	}
	// Removing a stale worker unit touches the user's systemd units, which no
	// container shell can reach, so it is a host action like the vhost one.
	if key == sitedoctor.FixStaleWorkers {
		n, err := lerdcli.RemoveStaleWorkerUnits(*site)
		streamHostAction(w, fmt.Sprintf("removed %d stale worker unit(s) for %s", n, site.Name), err)
		return
	}
	// Creating a schema runs in the engine's container, not the site's, so it is
	// a host action as well: the site the finding belongs to could not create it
	// from the inside even with a shell.
	if key == sitedoctor.FixCreateDatabase {
		handleDoctorDatabaseFix(w, r, site)
		return
	}
	if key == sitedoctor.FixCreateBucket {
		handleDoctorBucketFix(w, r, site)
		return
	}
	if key == sitedoctor.FixWorkerEnv {
		path, ok := resolveDoctorPath(w, site, r.URL.Query().Get("branch"))
		if !ok {
			return
		}
		release, busyWith, ok := tryAcquireRun(siteRunLockKey(site), key)
		if !ok {
			w.WriteHeader(http.StatusConflict)
			writeJSON(w, map[string]any{"error": "another command is already running on this site: " + busyWith})
			return
		}
		defer release()
		done, err := lerdcli.ApplyWorkerEnv(*site, path)
		streamHostAction(w, done, err)
		return
	}
	// Adding a snippet writes a file in the user's home, a host action too.
	if strings.HasPrefix(key, sitedoctor.FixBuildToolSnippet) {
		path, ok := resolveDoctorPath(w, site, r.URL.Query().Get("branch"))
		if !ok {
			return
		}
		fw, _ := config.GetFrameworkForDirLocal(site.Framework, path)
		target, err := sitedoctor.ApplyBuildToolSnippet(path, fw, key)
		streamHostAction(w, "added it to "+target+", for every project", err)
		return
	}
	shell, ok := sitedoctor.DoctorFixCommands[key]
	if strings.HasPrefix(key, sitedoctor.FixBuildToolInstall) {
		shell, ok = buildToolInstallShell(site, r.URL.Query().Get("branch"), key)
	}
	if !ok {
		writeJSON(w, map[string]any{"error": "unknown doctor fix: " + key})
		return
	}
	branch := r.URL.Query().Get("branch")
	path, ok := resolveDoctorPath(w, site, branch)
	if !ok {
		return
	}
	release, busyWith, ok := tryAcquireRun(siteRunLockKey(site), key)
	if !ok {
		w.WriteHeader(http.StatusConflict)
		writeJSON(w, map[string]any{"error": "another command is already running on this site: " + busyWith})
		return
	}
	defer release()
	env, _ := requestInstanceEnv(site, r)
	streamShellRun(w, r.Context(), path, shell, false, env...)
}

// handleDoctorServiceFix installs the services a site declares and the machine
// does not have, or starts the ones that are installed and stopped, one after
// another and streaming as it goes since an image pull takes minutes. It works
// the set out again rather than trusting the client, so the fix can only ever
// touch what the check would have reported.
func handleDoctorServiceFix(w http.ResponseWriter, r *http.Request, site *config.Site, key string) {
	branch := r.URL.Query().Get("branch")
	path, ok := resolveDoctorPath(w, site, branch)
	if !ok {
		return
	}
	fw, _ := config.GetFrameworkForDir(site.Framework, path)

	// Both keys do the whole job: install what is absent, start what is
	// stopped. They differ only in the label the button carries, which names
	// whichever the check found, and a site with one of each would otherwise
	// need the fix pressed twice.
	missing := sitedoctor.MissingDeclaredServices(path, fw)
	stopped := sitedoctor.StoppedDeclaredServices(path, fw)
	if len(missing)+len(stopped) == 0 {
		streamHostAction(w, "every service this site declares is already installed and running", nil)
		return
	}

	release, busyWith, ok := tryAcquireRun(siteRunLockKey(site), key)
	if !ok {
		w.WriteHeader(http.StatusConflict)
		writeJSON(w, map[string]any{"error": "another command is already running on this site: " + busyWith})
		return
	}
	defer release()

	send, ok := sseSender(w)
	if !ok {
		return
	}
	var failed error
	for _, name := range missing {
		send("stdout", "installing "+name)
		_, err := serviceops.InstallPresetStreaming(name, "", func(ev serviceops.PhaseEvent) {
			if line := installPhaseLine(name, ev); line != "" {
				send("stdout", line)
			}
		})
		if err != nil {
			send("stderr", name+": "+err.Error())
			failed = err
			break
		}
		send("stdout", name+" is running")
	}
	if failed == nil {
		for _, name := range stopped {
			send("stdout", "starting "+name)
			if err := serviceops.StartService(name); err != nil {
				send("stderr", name+": "+err.Error())
				failed = err
				break
			}
			send("stdout", name+" is running")
		}
	}
	exit := 0
	if failed != nil {
		exit = 1
	}
	body, _ := json.Marshal(map[string]any{"exit": exit, "durationMs": 0})
	send("done", string(body))
}

// handleDoctorDatabaseFix creates the databases the site points at that their
// engine does not hold. Like the service fix it resolves the set again rather
// than trusting the client, so it can only ever create what the check reported,
// and it stops at the first failure instead of reporting a half-done run as done.
func handleDoctorDatabaseFix(w http.ResponseWriter, r *http.Request, site *config.Site) {
	path, ok := resolveDoctorPath(w, site, r.URL.Query().Get("branch"))
	if !ok {
		return
	}
	missing := sitedoctor.MissingDatabases(path)
	if len(missing) == 0 {
		streamHostAction(w, "nothing to create: every database this site points at exists, or its engine could not be reached", nil)
		return
	}
	var created []string
	var failed error
	for _, t := range missing {
		if _, err := serviceops.CreateDatabase(t.Service, t.Database); err != nil {
			failed = fmt.Errorf("creating %s on %s: %w", t.Database, t.Service, err)
			break
		}
		// lerd-ui outlives the request, so a stale list would answer the next
		// check as well as this one's.
		sitedoctor.ForgetDatabases(t.Service)
		created = append(created, t.Database+" on "+t.Service)
	}
	streamHostAction(w, "created "+strings.Join(created, ", "), failed)
}

// handleDoctorBucketFix creates the entities the site claims on a service that
// does not hold them, through the create action the service declares.
func handleDoctorBucketFix(w http.ResponseWriter, r *http.Request, site *config.Site) {
	path, ok := resolveDoctorPath(w, site, r.URL.Query().Get("branch"))
	if !ok {
		return
	}
	missing := sitedoctor.MissingOwnedEntities(path)
	if len(missing) == 0 {
		streamHostAction(w, "nothing to create: every bucket this site points at exists, or its service could not be reached", nil)
		return
	}
	var created []string
	var failed error
	for _, t := range missing {
		spec := serviceops.EntityFor(t.Service, t.Kind)
		if spec == nil {
			continue
		}
		if err := serviceops.RunEntityAction(t.Service, spec, "create", t.Name); err != nil {
			failed = fmt.Errorf("creating %s on %s: %w", t.Name, t.Service, err)
			break
		}
		sitedoctor.ForgetEntities(t.Service)
		created = append(created, t.Name+" on "+t.Service)
	}
	streamHostAction(w, "created "+strings.Join(created, ", "), failed)
}

// installPhaseLine renders one install phase as a line of output, skipping the
// pull's own progress chatter, which arrives many times a second and says
// nothing a doctor fix log needs.
func installPhaseLine(name string, ev serviceops.PhaseEvent) string {
	switch ev.Phase {
	case "pulling_image":
		if ev.Message != "" {
			return ""
		}
		return name + ": pulling " + ev.Image + imagepull.Note(ev.Bytes)
	case "installing_config":
		return name + ": writing config"
	case "starting_deps":
		return name + ": dependency " + ev.Dep + " " + ev.State
	case "starting_unit":
		return name + ": starting " + ev.Unit
	case "waiting_ready":
		return name + ": waiting for it to be ready"
	}
	return ""
}

// resolveDoctorPath returns the project path for the site, refusing an
// unresolved worktree branch rather than falling back to the parent checkout
// (which would diagnose or mutate the main site's files and database).
func resolveDoctorPath(w http.ResponseWriter, site *config.Site, branch string) (string, bool) {
	if branch == "" {
		return site.Path, true
	}
	wt := resolveSitePath(site, branch)
	if wt == "" {
		writeJSON(w, map[string]any{"error": "unknown worktree branch: " + branch})
		return "", false
	}
	return wt, true
}

// buildToolInstallShell is the install command of the build tool the fix key
// names, run with the dev server's toolchain dirs on PATH, where the doctor
// found its installer.
func buildToolInstallShell(site *config.Site, branch, key string) (string, bool) {
	path := site.Path
	if branch != "" {
		if path = resolveSitePath(site, branch); path == "" {
			return "", false
		}
	}
	fw, _ := config.GetFrameworkForDirLocal(site.Framework, path)
	install, ok := sitedoctor.BuildToolInstall(path, fw, key)
	if !ok {
		return "", false
	}
	if dirs := sitedoctor.ToolDirs(path); len(dirs) > 0 {
		return "PATH=" + podman.ShellQuote(strings.Join(dirs, ":")) + `:"$PATH" ` + install, true
	}
	return install, true
}

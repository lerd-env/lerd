package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
)

func instanceActionSite(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := config.AddSite(config.Site{Name: "acme", Path: t.TempDir(), Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
}

func postSiteAction(t *testing.T, url string) SiteActionResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, url, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	var res SiteActionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("%s: %v (%s)", url, err, rec.Body.String())
	}
	return res
}

// The dashboard's Manage Domains adds and removes an instance through the same
// code as lerd instance add and remove, on the site the URL names. The add
// streams its steps and ends with a done event, as a branch switch does.
func TestInstanceActions_runLerdInstanceAddAndRemove(t *testing.T) {
	instanceActionSite(t)
	prevAdd, prevRemove := addInstanceFn, removeInstanceFn
	t.Cleanup(func() { addInstanceFn, removeInstanceFn = prevAdd, prevRemove })

	var added []string
	var addedDB, addedChoice string
	addInstanceFn = func(site *config.Site, name string, inst config.InstanceConfig, db string, log io.Writer) ([]string, error) {
		feedback.Line("migrating " + name)
		if name == "zz" {
			return nil, errors.New("migrate: failed")
		}
		if name == "yy" {
			fmt.Fprintln(log, "[WARN] setup failed: migrate failed")
			return []string{"[WARN] setup failed: migrate failed"}, nil
		}
		added = append(added, site.Name+"/"+name)
		addedDB, addedChoice = inst.DB.Database, db
		return nil, nil
	}
	removeInstanceFn = func(site *config.Site, name string) error {
		if name == "us" {
			return errors.New("instance us is not declared")
		}
		added = append(added, "-"+site.Name+"/"+name)
		return nil
	}

	body := postRaw(t, "/api/sites/acme.test/instance:add?name=eu&database=acme_europe&db=clone-main")
	if !strings.Contains(body, "data: ") || !strings.Contains(body, "migrating eu") || !strings.Contains(body, "event: done\ndata: {\"ok\":true") {
		t.Fatalf("the add should stream its steps, then a done event:\n%s", body)
	}
	if addedDB != "acme_europe" || addedChoice != "clone-main" {
		t.Errorf("database = %q, choice = %q, want acme_europe and clone-main", addedDB, addedChoice)
	}
	// A failed setup step warns and the add succeeds, so the done event names the warning.
	if body := postRaw(t, "/api/sites/acme.test/instance:add?name=yy"); !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"warnings":["[WARN] setup failed: migrate failed"]`) {
		t.Errorf("a warned add should end ok with its warnings:\n%s", body)
	}
	if body := postRaw(t, "/api/sites/acme.test/instance:add?name=zz"); !strings.Contains(body, `"error":"migrate: failed"`) || !strings.Contains(body, `"ok":false`) {
		t.Errorf("a failed add should end with its error:\n%s", body)
	}
	if res := postSiteAction(t, "/api/sites/acme.test/instance:remove?name=eu"); !res.OK {
		t.Fatalf("remove: %+v", res)
	}
	if res := postSiteAction(t, "/api/sites/acme.test/instance:remove?name=us"); res.OK || res.Error != "instance us is not declared" {
		t.Errorf("a failed remove should carry its error, got %+v", res)
	}
	if res := postSiteAction(t, "/api/sites/acme.test/instance:add"); res.OK {
		t.Errorf("an add without a name should be refused, got %+v", res)
	}
	if want := []string{"acme/eu", "-acme/eu"}; len(added) != 2 || added[0] != want[0] || added[1] != want[1] {
		t.Errorf("calls = %v, want %v", added, want)
	}
}

func postRaw(t *testing.T, url string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, url, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	return rec.Body.String()
}

// A worker toggle naming an instance starts or stops only that instance's copy
// on the site's own checkout, starting it in the background like other starts
// once the checks that can refuse it have passed, so a refusal reaches the toggle.
func TestWorkerAction_withAnInstanceTargetsItsCopy(t *testing.T) {
	instanceActionSite(t)
	site, _ := config.FindSite("acme")
	prevStart, prevCheck, prevStop := startInstanceWorkerFn, checkInstanceWorkerStartFn, stopInstanceWorkerFn
	t.Cleanup(func() {
		startInstanceWorkerFn, checkInstanceWorkerStartFn, stopInstanceWorkerFn = prevStart, prevCheck, prevStop
	})

	checkInstanceWorkerStartFn = func(_ *config.Site, _, instance, name string) error {
		if instance == "us" {
			return errors.New("instance us does not run queue")
		}
		return nil
	}
	started := make(chan string, 1)
	startInstanceWorkerFn = func(_ *config.Site, path, instance, name string, _ map[string]string) error {
		started <- name + " " + instance + " " + path
		return nil
	}
	var stopped []string
	stopInstanceWorkerFn = func(_ *config.Site, path, instance, name string) error {
		stopped = append(stopped, name+" "+instance+" "+path)
		return errors.New("vite runs once for acme, so it takes no -i")
	}

	if res := postSiteAction(t, "/api/sites/acme.test/worker:queue:start?instance=eu"); !res.OK {
		t.Fatalf("start: %+v", res)
	}
	if got, want := <-started, "queue eu "+site.Path; got != want {
		t.Errorf("start = %q, want %q", got, want)
	}
	if res := postSiteAction(t, "/api/sites/acme.test/worker:queue:start?instance=us"); res.OK || res.Error != "instance us does not run queue" {
		t.Errorf("a refused start should carry its error, got %+v", res)
	}
	select {
	case got := <-started:
		t.Errorf("a refused start still ran: %s", got)
	default:
	}
	if res := postSiteAction(t, "/api/sites/acme.test/worker:vite:stop?instance=us"); res.OK {
		t.Errorf("a refused stop should carry its error, got %+v", res)
	}
	if want := "vite us " + site.Path; len(stopped) != 1 || stopped[0] != want {
		t.Errorf("stops = %v, want [%s]", stopped, want)
	}
	if res := postSiteAction(t, "/api/sites/acme.test/worker:queue:stop?instance=eu&branch=nope"); res.OK || len(stopped) != 1 {
		t.Errorf("an unknown worktree should be refused before any stop, got %+v, stops %v", res, stopped)
	}
	// ?main=1 is the main checkout's own copy, instance "", so the picked main
	// stops its queue alone.
	postSiteAction(t, "/api/sites/acme.test/worker:queue:stop?main=1")
	if want := "queue  " + site.Path; len(stopped) != 2 || stopped[1] != want {
		t.Errorf("stops = %v, want the main's %q last", stopped, want)
	}
}

// feedback.Redirect is process-wide, so an instance add and a PHP runtime switch
// share one guard: whichever runs first refuses the other in its stream, rather
// than the later one restoring a finished request's writer.
func TestFeedbackStreams_anAddAndARuntimeSwitchRefuseEachOther(t *testing.T) {
	instanceActionSite(t)
	prevAdd, prevApply := addInstanceFn, applyPHPRuntimeFn
	t.Cleanup(func() { addInstanceFn, applyPHPRuntimeFn = prevAdd, prevApply })

	switchRuntime := func() string {
		req := httptest.NewRequest(http.MethodPost, "/api/settings/php-runtime", strings.NewReader(`{"mode":"container"}`))
		rec := httptest.NewRecorder()
		handleSettingsPHPRuntime(rec, req)
		return rec.Body.String()
	}
	// Each seam signals entered once its handler holds the guard, then waits
	// for release; run starts a handler and returns what waits for its body.
	var entered, release chan struct{}
	block := func() { close(entered); <-release }
	run := func(fn func() string) func() string {
		entered, release = make(chan struct{}), make(chan struct{})
		body := make(chan string, 1)
		go func() { body <- fn() }()
		<-entered
		return func() string { close(release); return <-body }
	}
	var applied, added []string
	applyPHPRuntimeFn = func(mode string) error { block(); applied = append(applied, mode); return nil }
	addInstanceFn = func(_ *config.Site, name string, _ config.InstanceConfig, _ string, _ io.Writer) ([]string, error) {
		block()
		added = append(added, name)
		return nil, nil
	}

	// An add holds the guard; the switch is refused and never runs.
	finish := run(func() string { return postRaw(t, "/api/sites/acme.test/instance:add?name=eu") })
	if body := switchRuntime(); !strings.Contains(body, `"ok":false`) || !strings.Contains(body, errFeedbackBusy) || len(applied) != 0 {
		t.Errorf("a switch during an add should be refused in its stream, got %q, applied %v", body, applied)
	}
	if body := finish(); !strings.Contains(body, `"ok":true`) {
		t.Fatalf("the add should still finish: %s", body)
	}

	// The reverse: a switch holds it; the add is refused and never runs.
	finish = run(switchRuntime)
	if body := postRaw(t, "/api/sites/acme.test/instance:add?name=us"); !strings.Contains(body, "event: done") || !strings.Contains(body, errFeedbackBusy) || len(added) != 1 {
		t.Errorf("an add during a switch should be refused in its stream, got %q, added %v", body, added)
	}
	if body := finish(); !strings.Contains(body, `"ok":true`) || len(applied) != 1 {
		t.Fatalf("the switch should still finish: %s, applied %v", body, applied)
	}
}

// An instance name from a request is refused before anything is built from it,
// since it ends up in unit and file names.
func TestInstanceActions_refuseAMalformedNameWhereItEnters(t *testing.T) {
	instanceActionSite(t)
	prevAdd, prevRemove, prevStart, prevStop := addInstanceFn, removeInstanceFn, startInstanceWorkerFn, stopInstanceWorkerFn
	t.Cleanup(func() {
		addInstanceFn, removeInstanceFn, startInstanceWorkerFn, stopInstanceWorkerFn = prevAdd, prevRemove, prevStart, prevStop
	})
	var calls []string
	addInstanceFn = func(_ *config.Site, name string, _ config.InstanceConfig, _ string, _ io.Writer) ([]string, error) {
		calls = append(calls, "add "+name)
		return nil, nil
	}
	removeInstanceFn = func(_ *config.Site, name string) error { calls = append(calls, "remove "+name); return nil }
	startInstanceWorkerFn = func(_ *config.Site, _, instance, _ string, _ map[string]string) error {
		calls = append(calls, "start "+instance)
		return nil
	}
	stopInstanceWorkerFn = func(_ *config.Site, _, instance, _ string) error { calls = append(calls, "stop "+instance); return nil }

	for _, url := range []string{
		"/api/sites/acme.test/instance:add?name=..%2Fx",
		"/api/sites/acme.test/instance:remove?name=..%2Fx",
		"/api/sites/acme.test/worker:queue:start?instance=..%2Fx",
		"/api/sites/acme.test/worker:queue:stop?instance=EU",
	} {
		if res := postSiteAction(t, url); res.OK || !strings.Contains(res.Error, "not a valid host label") {
			t.Errorf("%s: want the name refused, got %+v", url, res)
		}
	}
	if len(calls) != 0 {
		t.Errorf("nothing should run for a malformed name, ran %v", calls)
	}
}

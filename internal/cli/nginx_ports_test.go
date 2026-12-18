package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// fakeNginxPorts stands in for the host: what listens, whether nginx is up, and
// applying the saved ports. Each apply is recorded as the pair it read back.
func fakeNginxPorts(t *testing.T, listening string, running bool, applyErrs ...error) *[]string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	prevList, prevRunning, prevApply, prevFollow := portsListFn, portsNginxRunningFn, portsApplyFn, portsFollowFn
	t.Cleanup(func() {
		portsListFn, portsNginxRunningFn, portsApplyFn, portsFollowFn = prevList, prevRunning, prevApply, prevFollow
	})
	portsFollowFn = func(int, int) {}
	portsListFn = func() string { return listening }
	portsNginxRunningFn = func() bool { return running }
	var applied []string
	portsApplyFn = func(wasRunning bool) error {
		h, s := config.NginxPorts()
		applied = append(applied, fmt.Sprintf("%d/%d running=%v", h, s, wasRunning))
		if n := len(applied); n <= len(applyErrs) {
			return applyErrs[n-1]
		}
		return nil
	}
	return &applied
}

func wantNginxPorts(t *testing.T, http, https int) {
	t.Helper()
	if h, s := config.NginxPorts(); h != http || s != https {
		t.Errorf("saved ports = %d/%d, want %d/%d", h, s, http, https)
	}
}

func TestParseNginxPorts(t *testing.T) {
	cases := []struct {
		args        string
		http, https int
		wantErr     string
	}{
		{"18080 18443", 18080, 18443, ""},
		{"default", 80, 443, ""},
		{"18080", 0, 0, "both"},
		{"18080 18080", 0, 0, "different"},
		{"18080 80", 0, 0, "port 80 is for HTTP"},
		{"443 18443", 0, 0, "port 443 is for HTTPS"},
		{"443 80", 0, 0, "port 443 is for HTTPS"},
		{"80 18443", 80, 18443, ""},
		{"18080 443", 18080, 443, ""},
		{"0 443", 0, 0, "between 1 and 65535"},
		{"80 65536", 0, 0, "between 1 and 65535"},
		{"-1 443", 0, 0, "between 1 and 65535"},
		{"http 443", 0, 0, "between 1 and 65535"},
	}
	for _, c := range cases {
		t.Run(c.args, func(t *testing.T) {
			h, s, err := parseNginxPorts(strings.Fields(c.args))
			if c.wantErr == "" {
				if err != nil || h != c.http || s != c.https {
					t.Errorf("got %d/%d, %v; want %d/%d", h, s, err, c.http, c.https)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("error = %v, want it to mention %q", err, c.wantErr)
			}
		})
	}
}

func TestSetNginxPorts_SavesThenApplies(t *testing.T) {
	applied := fakeNginxPorts(t, "", true)
	if err := SetNginxPorts(18080, 18443); err != nil {
		t.Fatal(err)
	}
	wantNginxPorts(t, 18080, 18443)
	if want := []string{"18080/18443 running=true"}; !reflect.DeepEqual(*applied, want) {
		t.Errorf("applied = %v, want %v", *applied, want)
	}
}

// Another program on the port is found before anything is saved or restarted.
func TestSetNginxPorts_RefusesATakenPort(t *testing.T) {
	applied := fakeNginxPorts(t, "LISTEN 0 511 0.0.0.0:18443 0.0.0.0:*\n", true)
	err := SetNginxPorts(18080, 18443)
	if err == nil || !strings.Contains(err.Error(), "18443") {
		t.Fatalf("error = %v, want it to name 18443", err)
	}
	wantNginxPorts(t, 80, 443)
	if len(*applied) != 0 {
		t.Errorf("applied %v with a port taken", *applied)
	}
}

// A port lerd needs later is not listening yet on a first install or a stopped
// lerd, so the listening list alone would let nginx take it.
func TestRefuseTakenNginxPorts_LerdsOwnPortsAreNotFree(t *testing.T) {
	fakeNginxPorts(t, "", false)
	if err := config.SaveCustomService(&config.CustomService{Name: "grafana", Image: "grafana", Ports: []string{"3000:3000"}}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{{Name: "shop", Path: t.TempDir(), DevServerPort: 5199}}}); err != nil {
		t.Fatal(err)
	}
	for port, owner := range map[int]string{5300: "DNS", 7073: "dashboard", 9003: "Xdebug", 3306: "mysql", 3000: "grafana", 5199: "dev server"} {
		if err := refuseTakenNginxPorts(false, 18080, port); err == nil || !strings.Contains(err.Error(), owner) {
			t.Errorf("port %d: error = %v, want it to name %s", port, err, owner)
		}
	}
	if err := refuseTakenNginxPorts(false, 8080, 8443); err != nil {
		t.Errorf("a port lerd does not use: %v", err)
	}
}

// Moving one port leaves the other held by nginx itself, which is no conflict.
func TestSetNginxPorts_NginxsOwnPortIsNotAConflict(t *testing.T) {
	listening := "LISTEN 0 511 0.0.0.0:80 0.0.0.0:*\nLISTEN 0 511 0.0.0.0:443 0.0.0.0:*\n"
	fakeNginxPorts(t, listening, true)
	if err := SetNginxPorts(80, 18443); err != nil {
		t.Fatal(err)
	}
	wantNginxPorts(t, 80, 18443)

	// With nginx down, whatever answers on its configured port is someone else.
	fakeNginxPorts(t, listening, false)
	if err := SetNginxPorts(80, 18443); err == nil {
		t.Error("port 80 held while nginx is stopped should be refused")
	}
}

func TestSetNginxPorts_PutsTheOldPortsBackWhenNginxDoesNotStart(t *testing.T) {
	applied := fakeNginxPorts(t, "", true, errors.New("bind failed"))
	err := SetNginxPorts(18080, 18443)
	if err == nil || !strings.Contains(err.Error(), "bind failed") {
		t.Fatalf("error = %v, want the cause", err)
	}
	wantNginxPorts(t, 80, 443)
	if want := []string{"18080/18443 running=true", "80/443 running=true"}; !reflect.DeepEqual(*applied, want) {
		t.Errorf("applied = %v, want %v", *applied, want)
	}
}

func TestSetNginxPorts_SaysWhenGoingBackFailsToo(t *testing.T) {
	fakeNginxPorts(t, "", true, errors.New("bind failed"), errors.New("still down"))
	err := SetNginxPorts(18080, 18443)
	if err == nil || !strings.Contains(err.Error(), "bind failed") || !strings.Contains(err.Error(), "still down") {
		t.Fatalf("error = %v, want both causes", err)
	}
	wantNginxPorts(t, 80, 443)
}

// Site URLs follow only a move that worked, from the ports they were written with.
func TestSetNginxPorts_SiteURLsFollowASuccessfulMoveOnly(t *testing.T) {
	var from []string
	record := func(h, s int) { from = append(from, fmt.Sprintf("%d/%d", h, s)) }
	fakeNginxPorts(t, "", true)
	portsFollowFn = record
	if err := SetNginxPorts(18080, 18443); err != nil {
		t.Fatal(err)
	}
	fakeNginxPorts(t, "", true, errors.New("bind failed"))
	portsFollowFn = record
	if err := SetNginxPorts(19080, 19443); err == nil {
		t.Fatal("want an error")
	}
	if want := []string{"80/443"}; !reflect.DeepEqual(from, want) {
		t.Errorf("URLs moved from %v, want %v", from, want)
	}
}

// A site's .env names its address, so it has to follow nginx there and back, and
// an address the user wrote stays theirs.
func TestFollowNginxPorts_MovesTheSitesURL(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	env := filepath.Join(dir, ".env")
	if err := os.WriteFile(env, []byte("APP_URL=https://ports-follow.test\nOTHER_URL=https://elsewhere.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	site := config.Site{Name: "ports-follow", Path: dir, Domains: []string{"ports-follow.test"}, Secured: true}
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}
	for _, move := range []struct {
		http, https, oldHTTP, oldHTTPS int
		want                           string
	}{
		{18080, 18443, 80, 443, "https://ports-follow.test:18443"},
		{80, 443, 18080, 18443, "https://ports-follow.test"},
	} {
		if err := saveNginxPorts(move.http, move.https); err != nil {
			t.Fatal(err)
		}
		followNginxPorts(move.oldHTTP, move.oldHTTPS)
		got, err := os.ReadFile(env)
		if err != nil {
			t.Fatal(err)
		}
		if want := "APP_URL=" + move.want + "\nOTHER_URL=https://elsewhere.test\n"; string(got) != want {
			t.Errorf("env is\n%swant\n%s", got, want)
		}
	}
}

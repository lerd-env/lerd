package cli

import (
	"errors"
	"fmt"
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
	prevList, prevRunning, prevApply := portsListFn, portsNginxRunningFn, portsApplyFn
	t.Cleanup(func() { portsListFn, portsNginxRunningFn, portsApplyFn = prevList, prevRunning, prevApply })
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

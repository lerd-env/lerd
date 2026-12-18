package cli

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

const herdOn80 = "LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:((\"nginx\",pid=1))\n"

func nginxConflict(port string) PortCheck { return PortCheck{port, "nginx", podman.WebServerUnit} }

func TestInstallPortFlags(t *testing.T) {
	for _, tc := range []struct {
		name, listening string
		args            []string
		want            *nginxPair
		wantErr         string
		installed       bool
	}{
		{name: "no flags leave the ports alone"},
		{name: "both", args: []string{"--http-port", "18080", "--https-port", "18443"}, want: &nginxPair{18080, 18443}},
		{name: "one keeps the other as it is", args: []string{"--https-port", "18443"}, want: &nginxPair{80, 18443}},
		{name: "the same port twice", args: []string{"--http-port", "18080", "--https-port", "18080"}, wantErr: "two different ports"},
		{name: "the other's port", args: []string{"--http-port", "443"}, wantErr: "two different ports"},
		{name: "zero", args: []string{"--http-port", "0"}, wantErr: "invalid port"},
		{name: "out of range", args: []string{"--https-port", "70000"}, wantErr: "invalid port"},
		{name: "taken", listening: strings.ReplaceAll(herdOn80, ":80 ", ":18080 "), args: []string{"--http-port", "18080"}, wantErr: "18080 is already in use"},
		{name: "a taken port it leaves alone is only warned about", listening: herdOn80, args: []string{"--https-port", "18443"}, want: &nginxPair{80, 18443}},
		{name: "an installed lerd moves with its own command", installed: true, args: []string{"--http-port", "18080"}, wantErr: "lerd nginx:ports 18080 443"},
		{name: "a script run again on an installed lerd", installed: true, args: []string{"--http-port", "80", "--https-port", "443"}, want: &nginxPair{80, 443}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeNginxPorts(t, tc.listening, false)
			if tc.installed {
				writeInstalledVersion("2.0.0")
			}
			cmd := NewInstallCmd()
			if err := cmd.ParseFlags(tc.args); err != nil {
				t.Fatal(err)
			}
			got, err := installPortFlags(cmd)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestOfferHighPorts(t *testing.T) {
	dns := PortCheck{"5300", "dns", "lerd-dns"}
	for _, tc := range []struct {
		name          string
		conflicts     []PortCheck
		portList      string
		yes, answered bool
		want          *nginxPair
		question      string
	}{
		{name: "free ports ask nothing"},
		{name: "a busy DNS port has nothing to offer", conflicts: []PortCheck{dns}},
		{name: "yes", conflicts: []PortCheck{nginxConflict("80"), nginxConflict("443")}, portList: herdOn80, yes: true, answered: true, want: &nginxPair{18080, 18443}, question: "https://myapp.test:18443"},
		{name: "no keeps 80 and 443", conflicts: []PortCheck{nginxConflict("80")}, portList: herdOn80, answered: true, question: "18080 and 18443"},
		{name: "no terminal", conflicts: []PortCheck{nginxConflict("80")}, portList: herdOn80, question: "18080"},
		{name: "a pair with a taken port is passed over", conflicts: []PortCheck{nginxConflict("443")}, portList: strings.ReplaceAll(herdOn80, ":80 ", ":18443 "), yes: true, answered: true, want: &nginxPair{18081, 18444}, question: "18081 and 18444"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := ""
			got := offerHighPorts(tc.conflicts, tc.portList, func(q string, defaultYes bool) (bool, bool) {
				if defaultYes {
					t.Error("Enter has to keep the ports")
				}
				asked = q
				return tc.yes, tc.answered
			})
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
			if (asked == "") != (tc.question == "") || !strings.Contains(asked, tc.question) {
				t.Errorf("asked %q, want one naming %q", asked, tc.question)
			}
		})
	}
}

// A dev server that is not running yet still owns its port, so it is not offered.
func TestFreeHighPorts_PassesOverLerdsOwnPorts(t *testing.T) {
	fakeNginxPorts(t, "", false)
	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{{Name: "shop", Path: t.TempDir(), DevServerPort: 18443}}}); err != nil {
		t.Fatal(err)
	}
	if got, want := freeHighPorts(""), (nginxPair{18081, 18444}); got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Moving off a busy port settles that conflict, so a later nginx failure must not
// blame it. The DNS port and one the pair still uses stay.
func TestWithoutMovedPorts(t *testing.T) {
	dns := PortCheck{"5300", "dns", "lerd-dns"}
	conflicts := []PortCheck{nginxConflict("80"), nginxConflict("443"), dns}
	if got := withoutMovedPorts(conflicts, nil); len(got) != 3 {
		t.Errorf("no move dropped some: %v", got)
	}
	if got, want := withoutMovedPorts(conflicts, &nginxPair{80, 18443}), []PortCheck{nginxConflict("80"), dns}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// A config.yaml makes the next run skip the DNS question, so a first install cut
// short at any later step has to leave that answer, ports chosen or not.
func TestSaveInstallChoices_KeepsTheDNSAnswerOfAFirstInstall(t *testing.T) {
	high := &nginxPair{18080, 18443}
	for _, tc := range []struct {
		name           string
		ports          *nginxPair
		first, wantDNS bool
		saved          bool
		enabled        bool
		tld            string
	}{
		{"first install without DNS", high, true, false, true, false, "localhost"},
		{"first install with DNS", high, true, true, true, true, "test"},
		{"first install on the usual ports", nil, true, false, true, false, "localhost"},
		{"a later run leaves DNS to the steps below it", high, false, false, true, true, "test"},
		{"a later run with nothing chosen writes nothing", nil, false, false, false, true, "test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			if err := saveInstallChoices(tc.ports, tc.first, tc.wantDNS); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(config.GlobalConfigFile()); (err == nil) != tc.saved {
				t.Errorf("config written = %v, want %v", err == nil, tc.saved)
			}
			cfg, err := config.LoadGlobal()
			if err != nil {
				t.Fatal(err)
			}
			want := nginxPair{80, 443}
			if tc.ports != nil {
				want = *tc.ports
			}
			if got := (nginxPair{cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort}); got != want {
				t.Errorf("ports = %v, want %v", got, want)
			}
			if cfg.DNS.Enabled != tc.enabled || cfg.DNS.TLD != tc.tld {
				t.Errorf("dns = %v .%s, want %v .%s", cfg.DNS.Enabled, cfg.DNS.TLD, tc.enabled, tc.tld)
			}
		})
	}
}

func TestReadYesNo_EnterTakesTheDefault(t *testing.T) {
	for in, want := range map[string]bool{"\n": false, "n\n": false, "what\n": false, "y\n": true, "YES\n": true} {
		if yes, answered := readYesNo(strings.NewReader(in), false); yes != want || !answered {
			t.Errorf("%q = %v, %v", in, yes, answered)
		}
	}
	if _, answered := readYesNo(strings.NewReader(""), false); answered {
		t.Error("EOF counted as an answer")
	}
}

// An install that stopped early leaves a config.yaml, which alone does not mean
// lerd was ever installed here.
func TestMayOfferHighPorts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := saveNginxPorts(80, 443); err != nil {
		t.Fatal(err)
	}
	if !mayOfferHighPorts(false) {
		t.Error("a first install with a config.yaml was not asked")
	}
	if mayOfferHighPorts(true) {
		t.Error("an update was asked")
	}
	writeInstalledVersion("2.0.0")
	if mayOfferHighPorts(false) {
		t.Error("a reinstall was asked")
	}
}

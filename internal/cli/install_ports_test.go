package cli

import (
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeNginxPorts(t, tc.listening, false)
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

// Saving writes config.yaml, whose presence makes the next run skip the DNS
// question, so a first install cut short at sudo has to leave that answer too.
func TestSaveInstallPorts_KeepsTheDNSAnswerOfAFirstInstall(t *testing.T) {
	for _, tc := range []struct {
		name           string
		first, wantDNS bool
		enabled        bool
		tld            string
	}{
		{"first install without DNS", true, false, false, "localhost"},
		{"first install with DNS", true, true, true, "test"},
		{"a later run leaves DNS to the steps below it", false, false, true, "test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			if err := saveInstallPorts(nginxPair{18080, 18443}, tc.first, tc.wantDNS); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.LoadGlobal()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Nginx.HTTPPort != 18080 || cfg.Nginx.HTTPSPort != 18443 {
				t.Errorf("ports = %d and %d", cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort)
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

// install.sh saves its notification question before lerd install runs, so a
// config.yaml alone does not mean lerd was ever installed here.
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

// Reinstalling on other ports has to carry the sites' URLs, as nginx:ports does.
func TestFollowInstallPorts(t *testing.T) {
	old := nginxPair{80, 443}
	for _, tc := range []struct {
		name  string
		ports *nginxPair
		want  []nginxPair
	}{
		{"no ports chosen", nil, nil},
		{"the ports it already had", &nginxPair{80, 443}, nil},
		{"one moved", &nginxPair{80, 18443}, []nginxPair{old}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeNginxPorts(t, "", false)
			var from []nginxPair
			portsFollowFn = func(h, s int) { from = append(from, nginxPair{h, s}) }
			followInstallPorts(tc.ports, old)
			if !reflect.DeepEqual(from, tc.want) {
				t.Errorf("moved from %v, want %v", from, tc.want)
			}
		})
	}
}

package nginx

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

const listeningConf = `server {
    listen 80 default_server;
    listen [::]:80 default_server;
}
server {
    listen 443 ssl;
    listen [::]:443 ssl;
    proxy_set_header X-Forwarded-Port $server_port;
}
`

func moveNginxPorts(t *testing.T, http, https int) {
	t.Helper()
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort = http, https
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
}

// A container asking for https://myapp.test:18443 reaches nginx's container
// directly, past the published port, so nginx has to answer there as well.
func TestContainerForm_AlsoListensOnMovedPorts(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if got := string(asHost([]byte(listeningConf))); got != listeningConf {
		t.Errorf("default ports should leave the config as it is:\n%s", got)
	}
	moveNginxPorts(t, 18080, 18443)
	got := string(asHost([]byte(listeningConf)))
	for _, want := range []string{
		"listen 80 default_server;", "listen 18080 default_server;", "listen [::]:18080 default_server;",
		"listen 443 ssl;", "listen 18443 ssl;", "listen [::]:18443 ssl;", "X-Forwarded-Port $lerd_public_port;",
	} {
		if strings.Count(got, want) != 1 {
			t.Errorf("want %q once:\n%s", want, got)
		}
	}
	if again := string(asHost([]byte(got))); again != got {
		t.Errorf("applying it twice changed it:\n%s", again)
	}
	// On the host the extra listen would answer on every interface.
	if host := string(hostForm([]byte(got))); strings.Contains(host, "listen 18443") || strings.Count(host, "127.0.0.1:18443") != 1 {
		t.Errorf("host form kept the container's extra listen:\n%s", host)
	}
}

// The app is told the port the browser used, whichever way the request came in.
func TestForwardedConf_MapsThePublicPortInTheContainer(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	moveNginxPorts(t, 18080, 18443)
	if err := EnsureForwardedConf(); err != nil {
		t.Fatal(err)
	}
	got := readConf(t, config.NginxConfD()+"/_forwarded.conf")
	for _, want := range []string{"map ${server_port} $lerd_public_port", "80 18080;", "443 18443;"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
}

// An app builds its links from the host it is told, so that one names the moved
// port, while SERVER_NAME stays a bare name.
func TestPublicHost_NamesTheMovedPort(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := EnsureForwardedConf(); err != nil {
		t.Fatal(err)
	}
	got := readConf(t, config.NginxConfD()+"/_forwarded.conf")
	for _, want := range []string{"$host$lerd_port_suffix;", `default ":$lerd_public_port";`, `80 "";`, `443 "";`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	moveNginxPorts(t, 18080, 18443)
	vhost := []byte("fastcgi_param HTTP_HOST $real_forwarded_host;\nfastcgi_param SERVER_NAME $real_forwarded_host;\n")
	want := "fastcgi_param HTTP_HOST $real_forwarded_host;\nfastcgi_param SERVER_NAME $lerd_server_name;"
	if form := string(hostForm(vhost)); form != want+"\n" {
		t.Errorf("host form is\n%s", form)
	}
	// The container's fastcgi_params is the image's, so the vhost sets the port.
	if form := string(asHost(vhost)); form != want+" fastcgi_param SERVER_PORT $lerd_public_port;\n" {
		t.Errorf("container form is\n%s", form)
	}
}

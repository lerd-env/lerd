package nginx

import (
	"bytes"
	"embed"
	"fmt"
	"path/filepath"
	"regexp"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/pfredirect"
)

// hostFiles are what the nginx image carries beside nginx.conf and the host's
// nginx reads from lerd's own directory instead, taken from Homebrew's nginx.
//
//go:embed hostfiles/mime.types hostfiles/fastcgi_params
var hostFiles embed.FS

// ensureHostFiles writes them beside nginx.conf, where `include fastcgi_params`
// resolves for an nginx started with lerd's config.
func ensureHostFiles() error {
	for _, name := range []string{"mime.types", "fastcgi_params"} {
		b, err := hostFiles.ReadFile("hostfiles/" + name)
		if err != nil {
			return err
		}
		if err := writeConf(filepath.Join(config.NginxDir(), name), b); err != nil {
			return err
		}
	}
	return nil
}

// The port forward relays IPv4 only, so the IPv6 listens have nothing to bind.
var ipv6Listen = regexp.MustCompile(`(?m)^[ \t]*listen \[::\]:(80|443)\b[^;\n]*;\n`)

var containerListen = regexp.MustCompile(`\blisten (80|443)\b`)

// hostForm turns a config rendered for the lerd-nginx container into the one the
// host's nginx reads: the folders mounted at /etc/nginx, loopback ports in place
// of 80 and 443, and loopback for the host gateway. Applying it twice is a no-op.
func hostForm(conf []byte) []byte {
	httpPort, httpsPort := config.NginxPorts()
	lan := false
	if cfg, err := config.LoadGlobal(); err == nil {
		lan = cfg.LAN.Exposed
	}
	conf = movedListen.ReplaceAll(conf, nil)
	conf = ipv6Listen.ReplaceAll(conf, nil)
	conf = containerListen.ReplaceAllFunc(conf, func(m []byte) []byte {
		port := httpsPort
		if bytes.HasSuffix(m, []byte("80")) {
			port = httpPort
		}
		return []byte("listen " + hostListen(port, lan))
	})
	for _, p := range [][2]string{
		{"/etc/nginx/certs", filepath.Join(config.CertsDir(), "sites")},
		{"/etc/nginx/custom.d", config.NginxCustomD()},
		{"/etc/nginx/conf.d", config.NginxConfD()},
		{"/etc/nginx/http.d", config.NginxHttpD()},
		{"/etc/nginx/mime.types", filepath.Join(config.NginxDir(), "mime.types")},
		{hostGateway, "127.0.0.1"},
		{"user root;\n", ""},
		{"worker_processes auto;", fmt.Sprintf("worker_processes %d;", hostNginxWorkers)},
		{"pid /tmp/nginx.pid;", "pid " + filepath.Join(config.RunDir(), "nginx.pid") + ";"},
		{"$server_port", "$lerd_public_port"},
		{sharedServerName, bareServerName},
	} {
		conf = bytes.ReplaceAll(conf, []byte(p[0]), []byte(p[1]))
	}
	return conf
}

// hostListen is where the host's nginx listens for a public port: the loopback
// one the forward relays to, which keeps 80 and 443 on the LAN itself, or the
// port itself, on every interface only when LAN exposure is on.
func hostListen(public int, lan bool) string {
	if port := hostListenPort(public); port != public || !lan {
		return fmt.Sprintf("127.0.0.1:%d", port)
	}
	return fmt.Sprint(public)
}

// hostListenPort is the loopback port the forward relays a public one to, or
// the public port itself when it is not forwarded.
func hostListenPort(public int) int {
	for _, p := range pfredirect.Ports() {
		if p == public {
			return pfredirect.Target(p)
		}
	}
	return public
}

// $real_forwarded_host names a moved port, as a Host header does. SERVER_NAME is
// a name alone, so off the default ports it reads its own variable.
const (
	sharedServerName = "SERVER_NAME $real_forwarded_host;"
	bareServerName   = "SERVER_NAME $lerd_server_name;"
)

// movedMark ends the listens publishedForm adds, so it and hostForm can find them.
const movedMark = " # the port nginx is published on"

var (
	movedListen  = regexp.MustCompile(`(?m)^.*` + regexp.QuoteMeta(movedMark) + `\n`)
	standardPort = regexp.MustCompile(`(?m)^([ \t]*listen (?:\[::\]:)?)(80|443)(\b[^;\n]*;)\n`)
)

// publishedForm makes container nginx answer on a moved public port too. Other
// containers resolve a site straight to it, past the published port, so the
// site's one address has to work there as well. Applying it twice is a no-op.
func publishedForm(conf []byte) []byte {
	conf = movedListen.ReplaceAll(conf, nil)
	httpPort, httpsPort := config.NginxPorts()
	if httpPort == 80 && httpsPort == 443 {
		return conf
	}
	conf = standardPort.ReplaceAllFunc(conf, func(line []byte) []byte {
		m := standardPort.FindSubmatch(line)
		public := httpPort
		if string(m[2]) == "443" {
			public = httpsPort
		}
		// 80 and 443 already have a listen of their own in the container.
		if public == 80 || public == 443 {
			return line
		}
		return fmt.Appendf(bytes.Clone(line), "%s%d%s%s\n", m[1], public, m[3], movedMark)
	})
	conf = bytes.ReplaceAll(conf, []byte("$server_port"), []byte("$lerd_public_port"))
	// The image's own fastcgi_params still says 443, so the port is set after it.
	return bytes.ReplaceAll(conf, []byte(sharedServerName), []byte(bareServerName+" fastcgi_param SERVER_PORT $lerd_public_port;"))
}

// asHost gives conf the form the nginx serving it reads: hostForm when nginx runs
// on the host, publishedForm otherwise.
func asHost(conf []byte) []byte {
	if !OnHost() {
		return publishedForm(conf)
	}
	return hostForm(conf)
}

// writeConf writes one of lerd's generated nginx configs in the form the nginx
// serving it reads. A user's own overrides are written as they are, elsewhere.
func writeConf(path string, conf []byte) error {
	return WriteFileAtomic(path, asHost(conf), 0644)
}

// publicPortMap gives $lerd_public_port, the port a client reached: nginx's own
// is the loopback one behind the forward, or the container's behind its publish.
// $lerd_port_suffix is what a Host header adds for it. ${server_port} is the same variable, spelt so the two forms leave it alone.
func publicPortMap() string {
	httpPort, httpsPort := config.NginxPorts()
	httpListen, httpsListen := 80, 443
	if OnHost() {
		httpListen, httpsListen = hostListenPort(httpPort), hostListenPort(httpsPort)
	}
	return fmt.Sprintf("map ${server_port} $lerd_public_port {\n    default ${server_port};\n    %d %d;\n    %d %d;\n}\n",
		httpListen, httpPort, httpsListen, httpsPort) + `
map $lerd_public_port $lerd_port_suffix {
    default ":$lerd_public_port";
    80 "";
    443 "";
}

map $http_x_forwarded_host $lerd_server_name {
    default $http_x_forwarded_host;
    ""      $host;
}
`
}

package nginx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func writeCompiledFramework(t *testing.T, build string) {
	t.Helper()
	fwDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(fwDir, 0o755); err != nil {
		t.Fatal(err)
	}
	def := "name: compiled\nlabel: Compiled\npublic_dir: .\ndev_server:\n  command: cargo run\n  port: 3000\n" + build
	if err := os.WriteFile(filepath.Join(fwDir, "compiled.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
}

const compiledBuild = "  build:\n    command: cargo build\n    watch: [src]\n"

func assertBuildPage(t *testing.T, content, sitePath string) {
	t.Helper()
	for _, want := range []string{
		"error_page 502 504 = @lerd_build;",
		"location @lerd_build {",
		"rewrite ^ " + BuildPagePath + "? break;",
		`proxy_set_header X-Lerd-Build-Path "` + sitePath + `";`,
		// lerd-ui tells a dropped request from a server that is down by
		// dialling the port nginx failed on.
		"proxy_set_header X-Lerd-Build-Upstream " + hostProxyUpstream() + ":",
		"proxy_set_header X-Lerd-Build-Status $upstream_status;",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("missing %q in:\n%s", want, content)
		}
	}
	// nginx refuses a URI on proxy_pass inside a named location and the
	// whole reload fails, so the rewrite alone may carry the path.
	block := content[strings.Index(content, "location @lerd_build {"):]
	pass := strings.TrimSuffix(strings.Fields(block[strings.Index(block, "proxy_pass "):])[1], ";")
	if strings.HasPrefix(pass, "http://unix:") {
		if !strings.HasSuffix(pass, ":") {
			t.Errorf("proxy_pass %s carries a URI", pass)
		}
	} else if strings.Contains(strings.TrimPrefix(pass, "http://"), "/") {
		t.Errorf("proxy_pass %s carries a URI", pass)
	}
	// Only nginx's own failure to reach the server gets the page: an app's
	// own 502 must reach the client untouched.
	if strings.Contains(content, "proxy_intercept_errors on;") {
		t.Errorf("intercepting the app's errors would hide its own 502:\n%s", content)
	}
}

func TestHostProxyVhost_servesTheBuildPageWhileACompiledServerIsDown(t *testing.T) {
	confD := setupConfD(t)
	writeCompiledFramework(t, compiledBuild)
	path := t.TempDir()
	site := config.Site{Name: "rs", Domains: []string{"rs.test"}, Path: path, HostPort: 3000, Framework: "compiled"}

	if err := GenerateHostProxyVhost(site); err != nil {
		t.Fatal(err)
	}
	assertBuildPage(t, readConf(t, filepath.Join(confD, "rs.test.conf")), path)

	if err := GenerateHostProxySSLVhost(site); err != nil {
		t.Fatal(err)
	}
	assertBuildPage(t, readConf(t, filepath.Join(confD, "rs.test-ssl.conf")), path)
}

// lerd-ui reads the definition when the page is asked for, so a store update
// that adds a build step reaches a vhost written before it.
func TestHostProxyVhost_handsTheErrorToLerdUIWhateverTheDefinitionSays(t *testing.T) {
	confD := setupConfD(t)
	writeCompiledFramework(t, "")
	path := t.TempDir()
	site := config.Site{Name: "rs", Domains: []string{"rs.test"}, Path: path, HostPort: 3000, Framework: "compiled"}
	if err := GenerateHostProxyVhost(site); err != nil {
		t.Fatal(err)
	}
	assertBuildPage(t, readConf(t, filepath.Join(confD, "rs.test.conf")), path)
}

func TestHostProxyVhost_aPathNginxWouldExpandKeepsItsOwn502(t *testing.T) {
	confD := setupConfD(t)
	path := filepath.Join(t.TempDir(), "my$app")
	site := config.Site{Name: "rs", Domains: []string{"rs.test"}, Path: path, HostPort: 3000}
	if err := GenerateHostProxyVhost(site); err != nil {
		t.Fatal(err)
	}
	if content := readConf(t, filepath.Join(confD, "rs.test.conf")); strings.Contains(content, "@lerd_build") {
		t.Errorf("a $ in the path would be read as an nginx variable:\n%s", content)
	}
}

func TestWorktreeHostProxyVhost_servesTheBuildPageForItsOwnCheckout(t *testing.T) {
	confD := setupConfD(t)
	writeCompiledFramework(t, compiledBuild)
	parent := t.TempDir()
	if err := config.AddSite(config.Site{Name: "rs", Domains: []string{"rs.test"}, Path: parent, HostPort: 3000, Framework: "compiled"}); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(t.TempDir(), "rs-feature")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := GenerateWorktreeHostProxyVhostFor("feature.rs.test", wt, "rs.test", 3001, false, false); err != nil {
		t.Fatal(err)
	}
	assertBuildPage(t, readConf(t, filepath.Join(confD, "feature.rs.test.conf")), wt)
}

// A request held on the socket waits for a short rebuild instead of being
// cut at the site's minute; a server that binds for itself gains nothing.
func TestHostProxyVhost_aServerOnAHeldSocketWaitsThroughARebuild(t *testing.T) {
	confD := setupConfD(t)
	writeCompiledFramework(t, compiledBuild+"  socket: inherit\n")
	site := config.Site{Name: "rs", Domains: []string{"rs.test"}, Path: t.TempDir(), HostPort: 3000, Framework: "compiled"}
	if err := GenerateHostProxyVhost(site); err != nil {
		t.Fatal(err)
	}
	content := readConf(t, filepath.Join(confD, "rs.test.conf"))
	for _, want := range []string{"proxy_read_timeout 120s;", "proxy_connect_timeout 75s;"} {
		if !strings.Contains(content, want) {
			t.Errorf("missing %q in:\n%s", want, content)
		}
	}

	writeCompiledFramework(t, compiledBuild)
	if err := GenerateHostProxyVhost(site); err != nil {
		t.Fatal(err)
	}
	content = readConf(t, filepath.Join(confD, "rs.test.conf"))
	if strings.Contains(content, "proxy_connect_timeout") || !strings.Contains(content, "proxy_read_timeout 60s;") {
		t.Errorf("a server that binds for itself keeps the site's timeout:\n%s", content)
	}
}

// A request to a site whose server is down was logged as nginx's 502 before
// the page existed; it stays logged, so it still counts as the site's activity.
func TestHostProxyVhost_theBuildPageIsStillLogged(t *testing.T) {
	confD := setupConfD(t)
	writeCompiledFramework(t, compiledBuild)
	site := config.Site{Name: "rs", Domains: []string{"rs.test"}, Path: t.TempDir(), HostPort: 3000, Framework: "compiled"}
	if err := GenerateHostProxyVhost(site); err != nil {
		t.Fatal(err)
	}
	content := readConf(t, filepath.Join(confD, "rs.test.conf"))
	block := content[strings.Index(content, "location @lerd_build {"):]
	block = block[:strings.Index(block, "}")]
	if strings.Contains(block, "access_log off") {
		t.Errorf("the build page hides the request from the access log:\n%s", block)
	}
}

const reverbWorker = `workers:
  reverb:
    command: go run . reverb:start
    host: true
    proxy:
      path: /app
      paths: [/app, /apps]
      port_env_key: REVERB_SERVER_PORT
      default_port: 8080
      upstream: host
`

// A dev-server site runs its workers on the host too, so a worker's server
// (Reverb) and Vite are routed on its domain the way a PHP site's are.
func TestHostProxyVhost_routesWorkerServersAndViteOnTheSiteDomain(t *testing.T) {
	confD := setupConfD(t)
	writeCompiledFramework(t, compiledBuild+reverbWorker)
	path := t.TempDir()
	_ = os.MkdirAll(filepath.Join(path, "node_modules", "vite"), 0o755)
	_ = os.WriteFile(filepath.Join(path, ".env"), []byte("REVERB_SERVER_PORT=8090\n"), 0o644)
	site := config.Site{Name: "gl", Domains: []string{"gl.test"}, Path: path, HostPort: 8000, Framework: "compiled", DevServerPort: 5180}

	for _, gen := range []struct {
		name string
		run  func(config.Site) error
		file string
	}{{"http", GenerateHostProxyVhost, "gl.test.conf"}, {"ssl", GenerateHostProxySSLVhost, "gl.test-ssl.conf"}} {
		if err := gen.run(site); err != nil {
			t.Fatal(err)
		}
		content := readConf(t, filepath.Join(confD, gen.file))
		for _, want := range []string{
			"location ~ ^/app(/|$) {",
			"location ~ ^/apps(/|$) {",
			"proxy_pass http://" + hostProxyUpstream() + ":8090;",
			"location ^~ /@lerd-vite/ {",
			"proxy_pass http://" + hostProxyUpstream() + ":5180;",
		} {
			if !strings.Contains(content, want) {
				t.Errorf("%s: missing %q in:\n%s", gen.name, want, content)
			}
		}
		// The app's own location still takes everything else.
		if !strings.Contains(content, "proxy_pass http://"+hostProxyUpstream()+":8000;") {
			t.Errorf("%s: the app lost its location:\n%s", gen.name, content)
		}
	}
}

func TestWorktreeHostProxyVhost_routesItsOwnVite(t *testing.T) {
	confD := setupConfD(t)
	writeCompiledFramework(t, compiledBuild)
	parent := t.TempDir()
	wt := filepath.Join(t.TempDir(), "gl-feature")
	_ = os.MkdirAll(filepath.Join(wt, "node_modules", "vite"), 0o755)
	if err := config.AddSite(config.Site{Name: "gl", Domains: []string{"gl.test"}, Path: parent, HostPort: 8000, Framework: "compiled", WorktreeDevPorts: map[string]int{"gl-feature": 5181}}); err != nil {
		t.Fatal(err)
	}
	if err := GenerateWorktreeHostProxyVhostFor("feature.gl.test", wt, "gl.test", 8001, false, false); err != nil {
		t.Fatal(err)
	}
	content := readConf(t, filepath.Join(confD, "feature.gl.test.conf"))
	if !strings.Contains(content, "location ^~ /@lerd-vite/ {") || !strings.Contains(content, ":5181;") {
		t.Errorf("the worktree's vite is not routed:\n%s", content)
	}
}

func TestHostProxyVhost_noWorkerOrViteNoExtraLocations(t *testing.T) {
	confD := setupConfD(t)
	writeCompiledFramework(t, compiledBuild)
	site := config.Site{Name: "gl", Domains: []string{"gl.test"}, Path: t.TempDir(), HostPort: 8000, Framework: "compiled"}
	if err := GenerateHostProxyVhost(site); err != nil {
		t.Fatal(err)
	}
	content := readConf(t, filepath.Join(confD, "gl.test.conf"))
	if strings.Contains(content, "@lerd-vite") || strings.Contains(content, "location ~ ^/") {
		t.Errorf("unexpected locations:\n%s", content)
	}
}

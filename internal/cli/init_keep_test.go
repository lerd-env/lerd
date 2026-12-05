package cli

import (
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Re-running init answers only the port and the Containerfile, so everything
// else the project set under container: has to come through untouched.
func TestContainerConfigFor_keepsWhatInitDoesNotAsk(t *testing.T) {
	prev := &config.ContainerConfig{Port: 3000, Containerfile: "Dockerfile", BuildContext: "docker", Target: "development", SSL: true, TrustCA: true}
	got := containerConfigFor(prev, 8080, "")
	want := config.ContainerConfig{Port: 8080, BuildContext: "docker", Target: "development", SSL: true, TrustCA: true}
	if *got != want {
		t.Errorf("container = %+v, want %+v", *got, want)
	}
	if prev.Port != 3000 || prev.Containerfile != "Dockerfile" {
		t.Errorf("the project's own section was changed: %+v", *prev)
	}
	if got := containerConfigFor(nil, 8080, "Containerfile.dev"); *got != (config.ContainerConfig{Port: 8080, Containerfile: "Containerfile.dev"}) {
		t.Errorf("first run: container = %+v", *got)
	}
}

// The same goes for a dev server's proxy: block, where init asks for the
// command and port and nothing else.
func TestKeepProxySettings_carriesWhatInitDoesNotAsk(t *testing.T) {
	off := false
	p := proxyConfigFor(&config.FrameworkDevServer{PortEnvKey: "BIND_PORT", HostEnvKey: "BIND_HOST"}, "npm run dev", 5173)
	keepProxySettings(p, &config.ProxyConfig{Command: "old", Port: 3000, SSL: true, PortEnvKey: "VITE_PORT", InjectHost: &off})
	if p.Command != "npm run dev" || p.Port != 5173 {
		t.Errorf("proxy = %+v, want the answered command and port", p)
	}
	if !p.SSL || p.PortEnvKey != "VITE_PORT" || p.HostEnvKey != "" || p.InjectHost != &off {
		t.Errorf("proxy = %+v, want ssl, the env keys and inject_host from the project", p)
	}

	first := proxyConfigFor(&config.FrameworkDevServer{PortEnvKey: "BIND_PORT"}, "npm run dev", 5173)
	keepProxySettings(first, nil)
	if first.PortEnvKey != "BIND_PORT" {
		t.Errorf("first run: proxy = %+v, want the framework's variables", first)
	}
}

// The dashboard's answers path kept the build settings but lost trust_ca.
func TestProjectConfigFromAnswersKeepsTheContainersTrustCA(t *testing.T) {
	setNodeManaged(t, false)
	defaults := &config.ProjectConfig{Container: &config.ContainerConfig{Port: 3000, BuildContext: "docker", TrustCA: true}}
	cfg, err := projectConfigFromAnswers(t.TempDir(), defaults, ProjectAnswers{Kind: ProjectKindContainer, ContainerPort: 8080}, true)
	if err != nil {
		t.Fatal(err)
	}
	if c := cfg.Container; c == nil || c.Port != 8080 || !c.TrustCA || c.BuildContext != "docker" {
		t.Errorf("container = %+v, want port 8080 with trust_ca and build_context kept", cfg.Container)
	}
}

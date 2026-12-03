package config

import (
	"os"
	"path/filepath"
	"testing"
)

func projectProxyFixture(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(StoreFrameworksDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	def := "name: lgo\nversion: \"0\"\ndev_server:\n  command: go run .\n  port: 8000\n  port_env_key: SERVER_PORT\n  host_env_key: SERVER_HOST\n"
	if err := os.WriteFile(filepath.Join(StoreFrameworksDir(), "lgo@0.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
	return t.TempDir()
}

// A project of a framework that declares its dev server needs no proxy block.
func TestProjectProxy_comesFromTheDefinitionWithoutABlock(t *testing.T) {
	dir := projectProxyFixture(t)
	p := ProjectProxy(dir, &ProjectConfig{Framework: "lgo"})
	if p == nil || p.Command != "go run ." || p.Port != 8000 || p.PortEnvKey != "SERVER_PORT" || p.HostEnvKey != "SERVER_HOST" {
		t.Fatalf("got %+v", p)
	}
}

// A block only overrides: what it leaves out still comes from the definition.
func TestProjectProxy_aBlockOverridesOnlyWhatItSets(t *testing.T) {
	dir := projectProxyFixture(t)
	p := ProjectProxy(dir, &ProjectConfig{Framework: "lgo", Proxy: &ProxyConfig{Command: "air"}})
	if p == nil || p.Command != "air" || p.Port != 8000 || p.PortEnvKey != "SERVER_PORT" || p.HostEnvKey != "SERVER_HOST" {
		t.Fatalf("got %+v", p)
	}
	p = ProjectProxy(dir, &ProjectConfig{Framework: "lgo", Proxy: &ProxyConfig{Command: "air", Port: 9000, PortEnvKey: "PORT"}})
	if p.Port != 9000 || p.PortEnvKey != "PORT" {
		t.Fatalf("an override was replaced: %+v", p)
	}
}

// An empty command in a block is a proxy to a server the user starts.
func TestProjectProxy_keepsAProxyOnlyBlockProxyOnly(t *testing.T) {
	dir := projectProxyFixture(t)
	p := ProjectProxy(dir, &ProjectConfig{Framework: "lgo", Proxy: &ProxyConfig{Port: 8100}})
	if p == nil || p.Command != "" || p.Port != 8100 {
		t.Fatalf("got %+v", p)
	}
}

func TestProjectProxy_noneForAContainerOrAFrameworkWithoutADevServer(t *testing.T) {
	dir := projectProxyFixture(t)
	if p := ProjectProxy(dir, &ProjectConfig{Framework: "lgo", Container: &ContainerConfig{Port: 80}}); p != nil {
		t.Fatalf("a container project got %+v", p)
	}
	if p := ProjectProxy(dir, &ProjectConfig{Framework: "nothing"}); p != nil {
		t.Fatalf("an unknown framework got %+v", p)
	}
	if p := ProjectProxy(dir, nil); p != nil {
		t.Fatalf("no project config got %+v", p)
	}
}

// A block written by hand for a framework lerd does not know stays as it is.
func TestProjectProxy_aBlockWithoutADefinitionStands(t *testing.T) {
	dir := projectProxyFixture(t)
	p := ProjectProxy(dir, &ProjectConfig{Proxy: &ProxyConfig{Command: "npm run dev", Port: 3000}})
	if p == nil || p.Command != "npm run dev" || p.Port != 3000 {
		t.Fatalf("got %+v", p)
	}
}

// A link can name a framework whose definition this machine has not pulled
// yet; it fetches it, where a unit start or a page reads disk only.
func TestProjectProxyForLink_fetchesADefinitionNotOnDiskYet(t *testing.T) {
	dir := projectProxyFixture(t)
	prev := frameworkFetchHook
	t.Cleanup(func() { frameworkFetchHook = prev })
	RegisterFrameworkFetchHook(func(name, _ string) (*Framework, error) {
		return &Framework{Name: name, DevServer: &FrameworkDevServer{Command: "cargo run", Port: 3000}}, nil
	})
	index := `{"frameworks":[{"name":"notyet","label":"Not Yet","versions":["1"],"latest":"1"}]}`
	if err := os.WriteFile(StoreIndexFile(), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := &ProjectConfig{Framework: "notyet", FrameworkVersion: "1"}
	if p := ProjectProxy(dir, proj); p != nil {
		t.Fatalf("the disk-only lookup fetched: %+v", p)
	}
	if p := ProjectProxyForLink(dir, proj); p == nil || p.Command != "cargo run" || p.Port != 3000 {
		t.Fatalf("link did not fetch the definition: %+v", p)
	}
}

package linker

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// testConfig is the global config the resolve tests link against: lerd manages
// DNS on the .test TLD, so secured decisions are reachable.
func testConfig() *config.GlobalConfig {
	cfg := &config.GlobalConfig{}
	cfg.DNS.TLD = "test"
	cfg.DNS.Enabled = true
	cfg.PHP.DefaultVersion = "8.3"
	cfg.Node.DefaultVersion = "22"
	return cfg
}

// projectDir creates a project directory named name, with the given .lerd.yaml
// body when one is wanted, and sandboxes the site registry and global config
// around it. The global config is written to disk because PHP detection falls
// back to reading it directly rather than to the config Resolve is handed.
func projectDir(t *testing.T, name, lerdYAML string) string {
	t.Helper()
	setupSitesYAML(t, "sites: []\n")
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	if err := os.MkdirAll(filepath.Join(cfgHome, "lerd"), 0755); err != nil {
		t.Fatal(err)
	}
	global := "php:\n  default_version: \"8.3\"\nnode:\n  default_version: \"22\"\ndns:\n  enabled: true\n  tld: test\n"
	if err := os.WriteFile(filepath.Join(cfgHome, "lerd", "config.yaml"), []byte(global), 0644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if lerdYAML != "" {
		if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(lerdYAML), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestResolve_plainProjectServesOverFPM(t *testing.T) {
	dir := projectDir(t, "myapp", "")

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Registered() {
		t.Fatalf("skipped unexpectedly: %s", plan.SkipDetail)
	}
	if plan.Mode != ModeFPM {
		t.Errorf("mode = %q, want %q", plan.Mode, ModeFPM)
	}
	if plan.Site.Name != "myapp" {
		t.Errorf("name = %q, want myapp", plan.Site.Name)
	}
	if !sliceEq(plan.Site.Domains, []string{"myapp.test"}) {
		t.Errorf("domains = %v, want [myapp.test]", plan.Site.Domains)
	}
	if plan.Site.PHPVersion != "8.3" {
		t.Errorf("php = %q, want 8.3", plan.Site.PHPVersion)
	}
}

func TestResolve_customContainerSkipsPHPDetection(t *testing.T) {
	dir := projectDir(t, "api", "container:\n  port: 3000\n  ssl: true\n")

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mode != ModeCustomContainer {
		t.Fatalf("mode = %q, want %q", plan.Mode, ModeCustomContainer)
	}
	if plan.Site.ContainerPort != 3000 || !plan.Site.ContainerSSL {
		t.Errorf("container port/ssl = %d/%v, want 3000/true", plan.Site.ContainerPort, plan.Site.ContainerSSL)
	}
	if plan.Site.PHPVersion != "" {
		t.Errorf("php = %q, want empty for a proxied container", plan.Site.PHPVersion)
	}
}

func TestResolve_hostProxyCarriesTheCommandForConsent(t *testing.T) {
	dir := projectDir(t, "web", "proxy:\n  port: 5173\n  command: npm run dev\n")

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mode != ModeHostProxy {
		t.Fatalf("mode = %q, want %q", plan.Mode, ModeHostProxy)
	}
	if plan.Site.HostPort != 5173 {
		t.Errorf("host port = %d, want 5173", plan.Site.HostPort)
	}
	if plan.ProxyCommand != "npm run dev" {
		t.Errorf("proxy command = %q, want %q", plan.ProxyCommand, "npm run dev")
	}
}

func writeUserFramework(t *testing.T, name string) {
	t.Helper()
	if err := os.MkdirAll(config.FrameworksDir(), 0755); err != nil {
		t.Fatal(err)
	}
	body := "name: " + name + "\nworkers:\n  queue:\n    command: node queue.js\n    host: true\n"
	if err := os.WriteFile(filepath.Join(config.FrameworksDir(), name+".yaml"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestResolve_proxiedSitesKeepTheFramework(t *testing.T) {
	modes := map[string]string{
		"proxy":     "proxy:\n  port: 3000\n  command: npm run dev\n",
		"container": "container:\n  port: 3000\n",
	}
	for name, yaml := range modes {
		t.Run(name, func(t *testing.T) {
			dir := projectDir(t, "api", "framework: acmejs\n"+yaml+"custom_workers:\n  mail:\n    command: node mail.js\n    host: true\n")
			writeUserFramework(t, "acmejs")
			plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
			if err != nil {
				t.Fatal(err)
			}
			if plan.Site.Framework != "acmejs" {
				t.Errorf("framework = %q, want acmejs", plan.Site.Framework)
			}
			if plan.Site.PHPVersion != "" {
				t.Errorf("php = %q, want empty", plan.Site.PHPVersion)
			}

			fw, ok := config.GetFrameworkForDir(plan.Site.Framework, dir)
			if !ok || fw.Workers["mail"].Command == "" || fw.Workers["queue"].Command == "" {
				t.Errorf("workers = %+v, want both the definition's queue and the project's mail", fw)
			}

			if err := config.AddSite(plan.Site); err != nil {
				t.Fatal(err)
			}
			again, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
			if err != nil {
				t.Fatal(err)
			}
			if again.Site.Framework != "acmejs" {
				t.Errorf("framework after a re-link = %q, want acmejs", again.Site.Framework)
			}
		})
		t.Run(name+" naming an unknown one", func(t *testing.T) {
			dir := projectDir(t, "ghost", "framework: ghostjs\n"+yaml)
			plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
			if err != nil {
				t.Fatal(err)
			}
			if plan.Site.Framework != "" {
				t.Errorf("framework = %q, want empty", plan.Site.Framework)
			}
		})
		t.Run(name+" without one", func(t *testing.T) {
			dir := projectDir(t, "plain", yaml)
			plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
			if err != nil {
				t.Fatal(err)
			}
			if plan.Site.Framework != "" {
				t.Errorf("framework = %q, want empty", plan.Site.Framework)
			}
		})
	}
}

func TestResolve_relinkKeepsAMovedPort(t *testing.T) {
	dir := projectDir(t, "api", "proxy:\n  port: 3000\n  command: npm run dev\n")
	moved := config.Site{Name: "api", Domains: []string{"api.test"}, Path: dir, HostPort: 3007, HostPortMovedFrom: 3000}
	if err := config.AddSite(moved); err != nil {
		t.Fatal(err)
	}
	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Site.HostPort != 3007 || plan.Site.HostPortMovedFrom != 3000 {
		t.Errorf("port %d from %d, want the moved port kept", plan.Site.HostPort, plan.Site.HostPortMovedFrom)
	}

	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("proxy:\n  port: 4000\n  command: npm run dev\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if plan, err = Resolve(dir, testConfig(), CLIPolicy("", false, nil)); err != nil {
		t.Fatal(err)
	}
	if plan.Site.HostPort != 4000 || plan.Site.HostPortMovedFrom != 0 {
		t.Errorf("port %d from %d, want the newly declared 4000", plan.Site.HostPort, plan.Site.HostPortMovedFrom)
	}
}

func TestResolve_containerWithoutPortIsCustomFPM(t *testing.T) {
	dir := projectDir(t, "legacy", "container:\n  containerfile: Containerfile.lerd\n")

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mode != ModeCustomFPM {
		t.Fatalf("mode = %q, want %q", plan.Mode, ModeCustomFPM)
	}
	if !plan.Site.IsCustomFPM() {
		t.Errorf("runtime = %q, want fpm-custom", plan.Site.Runtime)
	}
}

func TestResolve_frankenPHPIsHonouredWhenAnImageExists(t *testing.T) {
	dir := projectDir(t, "fast", "runtime: frankenphp\nruntime_worker: true\nphp_version: \"8.4\"\n")

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mode != ModeFrankenPHP {
		t.Fatalf("mode = %q, want %q", plan.Mode, ModeFrankenPHP)
	}
	if !plan.Site.RuntimeWorker {
		t.Error("runtime worker = false, want true")
	}
	if plan.FrankenPHPDeclined {
		t.Error("FrankenPHPDeclined = true, want false for a supported version")
	}
}

func TestResolve_frankenPHPFallsBackToFPMBelowTheImageFloor(t *testing.T) {
	dir := projectDir(t, "old", "runtime: frankenphp\nphp_version: \"8.1\"\n")

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mode != ModeFPM {
		t.Fatalf("mode = %q, want %q", plan.Mode, ModeFPM)
	}
	if !plan.FrankenPHPDeclined {
		t.Error("FrankenPHPDeclined = false, want true")
	}
	if plan.Site.Runtime != "" || plan.Site.RuntimeWorker {
		t.Errorf("runtime = %q worker = %v, want cleared", plan.Site.Runtime, plan.Site.RuntimeWorker)
	}
}

func TestResolve_securedNeedsTheCertsCapability(t *testing.T) {
	yaml := "secured: true\n"

	t.Run("granted", func(t *testing.T) {
		dir := projectDir(t, "shop", yaml)
		plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
		if err != nil {
			t.Fatal(err)
		}
		if !plan.Site.Secured {
			t.Error("secured = false, want true when the policy allows certs")
		}
	})

	t.Run("withheld", func(t *testing.T) {
		dir := projectDir(t, "shop", yaml)
		plan, err := Resolve(dir, testConfig(), WatcherPolicy())
		if err != nil {
			t.Fatal(err)
		}
		if plan.Site.Secured {
			t.Error("secured = true, want false when the policy withholds certs")
		}
	})
}

func TestResolve_watcherSkipsAnAlreadyRegisteredPath(t *testing.T) {
	dir := projectDir(t, "myapp", "")
	setupSitesYAML(t, "sites:\n  - name: myapp\n    domains:\n      - myapp.test\n    path: "+dir+"\n")

	plan, err := Resolve(dir, testConfig(), WatcherPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if plan.Skip != SkipRegistered {
		t.Fatalf("skip = %q, want %q", plan.Skip, SkipRegistered)
	}
	if plan.Registered() {
		t.Error("Registered() = true for a skipped plan")
	}
}

func TestResolve_relinkKeepsTheSamePathRegistered(t *testing.T) {
	dir := projectDir(t, "myapp", "")
	setupSitesYAML(t, "sites:\n  - name: myapp\n    domains:\n      - myapp.test\n    path: "+dir+"\n")

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Registered() {
		t.Fatalf("skipped unexpectedly: %s", plan.SkipDetail)
	}
	if plan.Site.Name != "myapp" {
		t.Errorf("name = %q, want myapp — a re-link keeps its name", plan.Site.Name)
	}
}

func TestResolve_explicitNameBecomesThePrimaryDomain(t *testing.T) {
	dir := projectDir(t, "myapp", "domains:\n  - alias\n")

	plan, err := Resolve(dir, testConfig(), CLIPolicy("chosen", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !sliceEq(plan.Site.Domains, []string{"chosen.test", "alias.test"}) {
		t.Errorf("domains = %v, want [chosen.test alias.test]", plan.Site.Domains)
	}
	if plan.Site.PrimaryDomain() != "chosen.test" {
		t.Errorf("primary = %q, want chosen.test", plan.Site.PrimaryDomain())
	}
}

func TestResolve_reportsDomainsAnotherSiteOwns(t *testing.T) {
	dir := projectDir(t, "myapp", "domains:\n  - taken\n  - free\n")
	setupSitesYAML(t, "sites:\n  - name: other\n    domains:\n      - taken.test\n    path: /projects/other\n")

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !sliceEq(plan.Site.Domains, []string{"free.test"}) {
		t.Errorf("domains = %v, want [free.test]", plan.Site.Domains)
	}
	if !sliceEq(plan.DroppedDomains, []string{"taken.test"}) {
		t.Errorf("dropped = %v, want [taken.test]", plan.DroppedDomains)
	}
}

func TestResolve_publicDirFromTheProjectWinsOverDetection(t *testing.T) {
	dir := projectDir(t, "myapp", "public_dir: public_html\n")

	plan, err := Resolve(dir, testConfig(), WatcherPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if plan.Site.PublicDir != "public_html" {
		t.Errorf("public dir = %q, want public_html — the watcher must honour it too", plan.Site.PublicDir)
	}
}

// A project naming a framework no definition can be found for is still that
// framework. Dropping the name registered the site as frameworkless, and since
// nothing revisits the registry afterwards, it stayed that way even once the
// definition landed.
func TestResolveFramework_keepsTheNameAProjectCommitsWithoutADefinition(t *testing.T) {
	dir := projectDir(t, "blog", "framework: nosuchframework\n")

	name, known := ResolveFramework(dir, false)
	if name != "nosuchframework" {
		t.Errorf("name = %q, want the committed nosuchframework", name)
	}
	if known {
		t.Error("known = true, want false with no definition behind the name")
	}
}

func TestResolveFramework_namesNothingForAProjectThatDeclaresNothing(t *testing.T) {
	dir := projectDir(t, "static", "")

	if name, known := ResolveFramework(dir, false); name != "" || known {
		t.Errorf("ResolveFramework = (%q, %v), want empty and unknown", name, known)
	}
}

// A pin the framework's range moves has to be visible. The link used to report
// the version it landed on with nothing said about the request, so a project
// pinning 8.5 and running 8.2 looked like it had been honoured.
func TestResolve_reportsAPinTheFrameworkRangeMoved(t *testing.T) {
	dir := projectDir(t, "legacy", "php_version: \"8.5\"\n")

	storeDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(storeDir, 0755); err != nil {
		t.Fatal(err)
	}
	def := "name: laravel\nlabel: Laravel\nversion: \"9\"\npublic_dir: public\n" +
		"php:\n  min: \"8.0\"\n  max: \"8.2\"\n" +
		"detect:\n  - composer: laravel/framework\n"
	if err := os.WriteFile(filepath.Join(storeDir, "laravel@9.yaml"), []byte(def), 0644); err != nil {
		t.Fatal(err)
	}
	composer := `{"require":{"php":"^8.0","laravel/framework":"^9.1"}}`
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(composer), 0644); err != nil {
		t.Fatal(err)
	}

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if plan.PHPPinned != "8.5" {
		t.Errorf("PHPPinned = %q, want the 8.5 the project asked for", plan.PHPPinned)
	}
	if plan.PHPPinnedIn != ".lerd.yaml" {
		t.Errorf("PHPPinnedIn = %q, want .lerd.yaml", plan.PHPPinnedIn)
	}
	if plan.Site.PHPVersion == "8.5" {
		t.Error("php = 8.5, want the framework's range to have moved it")
	}
}

// A .php-version pin is moved by the same range, and used to be reported as a
// plain "Using PHP 8.2", so a pin written by isolate --force vanished unsaid.
func TestResolve_reportsAPHPVersionFilePinTheFrameworkRangeMoved(t *testing.T) {
	dir := projectDir(t, "legacy", "")
	stageLaravel9(t, dir)
	if err := os.WriteFile(filepath.Join(dir, ".php-version"), []byte("8.5\n"), 0644); err != nil {
		t.Fatal(err)
	}

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if plan.PHPPinned != "8.5" || plan.PHPPinnedIn != ".php-version" {
		t.Errorf("PHPPinned = %q in %q, want 8.5 in .php-version", plan.PHPPinned, plan.PHPPinnedIn)
	}
	if plan.Site.PHPVersion != "8.2" {
		t.Errorf("php = %q, want the range's 8.2", plan.Site.PHPVersion)
	}
}

// A .php-version inside the range is the version the site runs, nothing moved.
func TestResolve_aPHPVersionFilePinInsideTheRangeIsNotReported(t *testing.T) {
	dir := projectDir(t, "legacy", "")
	stageLaravel9(t, dir)
	for _, pin := range []string{"8.1", "8.1.20"} {
		if err := os.WriteFile(filepath.Join(dir, ".php-version"), []byte(pin+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
		if err != nil {
			t.Fatal(err)
		}
		if plan.PHPPinned != "" {
			t.Errorf(".php-version %s: PHPPinned = %q for a pin the range allows", pin, plan.PHPPinned)
		}
	}
}

// The local override wins over .php-version, so a committed out-of-range file
// it shadows was not what the site asked for and is not reported.
func TestResolve_aPHPVersionFileTheLocalOverrideShadowsIsNotReported(t *testing.T) {
	dir := projectDir(t, "legacy", "")
	stageLaravel9(t, dir)
	if err := os.WriteFile(filepath.Join(dir, ".lerd.local.yaml"), []byte("php_version: \"8.1\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".php-version"), []byte("8.5\n"), 0644); err != nil {
		t.Fatal(err)
	}

	plan, err := Resolve(dir, testConfig(), CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if plan.PHPPinned != "" || plan.Site.PHPVersion != "8.1" {
		t.Errorf("PHPPinned = %q, php = %q, want nothing reported and 8.1", plan.PHPPinned, plan.Site.PHPVersion)
	}
}

// stageLaravel9 makes dir a Laravel 9 project whose definition allows 8.0–8.2.
func stageLaravel9(t *testing.T, dir string) {
	t.Helper()
	storeDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(storeDir, 0755); err != nil {
		t.Fatal(err)
	}
	def := "name: laravel\nlabel: Laravel\nversion: \"9\"\npublic_dir: public\n" +
		"php:\n  min: \"8.0\"\n  max: \"8.2\"\n" +
		"detect:\n  - composer: laravel/framework\n"
	if err := os.WriteFile(filepath.Join(storeDir, "laravel@9.yaml"), []byte(def), 0644); err != nil {
		t.Fatal(err)
	}
	composer := `{"require":{"php":"^8.0","laravel/framework":"^9.1"}}`
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(composer), 0644); err != nil {
		t.Fatal(err)
	}
}

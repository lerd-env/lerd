package cli

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/imagepull"
	"github.com/geodro/lerd/internal/installui"
	"github.com/geodro/lerd/internal/nativephp"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/shims"
	"github.com/geodro/lerd/internal/store"
)

// What the install screen asks, by the keys of its answers. A service's own key is
// "service:" and its name.
const (
	askSites      = "sites"
	askPackages   = "packages"
	askPorts      = "ports"
	askTLD        = "tld"
	askPHP        = "php"
	askContainers = "containers"
	askMemory     = "memory"
	askDatabase   = "database"
	askNode       = "node"
	askApp        = "app"
	askNotify     = "notify"
	askMCP        = "mcp"
	askAutostart  = "autostart"

	servicePrefix = "service:"
	shimPrefix    = "shim:"
	noDatabase    = "none"
)

// installChoices is what the install screen was told. The zero value is a run
// without one, where every question is asked, or defaulted, as it comes up.
type installChoices struct {
	installui.Answers
	highPorts nginxPair
	kept      *keptSetup // a reinstall over kept data
}

// asker answers one question from the screen, and falls back to asking when the
// screen did not have it.
func (c installChoices) asker(key string, ask func(string) (bool, bool)) func(string) (bool, bool) {
	return func(question string) (bool, bool) {
		if yes, asked := c.Yes(key); asked {
			return yes, true
		}
		return ask(question)
	}
}

// ports is the pair picked, and whether the question was asked.
func (c installChoices) ports() (*nginxPair, bool) {
	switch c.Answers[askPorts] {
	case "high":
		return &c.highPorts, true
	case "standard":
		if c.kept != nil && c.kept.ports != usualPorts {
			return &nginxPair{usualPorts.http, usualPorts.https}, true
		}
		return nil, true
	}
	return nil, false
}

// shims answers for a tool the machine already has, or asks when it was not on the screen.
func (c installChoices) shims(ask shims.Prompter) shims.Prompter {
	return func(tool string) (enable, decided bool) {
		for key := range c.Answers {
			tools, ok := strings.CutPrefix(key, shimPrefix)
			if ok && slices.Contains(strings.Split(tools, ","), tool) {
				yes, _ := c.Yes(key)
				return yes, true
			}
		}
		if ask == nil {
			return false, false
		}
		return ask(tool)
	}
}

// services lists the presets to install, the database first. What a reinstall
// brings back by itself is not among them.
func (c installChoices) services() []string {
	var out []string
	for key := range c.Answers {
		if name, ok := strings.CutPrefix(key, servicePrefix); ok && c.Answers[key] == "yes" && !c.kept.had(name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	if db := c.Answers[askDatabase]; db != "" && db != noDatabase {
		out = append([]string{db}, out...)
	}
	return out
}

// wizardFacts is what the questions depend on, so a test can stand in for the machine.
type wizardFacts struct {
	first           bool // no install has finished here
	autostartOff    bool // saved, by a run that stopped or one uninstalled
	packages        func(wantDNS bool) []neededPackage
	askDNS          bool
	busyPorts       []string
	highPorts       nginxPair
	dnsWas          bool   // the saved choice
	dnsWant         bool   // what it becomes when askDNS is false
	tld             string // the ending now
	hasSites        bool   // some site has it
	mac             bool   // and install.sh has not asked about the runtimes
	reask           bool   // a rerun whose saved runtime lost what runs it
	savedPHP        string // picked at first on a rerun
	savedContainers string
	appleReady      bool // Apple silicon
	needsPodman     bool // whatever is picked, for the sites already there
	hostGiB         int
	presets         []config.PresetMeta
	hasDatabase     bool                         // one is installed already
	conflicts       func(preset string) []string // its tools this machine already has
	nodeAt          string                       // the user's own Node or manager
	offerApp        bool
	askNotify       bool
	offerMCP        bool
	kept            *keptSetup // nil unless Lerd was uninstalled with its data kept
}

func (f wizardFacts) choices(a installui.Answers) installChoices {
	return installChoices{Answers: a, highPorts: f.highPorts, kept: f.kept}
}

// defaultStoreWait bounds how long the questions wait for the service store. An
// install without network goes on without the services pages.
var defaultStoreWait = 10 * time.Second

func readWizardFacts(dnsFlag string, portsGiven bool) wizardFacts {
	_, err := os.Stat(config.GlobalConfigFile())
	configExisted := err == nil
	f := wizardFacts{first: readInstalledVersion() == "", hostGiB: wizardHostGiB()}
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil {
		return f // install reports the broken config, and asks as it goes
	}
	f.autostartOff = cfg.Autostart.Disabled

	var flag *bool
	if v, ok := parseDNSMode(dnsFlag); ok {
		flag = &v
	}
	f.kept = readKeptSetup()
	again := f.kept != nil
	want, askDNS := dnsManageDecision(false, configExisted && !again, flag, cfg.DNS.Enabled)
	f.askDNS, f.dnsWas, f.dnsWant = askDNS, cfg.DNS.Enabled, want
	f.tld = cmp.Or(cfg.DNS.TLD, "test")
	f.hasSites = len(sitesWithTLD(f.tld)) > 0

	if (f.first || again) && !portsGiven && OtherUserLerd() == "" {
		list := PortListOutput()
		if again && f.kept.ports != usualPorts {
			f.busyPorts = portsInUse(list, usualPorts)
		}
		for _, c := range portPreflightConflicts(list, podmanContainerRunning, lerdDNSAnswering) {
			if c.Container == podman.WebServerUnit && !slices.Contains(f.busyPorts, c.Port) {
				f.busyPorts = append(f.busyPorts, c.Port)
			}
		}
		f.highPorts = freeHighPorts(list)
		if again && f.kept.ports != usualPorts && usableByNginx(list, f.kept.ports) {
			f.highPorts = f.kept.ports
		}
	}

	scriptAsked := oldInstallScript()
	missing := map[bool][]neededPackage{true: machinePackages.missing(true), false: machinePackages.missing(false)}
	f.packages = func(wantDNS bool) []neededPackage {
		switch {
		case !machinePackages.canInstall():
			return nil
		case !f.first && !again:
			return requiredOnly(missingPackages(wantDNS))
		case scriptAsked:
			return requiredOnly(missing[wantDNS])
		}
		return missing[wantDNS]
	}
	f.mac = f.first && !scriptAsked && nativeUnavailableFn() == ""
	if !f.first && nativeUnavailableFn() == "" {
		f.savedPHP, f.savedContainers = cfg.PHPRuntimeMode(), cfg.ContainerRuntimeMode()
		f.reask = runtimeGone(f.savedContainers) || (again && !scriptAsked)
	}
	if f.mac || f.reask { // the sites and services there may still be on it
		reg, err := config.LoadSites()
		f.needsPodman = (err != nil || len(reg.Sites) > 0) && !(servicesOnAppleFn() && machineParkedFn())
	}
	f.appleReady = (f.mac || f.reask) && runtime.GOARCH == "arm64"

	if f.first || again {
		f.presets = wizardPresets()
		f.hasDatabase = databaseInstalled()
	}
	f.conflicts = func(preset string) []string { return toolConflicts(preset, again) }

	var saved *bool
	if v, set := cfg.NodeManagedPref(); set {
		saved = &v
	}
	systemNode, manager := detectSystemNode(), detectUserManager()
	if _, ask, _ := nodeManageDecision(false, false, saved, systemNode != "", manager != "", lerdManagesNode()); ask || (again && (systemNode != "" || manager != "")) {
		f.nodeAt = cmp.Or(manager, "Node.js")
	}

	app, mcp := defaultDesktopAppOffer(), defaultGlobalMCPOffer()
	f.offerApp = !app.scriptDeclined() && !app.skip() && (again || !app.declined())
	f.askNotify = (f.first || again) && !platform.Current.UsesMachineVM && !platform.Current.WindowsSide && os.Getenv("LERD_DESKTOP_APP_ASKED") == "" &&
		(again || cfg.Notifications.Target == "") && !desktopAppRegistered()
	f.offerMCP = (again || !mcp.declined()) && !mcp.enabled()
	return f
}

// wizardStoreWork lets a test wait for a store fetch the wizard stopped waiting for.
var wizardStoreWork sync.WaitGroup

// wizardPresets returns the default services and the databases that stand in for
// one of them. A store that does not answer in time leaves what an earlier
// install cached, and nothing on a machine that never reached it.
func wizardPresets() []config.PresetMeta {
	found := make(chan []config.PresetMeta, 1)
	wizardStoreWork.Add(1)
	go func() {
		defer wizardStoreWork.Done()
		if err := store.NewServiceClient().RefreshDefaultPresets(true); err != nil && !config.DefaultPresetsCached() {
			found <- nil
			return
		}
		all, err := ListInstallablePresets()
		if err != nil {
			found <- nil
			return
		}
		found <- pickWizardPresets(all, true)
	}()
	select {
	case p := <-found:
		return p
	case <-time.After(defaultStoreWait):
		if !config.DefaultPresetsCached() {
			return nil
		}
		all, _ := config.ListPresets()
		return pickWizardPresets(all, false)
	}
}

// pickWizardPresets keeps the defaults and the databases standing in for one.
// A stand-in from the store index is cached first, for the tools it brings.
func pickWizardPresets(all []config.PresetMeta, cacheStandIns bool) []config.PresetMeta {
	defaults := config.DefaultPresetNames()
	var out []config.PresetMeta
	for _, p := range all {
		switch {
		case serviceops.ServiceInstalled(p.Name): // by a first try that stopped later on
			continue
		case slices.Contains(defaults, p.Name):
		case isDatabase(p) && p.EnvRole != "" && slices.Contains(defaults, p.EnvRole):
			if !cacheStandIns {
				break
			}
			if _, err := config.EnsurePreset(p.Name); err != nil {
				continue
			}
		default:
			continue
		}
		out = append(out, p)
	}
	return out
}

// databaseInstalled reports a database service of any kind, add-ons included.
func databaseInstalled() bool {
	all, _ := config.ListPresets()
	for _, p := range all {
		if isDatabase(p) && serviceops.ServiceInstalled(p.Name) {
			return true
		}
	}
	custom, _ := config.ListCustomServices()
	return slices.ContainsFunc(custom, func(s *config.CustomService) bool {
		return slices.ContainsFunc(all, func(p config.PresetMeta) bool { return isDatabase(p) && p.Family != "" && p.Family == s.Family })
	})
}

func isDatabase(p config.PresetMeta) bool { return p.Category == "databases" }

// toolConflicts lists the client tools of a preset, or of what is installed when
// it is "", that the user has too and has not decided about.
func toolConflicts(preset string, again bool) (out []string) {
	open := shims.Undecided
	if again { // decided before, and the user may see it differently now
		open = shims.HostHas
	}
	if preset == "" {
		for tool := range shims.Targets() {
			if open(tool) {
				out = append(out, tool)
			}
		}
		slices.Sort(out)
		return out
	}
	p, err := config.LoadPreset(preset)
	if err != nil {
		return nil
	}
	for _, s := range p.ClientShims {
		if open(s.Name) {
			out = append(out, s.Name)
		}
	}
	return out
}

func installPages(f wizardFacts) []installui.Page {
	return []installui.Page{
		sitesPage(f), phpPage(f), containersPage(f), packagesPage(f), databasePage(f), servicesPage(f), toolsPage(f), extrasPage(f),
	}
}

func always(yes bool) func(installui.Answers) bool {
	return func(installui.Answers) bool { return yes }
}

func (f wizardFacts) wantsDNS(a installui.Answers) bool {
	if site, asked := a[askSites]; asked {
		return site == "dns"
	}
	return f.dnsWant
}

// newTLD is the ending existing sites could move to, "" when there is nothing to move.
func (f wizardFacts) newTLD(a installui.Answers) string {
	if to := tldAfter(f.tld, f.dnsWas, f.wantsDNS(a)); f.hasSites && to != f.tld {
		return to
	}
	return ""
}

func sitesPage(f wizardFacts) installui.Page {
	local := func(a installui.Answers) bool { return a[askSites] == "localhost" }
	pick, portsPick, ending := "", "", "test"
	movedPorts := f.kept != nil && f.kept.ports != usualPorts && f.highPorts != nginxPair{}
	if movedPorts {
		portsPick = "high"
	}
	if f.kept != nil && !f.dnsWas {
		pick = "localhost"
	} else if f.kept != nil && f.tld != "" {
		ending = f.tld // one of the user's own
	}
	page := installui.Page{Name: "Sites", Title: func(installui.Answers) string {
		if !f.askDNS && f.newTLD(nil) != "" {
			return "Your domain ending changed"
		}
		return "How should your sites open?"
	}, Items: []installui.Item{
		{Key: askSites, Kind: installui.Radio, Show: always(f.askDNS), Pick: pick, Options: []installui.Option{
			{Key: "dns", Title: "https://myapp." + ending, Help: installui.Say("Lerd answers ." + ending + " domains on this machine and trusts its own certificate.")},
			{Key: "localhost", Title: "http://myapp.localhost", Help: installui.Say("Plain HTTP. No DNS server and no certificate to trust.")},
		}},
		{Key: askTLD, Title: "Move existing sites there too", On: true, Show: func(a installui.Answers) bool { return f.newTLD(a) != "" },
			Help: func(a installui.Answers) string {
				return fmt.Sprintf("From .%s to .%s: rewrites their domains, APP_URL and vhosts.", f.tld, f.newTLD(a))
			}},
		{Key: askPorts, Title: "Ports", Kind: installui.Radio, Show: always(len(f.busyPorts) > 0 || movedPorts), Pick: portsPick, Options: []installui.Option{
			{Key: "standard", Title: "80 and 443", Help: installui.Say(f.usualPortsHelp())},
			{Key: "high", Title: fmt.Sprintf("%d and %d", f.highPorts.http, f.highPorts.https), Help: func(a installui.Answers) string {
				url := fmt.Sprintf("https://myapp.%s:%d", ending, f.highPorts.https)
				if local(a) {
					url = fmt.Sprintf("http://myapp.localhost:%d", f.highPorts.http)
				}
				if len(f.busyPorts) == 0 {
					return "Sites open at " + url
				}
				return "Leaves the other program alone. Sites open at " + url
			}},
		}},
	}}
	if f.kept != nil {
		page.Note = keptNote
	}
	return page
}

func (f wizardFacts) usualPortsHelp() string {
	if len(f.busyPorts) == 0 {
		return "Sites open without a port in their address."
	}
	return fmt.Sprintf("Another program uses port %s now. Stop it before you go on, or no site will open.", strings.Join(f.busyPorts, " and "))
}

// runtimeGone reports a container runtime whose program was removed, by an
// uninstall that kept the data for instance.
func runtimeGone(mode string) bool {
	if mode == config.ContainerRuntimeApple {
		return !appleInstalledFn()
	}
	return !filepath.IsAbs(podman.PodmanBin())
}

func runsNative(a installui.Answers) bool { return a[askPHP] == config.PHPRuntimeNative }

// picksApple is the one combination that has nothing for Podman to run.
func picksApple(a installui.Answers) bool {
	return runsNative(a) && a[askContainers] == config.ContainerRuntimeApple
}

func (f wizardFacts) machineMiB(native bool) int64 {
	if native {
		return nativeVMMemoryMiB
	}
	return recommendedVMMemoryMiB(f.hostGiB, true)
}

func phpPage(f wizardFacts) installui.Page {
	return installui.Page{Name: "PHP", Title: installui.Say("Where should PHP run?"), Items: []installui.Item{
		{Key: askPHP, Kind: installui.Radio, Show: always(f.mac || f.reask), Pick: f.savedPHP, Options: []installui.Option{
			{Key: config.PHPRuntimeNative, Title: "On your Mac", Help: installui.Say("Fastest: no file sharing with a VM. Needs PHP 8.1 or newer.")},
			{Key: config.PHPRuntimeContainer, Title: "In containers", Help: installui.Say(f.containerPHPHelp())},
		}},
	}}
}

func (f wizardFacts) containerPHPHelp() string {
	if f.hostGiB > 0 && f.hostGiB <= 8 {
		return fmt.Sprintf("Inside the Podman VM. With %d GB of RAM it will run short of memory, so On your Mac fits better.", f.hostGiB)
	}
	return fmt.Sprintf("Inside the Podman VM, which then needs more memory: %s GB on this Mac, not %s.", formatGB(f.machineMiB(false)), formatGB(f.machineMiB(true)))
}

func containersPage(f wizardFacts) installui.Page {
	size := machineSizeFor(0, f.hostGiB, true)
	return installui.Page{Name: "Containers", Title: func(a installui.Answers) string {
		if runsNative(a) && f.appleReady {
			return "Where should databases and services run?"
		}
		return "How much memory for the Podman VM?"
	}, Items: []installui.Item{
		{Key: askContainers, Kind: installui.Radio, Show: always(f.mac || f.reask), Pick: f.savedContainers, Options: []installui.Option{
			// First, so native PHP starts on it; hidden otherwise, so Podman is.
			{Key: config.ContainerRuntimeApple, Title: "Apple containers", Show: func(a installui.Answers) bool { return f.appleReady && runsNative(a) },
				Help: installui.Say("A small VM per service, so one that sleeps gives its memory back to macOS. Installed with Homebrew.")},
			{Key: config.ContainerRuntimePodman, Title: "Podman VM", Help: installui.Say("One VM for all of them. It holds on to memory it has used, even when a service sleeps.")},
		}},
		{Key: askMemory, Title: "Memory", Kind: installui.Slider, Under: config.ContainerRuntimePodman, Show: always(size.MaxMiB > size.MinMiB),
			Min: size.MinMiB, Max: size.MaxMiB, Step: size.StepMiB, Label: func(mib int64) string { return formatGB(mib) + " GB" },
			Suggest: func(a installui.Answers) int64 {
				if f.kept != nil && f.kept.memoryMiB > 0 && a[askPHP] == f.savedPHP {
					return f.kept.memoryMiB
				}
				return f.machineMiB(runsNative(a))
			},
			Help: func(a installui.Answers) string {
				use := "PHP and services"
				if runsNative(a) {
					use = "services alone"
				}
				return fmt.Sprintf("Your Mac has %d GB. Lerd suggests %s GB for %s. Change it later with:\nlerd machine memory",
					f.hostGiB, formatGB(f.machineMiB(runsNative(a))), use)
			}},
	}}
}

// about is a preset's store description with the version that gets installed.
func about(p config.PresetMeta) string {
	s := strings.TrimSuffix(p.Description, ".") + "."
	for _, v := range p.Versions {
		if v.Tag == p.DefaultVersion {
			s += " Installs " + strings.TrimSuffix(cmp.Or(v.Label, v.Tag), " (default)") + "."
		}
	}
	return s
}

func presetTitle(p config.PresetMeta) string { return cmp.Or(p.Label, p.Name) }

// databases puts each stand-in right after the default it stands in for.
func (f wizardFacts) databases() []config.PresetMeta {
	var out []config.PresetMeta
	for _, p := range f.presets {
		if isDatabase(p) {
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b config.PresetMeta) int {
		return cmp.Or(cmp.Compare(cmp.Or(a.EnvRole, a.Name), cmp.Or(b.EnvRole, b.Name)), cmp.Compare(a.EnvRole, b.EnvRole))
	})
	return out
}

// moreLater is on both pages that install services, as the store has many more.
const moreLater = "You can add more at any time."

func databasePage(f wizardFacts) installui.Page {
	if f.kept != nil { // several can run side by side, so each is a box of its own
		return installui.Page{Name: "Database", Title: installui.Say("Which databases do you use?"), Note: keptDataNote, Items: f.keptItems(true)}
	}
	var options []installui.Option
	for _, p := range f.databases() {
		options = append(options, installui.Option{Key: p.Name, Title: presetTitle(p), Help: installui.Say(about(p))})
	}
	some, pick := len(options) > 0, ""
	if f.hasDatabase {
		pick = noDatabase
	}
	options = append(options, installui.Option{Key: noDatabase, Title: "None for now",
		Help: installui.Say("For SQLite, or to decide later.")})
	return installui.Page{Name: "Database", Title: installui.Say("Which database do you use?"), Note: moreLater, Items: []installui.Item{
		{Key: askDatabase, Kind: installui.Radio, Show: always(some), Options: options, Pick: pick},
	}}
}

func servicesPage(f wizardFacts) installui.Page {
	if f.kept != nil {
		return installui.Page{Name: "Services", Title: installui.Say("Which other services do you need?"), Note: keptDataNote, Items: f.keptItems(false)}
	}
	p := installui.Page{Name: "Services", Title: installui.Say("Which other services do you need?"), Note: moreLater}
	for _, s := range f.presets {
		if isDatabase(s) {
			continue
		}
		p.Items = append(p.Items, installui.Item{Key: servicePrefix + s.Name, Title: presetTitle(s), Help: installui.Say(about(s)),
			// Nearly every app wants a cache and somewhere for its mail to land.
			On: s.Category == "cache" || s.Category == "mail"})
	}
	return p
}

// shimItems offers lerd's client tools over the user's own, one box per set of
// tools, shown while a service that brings them is picked.
func (f wizardFacts) shimItems() (out []installui.Item) {
	item := func(tools []string, show func(installui.Answers) bool) installui.Item {
		name := tools[0]
		for _, t := range tools { // the dump tool is the one people know they have
			if strings.Contains(t, "dump") {
				name = t
				break
			}
		}
		help := fmt.Sprintf("Lerd's %s comes first on your PATH. Yours stays installed.", tools[0])
		if len(tools) > 1 {
			help = fmt.Sprintf("Lerd's %s and %s come first on your PATH. Yours stay installed.", strings.Join(tools[:len(tools)-1], ", "), tools[len(tools)-1])
		}
		return installui.Item{Key: shimPrefix + strings.Join(tools, ","), Title: "Use Lerd's " + name + " over yours", Help: installui.Say(help), Show: show,
			On: f.kept != nil && shimsOn(tools)}
	}
	if f.conflicts == nil {
		return nil
	}
	asked := f.conflicts("")
	if len(asked) > 0 {
		out = append(out, item(asked, nil))
	}
	bringers := map[string][]string{}
	var sets []string
	for _, p := range f.presets {
		tools := strings.Join(slices.DeleteFunc(f.conflicts(p.Name), func(t string) bool { return slices.Contains(asked, t) }), ",")
		if tools == "" {
			continue
		}
		if bringers[tools] == nil {
			sets = append(sets, tools)
		}
		bringers[tools] = append(bringers[tools], p.Name)
	}
	for _, set := range sets {
		out = append(out, item(strings.Split(set, ","), func(a installui.Answers) bool {
			return slices.ContainsFunc(bringers[set], func(name string) bool {
				return a[askDatabase] == name || a[servicePrefix+name] == "yes"
			})
		}))
	}
	return out
}

func toolsPage(f wizardFacts) installui.Page {
	return installui.Page{Name: "Tools", Title: installui.Say("Which tools should Lerd handle?"), Items: append([]installui.Item{
		{Key: askNode, Title: "Let Lerd manage Node.js", On: f.kept == nil || f.kept.node == nil || *f.kept.node, Show: always(f.nodeAt != ""),
			Help: installui.Say("Installs Node and picks the version for each project. Off: your own " + f.nodeAt + " stays in charge.")},
	}, f.shimItems()...)}
}

func extrasPage(f wizardFacts) installui.Page {
	return installui.Page{Name: "Extras", Title: installui.Say("Anything else?"), Items: []installui.Item{
		{Key: askApp, Title: "Desktop app", On: f.kept == nil || !f.kept.appOff, Show: always(f.offerApp),
			Help: installui.Say("The dashboard in its own window, with native notifications.")},
		{Key: askNotify, Title: "Native desktop notifications", On: f.kept == nil || !f.kept.browserNotify, Show: func(a installui.Answers) bool { return f.askNotify && a[askApp] != "yes" },
			Help: installui.Say("Off: notifications come from the browser.")},
		{Key: askMCP, Title: "Let AI assistants use Lerd (MCP)", On: f.kept == nil || !f.kept.mcpOff, Show: always(f.offerMCP),
			Help: installui.Say("For Claude Code, Cursor, Codex and others.")},
		{Key: askAutostart, Title: "Start Lerd when you log in", On: !f.autostartOff, Show: always(f.first || f.kept != nil),
			Help: installui.Say("Off: run lerd start yourself. lerd autostart changes it later.")},
	}}
}

// passwordReasons lists the root steps this install still has to take, empty when
// there are none or sudo would not ask.
func passwordReasons(c installChoices, dnsFlag string) []string {
	wantDNS := c.Answers[askSites] != "localhost"
	if v, ok := parseDNSMode(dnsFlag); ok {
		wantDNS = v
	} else if _, asked := c.Answers[askSites]; !asked {
		if cfg, err := config.LoadGlobal(); err == nil && cfg != nil {
			wantDNS = cfg.DNS.Enabled
		}
	}
	lowPorts := nginxUsesPrivilegedPorts()
	if pair, _ := c.ports(); pair != nil {
		lowPorts = pair.http < 1024 || pair.https < 1024
	}
	why := rootSteps(wantDNS, lowPorts)
	if c.Answers[askPackages] == "install" && !platform.Current.UsesMachineVM { // Homebrew takes no root
		why = append([]string{"Install the missing packages"}, why...)
	}
	if len(why) == 0 || sudoReadyFn() {
		return nil
	}
	return why
}

// useMachineChoice lets the machine started next have the size picked, before
// anything is saved.
func (c installChoices) useMachineChoice() {
	pickedMachineMiB = c.Number(askMemory)
	if runsNative(c.Answers) && pickedMachineMiB == 0 {
		pickedMachineMiB = nativeVMMemoryMiB
	}
}

// saveMachineChoice keeps a size that is not the one lerd would pick by itself, so
// a later release can still raise the recommendation, which clears an older pick.
func (c installChoices) saveMachineChoice() error {
	mib := c.Number(askMemory)
	if mib == 0 {
		return nil // not asked
	}
	if mib == (wizardFacts{hostGiB: wizardHostGiB()}).machineMiB(runsNative(c.Answers)) {
		mib = 0
	}
	return config.UpdateGlobal(func(cfg *config.GlobalConfig) { cfg.MachineMemoryMiB = mib })
}

// Seams for tests.
var (
	installPHPRuntimeFn       = ApplyPHPRuntime
	installContainerRuntimeFn = ApplyContainerRuntime
	installPickFn             = installPick
	pullPicksFn               = pullPicks
	sudoReadyFn               = installui.SudoReady
	readyNativePHPFn          = readyNativePHP
)

// runtimesFirst reports whether the runtimes picked can be set before anything is
// built: with no site yet there is nothing to move, which applyRuntimes does later.
func (c installChoices) runtimesFirst() bool {
	reg, err := config.LoadSites()
	return c.Answers[askPHP] != "" && err == nil && len(reg.Sites) == 0
}

// skipsPodman reports whether this install can leave Podman alone: it goes on
// Apple containers, or runs there already with nothing left for the machine.
func (c installChoices) skipsPodman() bool {
	if c.runtimesFirst() {
		return picksApple(c.Answers)
	}
	if c.Answers[askPHP] != "" && !picksApple(c.Answers) {
		return false
	}
	return servicesOnAppleFn() && machineParkedFn()
}

// settleContainers puts the services of a rerun that was asked again on the runtime
// picked: Apple's comes back when it was uninstalled, or they move to Podman. Ahead
// of the vhosts and services, which use it.
func (c installChoices) settleContainers() {
	if c.Answers[askPHP] == "" || !servicesOnAppleFn() {
		return
	}
	if !picksApple(c.Answers) {
		step("Moving services to Podman")
		if err := installContainerRuntimeFn(config.ContainerRuntimePodman); err != nil {
			feedback.Warn("services stay on Apple containers: %v, retry with: lerd container:runtime podman", err)
			return
		}
		ok()
		return
	}
	if appleInstalledFn() {
		return
	}
	step("Setting up Apple containers")
	if err := installContainerRuntimeFn(config.ContainerRuntimeApple); err != nil {
		feedback.Warn("Apple containers are not set up: %v, retry with: lerd container:runtime apple", err)
		return
	}
	ok()
}

// startOnRuntimes puts PHP and the services where they were picked before anything
// is built for the other place. What cannot be had is a warning: PHP then runs in
// containers and the services on Podman.
func (c installChoices) startOnRuntimes() (native, nginxMoved bool, err error) {
	if !runsNative(c.Answers) {
		installui.Skip(phaseRuntimes)
		for _, v := range nativephp.ListInstalled() { // by a first try that picked native
			_ = nativephp.Stop(v)
		}
		return false, false, saveStartRuntimes(config.PHPRuntimeContainer, false)
	}
	installui.Enter(phaseRuntimes)
	step("Setting up PHP on your Mac")
	if err := readyNativePHPFn(); err != nil {
		feedback.Warn("PHP runs in containers instead: %v, retry with: lerd php:runtime native", err)
		return false, false, saveStartRuntimes(config.PHPRuntimeContainer, false)
	}
	if err := saveStartRuntimes(config.PHPRuntimeNative, picksApple(c.Answers)); err != nil {
		return false, false, err
	}
	// Apple's containers need nginx on the host, so its place is settled first.
	if nginxMoved, err = placeNginxForInstall(); err != nil {
		return true, false, fmt.Errorf("placing nginx: %w", err)
	}
	ok()
	if !picksApple(c.Answers) {
		return true, nginxMoved, nil
	}
	step("Setting up Apple containers")
	if err := installContainerRuntimeFn(config.ContainerRuntimeApple); err != nil {
		feedback.Warn("services run on Podman instead: %v, retry with: lerd container:runtime apple", err)
		return true, nginxMoved, nil
	}
	ok()
	return true, nginxMoved, nil
}

// saveStartRuntimes records where PHP runs. It also takes back Apple containers
// that a first try chose and this one does not.
func saveStartRuntimes(php string, keepApple bool) error {
	return config.UpdateGlobal(func(cfg *config.GlobalConfig) {
		cfg.PHP.Runtime = php
		if !keepApple {
			cfg.Container.Runtime = config.ContainerRuntimePodman
		}
	})
}

// applyRuntimes moves a Mac that kept its sites to what was picked. The install is
// done by then, so a failed switch goes back to containers and only warns.
func (c installChoices) applyRuntimes() {
	cur, _ := currentPHPRuntimeFn()
	if !runsNative(c.Answers) {
		if c.Answers[askPHP] == "" || cur != config.PHPRuntimeNative {
			installui.Skip(phaseRuntimes)
			return
		}
		installui.Enter(phaseRuntimes)
		step("Moving PHP into containers")
		if err := installPHPRuntimeFn(config.PHPRuntimeContainer); err != nil {
			feedback.Warn("PHP stays on your Mac: %v, retry with: lerd php:runtime container", err)
			return
		}
		ok()
		return
	}
	installui.Enter(phaseRuntimes)
	// A rerun that keeps native PHP has nothing to move.
	if cur != config.PHPRuntimeNative {
		step("Moving PHP to your Mac")
		if err := installPHPRuntimeFn(config.PHPRuntimeNative); err != nil {
			feedback.Warn("could not switch to native PHP: %v, retry with: lerd php:runtime native", err)
			if err := installPHPRuntimeFn(config.PHPRuntimeContainer); err != nil {
				feedback.Warn("switching PHP back to containers: %v", err)
			}
			return
		}
		ok()
	}
	if c.Answers[askContainers] != config.ContainerRuntimeApple {
		return
	}
	step("Setting up Apple containers")
	if err := installContainerRuntimeFn(config.ContainerRuntimeApple); err != nil {
		feedback.Warn("services stay on Podman: %v, retry with: lerd container:runtime apple", err)
		return
	}
	ok()
}

// installServices installs and starts the picked database and services. One that
// fails is a warning, as each can be added from the dashboard later.
func (c installChoices) installServices() {
	picks := c.services()
	if len(picks) == 0 {
		installui.Skip(phasePicks)
		return
	}
	installui.Enter(phasePicks)
	pullPicksFn(picks)
	for _, name := range picks {
		step("Installing " + name)
		if err := installPickFn(name); err != nil {
			feedback.Warn("%s was not installed: %v, add it from the dashboard or with: lerd service preset %s", name, err, name)
			continue
		}
		ok()
	}
}

// pullPicks downloads the images side by side. A pull that fails is tried once
// more by the install of its service, which then says why.
func pullPicks(names []string) {
	var jobs []BuildJob
	var plan imagepull.Plan
	for _, name := range names {
		p, err := config.EnsurePreset(name)
		if err != nil {
			continue
		}
		svc, err := p.Resolve("")
		if err != nil || svc.Image == "" || podman.ImageExists(svc.Image) {
			continue
		}
		plan = append(plan, imagepull.Pull(svc.Image, "picked for this install"))
		jobs = append(jobs, BuildJob{Label: "Downloading " + name, Run: func(w io.Writer) error { return podman.PullImageTo(svc.Image, w) }})
	}
	if len(jobs) == 0 {
		return
	}
	plan.Fill().Report(os.Stdout)
	RunParallel(jobs) //nolint:errcheck // see above
}

func installPick(name string) error {
	p, err := config.EnsurePreset(name)
	if err != nil {
		return err
	}
	svc, err := p.Resolve("")
	if err != nil {
		return err
	}
	// Already there when the install is tried again after a later step failed.
	if serviceops.ServiceInstalled(svc.Name) {
		return serviceops.StartService(svc.Name)
	}
	_, err = serviceops.InstallPresetStreaming(name, "", func(serviceops.PhaseEvent) {})
	return err
}

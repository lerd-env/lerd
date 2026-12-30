package cli

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/installui"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/shims"
)

const (
	keptNote     = "What you had before is already picked."
	keptDataNote = "One you untick does not come back. Its data stays."
)

var usualPorts = nginxPair{80, 443}

// keptSetup is what an uninstall that kept the data left behind. The questions
// start from it, so pressing enter through them brings the same Lerd back.
type keptSetup struct {
	services  []config.PresetMeta
	ports     nginxPair
	memoryMiB int64
	node      *bool // nil when never decided
	// Turned down before.
	appOff, mcpOff, browserNotify bool
}

// readKeptSetup is nil unless lerd was uninstalled from here with its data kept.
func readKeptSetup() *keptSetup {
	if !config.HasKeptServices() {
		return nil
	}
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil {
		return nil
	}
	http, https := config.NginxPorts()
	k := &keptSetup{services: keptServices(), ports: nginxPair{http, https}, memoryMiB: cfg.MachineMemoryMiB,
		appOff: cfg.DesktopApp.Declined, mcpOff: cfg.MCP.GlobalDeclined, browserNotify: cfg.Notifications.Target == config.NotifyTargetBrowser}
	if v, set := cfg.NodeManagedPref(); set {
		k.node = &v
	}
	return k
}

// keptServices lists the services that come back and that lerd could install
// again. One the user wrote, or that runs elsewhere, always comes back.
func keptServices() (out []config.PresetMeta) {
	presets, _ := config.ListPresets()
	preset := func(name string) config.PresetMeta {
		if i := slices.IndexFunc(presets, func(p config.PresetMeta) bool { return p.Name == name }); i >= 0 {
			return presets[i]
		}
		return config.PresetMeta{Name: name}
	}
	for _, name := range config.KeptServices() {
		if !config.ServiceIsRemoved(name) {
			out = append(out, preset(name))
		}
	}
	custom, _ := config.ListCustomServices()
	for _, s := range custom {
		if s.Preset == "" || s.External != nil {
			continue
		}
		p := preset(s.Preset)
		out = append(out, config.PresetMeta{Name: s.Name, Label: keptLabel(s, p), Description: cmp.Or(s.Description, p.Description), Category: cmp.Or(s.Category, p.Category)})
	}
	return out
}

// keptLabel is "" for one that goes by its own name.
func keptLabel(s *config.CustomService, p config.PresetMeta) string {
	label := cmp.Or(p.Label, s.Label)
	switch {
	case s.Name == s.Preset:
		return label
	case label != "" && s.PresetVersion != "" && s.Name == config.PresetVersionServiceName(s.Preset, config.PresetVersion{Tag: s.PresetVersion}):
		return label + " " + s.PresetVersion
	}
	return ""
}

// installsAs is the service a pick on these pages ends up as.
func installsAs(p config.PresetMeta) string {
	for _, v := range p.Versions {
		if v.Tag == p.DefaultVersion {
			return config.PresetVersionServiceName(p.Name, v)
		}
	}
	return p.Name
}

func (k *keptSetup) had(name string) bool {
	return k != nil && slices.ContainsFunc(k.services, func(p config.PresetMeta) bool { return p.Name == name })
}

// keptItems puts what was there first, ticked, then what the store offers.
func (f wizardFacts) keptItems(databases bool) (out []installui.Item) {
	add := func(p config.PresetMeta, on bool) {
		if isDatabase(p) == databases {
			out = append(out, installui.Item{Key: servicePrefix + p.Name, Title: presetTitle(p), Help: installui.Say(about(p)), On: on})
		}
	}
	for _, p := range f.kept.services {
		add(p, true)
	}
	offered := f.presets
	if databases {
		offered = f.databases()
	}
	for _, p := range offered {
		if !f.kept.had(p.Name) && !f.kept.had(installsAs(p)) {
			add(p, false)
		}
	}
	return out
}

// unpicked lists the services that were there and were unticked.
func (c installChoices) unpicked() (out []string) {
	if c.kept == nil {
		return nil
	}
	for _, p := range c.kept.services {
		if yes, asked := c.Yes(servicePrefix + p.Name); asked && !yes {
			out = append(out, p.Name)
		}
	}
	return out
}

var removeKeptServiceFn = func(name string) error {
	return serviceops.RemoveService(name, serviceops.RemoveOptions{}, nil)
}

// dropUnpicked keeps unticked services from coming back, also through a site that
// lists them. Their data stays.
func (c installChoices) dropUnpicked() {
	for _, name := range c.unpicked() {
		drop := removeKeptServiceFn
		if !config.CustomServiceExists(name) { // a built-in one went with its unit
			drop = func(name string) error { return config.SetServiceRemoved(name, true) }
		}
		if err := drop(name); err != nil {
			feedback.Warn("%s comes back anyway: %v, remove it with: lerd service remove %s", name, err, name)
		}
	}
}

func shimsOn(tools []string) bool {
	return !slices.ContainsFunc(tools, func(t string) bool { on, _ := shims.Decided(t); return !on })
}

// saveChangedShims records the tools whose box was changed on a reinstall, as a
// recorded choice is not asked about again. Tools in a box left alone keep theirs.
func (c installChoices) saveChangedShims() {
	if c.kept == nil {
		return
	}
	for key := range c.Answers {
		set, ok := strings.CutPrefix(key, shimPrefix)
		if !ok {
			continue
		}
		tools := strings.Split(set, ",")
		yes, _ := c.Yes(key)
		if yes == shimsOn(tools) {
			continue
		}
		for _, t := range tools {
			if err := shims.Decide(t, yes); err != nil {
				feedback.Warn("saving the choice for %s: %v", t, err)
			}
		}
	}
}

func portsInUse(list string, pair nginxPair) (out []string) {
	for _, p := range []int{pair.http, pair.https} {
		if port := strconv.Itoa(p); PortInUseIn(port, list) {
			out = append(out, port)
		}
	}
	return out
}

// usableByNginx also holds for ports lerd's own nginx has, as after an install that
// stopped halfway.
func usableByNginx(list string, pair nginxPair) bool {
	return len(portsInUse(list, pair)) == 0 || portsNginxRunningFn()
}

var applyAutostartFn = ApplyAutostart

// autostartBefore saves start at login when it was ticked, before the install
// runs, as install skips images and starts while it is off.
func (c installChoices) autostartBefore() {
	yes, asked := c.Yes(askAutostart)
	if !asked || !yes {
		return
	}
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil || !cfg.Autostart.Disabled {
		return
	}
	cfg.Autostart.Disabled = false
	if err := config.SaveGlobal(cfg); err != nil {
		feedback.Warn("saving that Lerd starts at login: %v", err)
	}
}

// autostartAfter turns start at login off when it was unticked, once the install
// is up, the way lerd autostart disable does: nothing running is stopped.
func (c installChoices) autostartAfter() {
	if yes, asked := c.Yes(askAutostart); asked && !yes {
		if err := applyAutostartFn(true); err != nil {
			feedback.Warn("turning off start at login: %v", err)
		}
	}
}

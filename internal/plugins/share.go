package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/geodro/lerd/internal/atomicfile"
	"github.com/geodro/lerd/internal/config"
)

// SurfaceShare is the surface a share tool's executable runs under.
const SurfaceShare = "share"

// ShareTool is a public tunnel a plugin adds to lerd share and the dashboard's
// share menu. Lerd starts its run file in the foreground for as long as the
// tunnel lives, and stops it with SIGTERM to its process group.
type ShareTool struct {
	Name  string `yaml:"name" json:"name"`
	Label string `yaml:"label" json:"label"`
	Run   string `yaml:"run" json:"run"`
	// Binary gates this tool without making its plugin a missing dependency.
	Binary     string `yaml:"binary,omitempty" json:"binary,omitempty"`
	InstallURL string `yaml:"install_url,omitempty" json:"install_url,omitempty"`
	// Options are settings the user fills in from the share menu's cog or
	// lerd share:option, handed to run as LERD_OPTION_<KEY>.
	Options []ShareOption `yaml:"options,omitempty" json:"options,omitempty"`
}

// Installed checks the PATH the share executable will actually run with.
func (t ShareTool) Installed() bool {
	return t.Binary == "" || installed(t.Binary)
}

// ShareOption is one setting of a share tool.
type ShareOption struct {
	Key         string `yaml:"key" json:"key"`
	Label       string `yaml:"label" json:"label"`
	Type        string `yaml:"type" json:"type"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

// The option types. Like events, the list only grows: an older lerd refuses a
// type it does not know rather than showing the wrong field.
const (
	OptionText   = "text"
	OptionSecret = "secret"
)

var (
	optionTypes = map[string]bool{OptionText: true, OptionSecret: true}
	optionKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// PluginShareTool is a share tool together with the plugin that declares it.
type PluginShareTool struct {
	ShareTool
	Plugin *Plugin
}

// ID names the tool everywhere a built-in tool's name goes. The plugin's name
// in front means it can never clash with a built-in or another plugin's tool.
func (t PluginShareTool) ID() string { return t.Plugin.Name + ":" + t.Name }

// ShareTools lists every installed plugin's share tools.
func ShareTools() []PluginShareTool {
	loaded, _ := Load()
	var out []PluginShareTool
	for _, p := range loaded {
		for _, t := range p.ShareTools {
			out = append(out, PluginShareTool{ShareTool: t, Plugin: p})
		}
	}
	return out
}

// ShareToolByID returns the installed tool called id, or nil.
func ShareToolByID(id string) *PluginShareTool {
	for _, t := range ShareTools() {
		if t.ID() == id {
			return &t
		}
	}
	return nil
}

// ParseShareURL reads the one line a share tool prints to announce its public
// URL, {"lerd_url":"https://..."}. The key is lerd's own so a JSON log line
// with a url field, from the tool or a child it runs, is never mistaken for it.
func ParseShareURL(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "{") {
		return "", false
	}
	var answer struct {
		URL string `json:"lerd_url"`
	}
	if err := json.Unmarshal([]byte(line), &answer); err != nil {
		return "", false
	}
	u, err := url.Parse(answer.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", false
	}
	return answer.URL, true
}

func (p *Plugin) validateShareTools() error {
	seen := map[string]bool{}
	for _, t := range p.ShareTools {
		if err := p.checkNamed("share tool", t.Name, t.Run, seen); err != nil {
			return err
		}
		if t.Label == "" {
			return fmt.Errorf("share tool %q needs a label", t.Name)
		}
		if t.Binary != "" && !commandNameRe.MatchString(t.Binary) {
			return fmt.Errorf("share tool %q binary %q must be a command name, not a path", t.Name, t.Binary)
		}
		if t.InstallURL != "" {
			u, err := url.Parse(t.InstallURL)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
				return fmt.Errorf("share tool %q install_url must be an absolute HTTP or HTTPS URL without credentials", t.Name)
			}
			if t.Binary == "" {
				return fmt.Errorf("share tool %q install_url needs a binary", t.Name)
			}
		}
		if err := validateOptions(t); err != nil {
			return fmt.Errorf("share tool %q: %w", t.Name, err)
		}
	}
	return nil
}

func validateOptions(t ShareTool) error {
	seen := map[string]bool{}
	for _, o := range t.Options {
		if !optionKeyRe.MatchString(o.Key) {
			return fmt.Errorf("option key %q must be lowercase letters, digits and underscores", o.Key)
		}
		if seen[o.Key] {
			return fmt.Errorf("option %q is declared twice", o.Key)
		}
		seen[o.Key] = true
		if o.Label == "" {
			return fmt.Errorf("option %q needs a label", o.Key)
		}
		if !optionTypes[o.Type] {
			return fmt.Errorf("option %q has unknown type %q", o.Key, o.Type)
		}
	}
	return nil
}

// OptionState is an option as the share menu draws it. A secret's value never
// leaves the machine through it, only whether one is stored.
type OptionState struct {
	ShareOption
	Value string `json:"value,omitempty"`
	Set   bool   `json:"set"`
}

// optionsFile is where lerd keeps the tool's settings: lerd's own data rather
// than the plugin's folder, readable only by the user since secrets live there.
func (t PluginShareTool) optionsFile() string {
	return filepath.Join(shareOptionsDir(t.Plugin.Name), t.Name+".json")
}

func shareOptionsDir(plugin string) string {
	return filepath.Join(config.DataDir(), "share-options", plugin)
}

// lockShareOptions takes a plugin's settings lock, kept beside its folder
// rather than in it, so Remove can hold it while deleting the folder.
func lockShareOptions(plugin string) (func(), error) {
	path := shareOptionsDir(plugin) + ".lock"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		lock.Close()
	}, nil
}

func (t PluginShareTool) readOptions() (map[string]string, error) {
	data, err := os.ReadFile(t.optionsFile())
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	values := map[string]string{}
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("%s: %w", t.optionsFile(), err)
	}
	return values, nil
}

// SetOptions stores the given values; a key left out keeps its value and an
// empty one clears it. A key the tool does not declare is refused by name.
func (t PluginShareTool) SetOptions(changes map[string]string) error {
	path := t.optionsFile()
	config.GuardRealWrite(path)
	// The CLI and the dashboard can both save: the lock keeps one from
	// dropping the other's change, and the rename keeps a tunnel start from
	// reading half a file.
	unlock, err := lockShareOptions(t.Plugin.Name)
	if err != nil {
		return err
	}
	defer unlock()
	// Remove holds the same lock, so a save it raced is refused here rather
	// than writing a removed plugin's settings back.
	if _, err := os.Stat(filepath.Join(Dir(), t.Plugin.Name, ManifestFile)); err != nil {
		return fmt.Errorf("plugin %s is not installed", t.Plugin.Name)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	values, err := t.readOptions()
	if err != nil {
		return err
	}
	for k, v := range changes {
		if !slices.ContainsFunc(t.Options, func(o ShareOption) bool { return o.Key == k }) {
			return fmt.Errorf("share tool %s has no option %q", t.ID(), k)
		}
		if v == "" {
			delete(values, k)
		} else {
			values[k] = v
		}
	}
	data, err := json.Marshal(values)
	if err != nil {
		return err
	}
	_, err = atomicfile.WriteIfChanged(path, data, 0o600)
	return err
}

// OptionStatus lists the declared options with what is stored for each.
func (t PluginShareTool) OptionStatus() []OptionState {
	values, _ := t.readOptions()
	out := make([]OptionState, 0, len(t.Options))
	for _, o := range t.Options {
		v, set := values[o.Key]
		st := OptionState{ShareOption: o, Set: set}
		if o.Type != OptionSecret {
			st.Value = v
		}
		out = append(out, st)
	}
	return out
}

// OptionEnv is the stored options as the variables the run file gets. Values
// for keys the tool no longer declares are left out.
func (t PluginShareTool) OptionEnv() (map[string]string, error) {
	values, err := t.readOptions()
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for _, o := range t.Options {
		if v, ok := values[o.Key]; ok {
			env["LERD_OPTION_"+strings.ToUpper(o.Key)] = v
		}
	}
	return env, nil
}

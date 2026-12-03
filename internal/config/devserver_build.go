package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// DevServerBuild is the compile step of a server that cannot answer until it
// is built. Command runs before the server only when a Watch path changed, and
// a build page stands in for nginx's 502 while the port is down.
type DevServerBuild struct {
	Command string   `yaml:"command"`
	Watch   []string `yaml:"watch,omitempty"`
	// Page names the page shown while the server is down. "compiling" is the
	// only one; the key exists so another can be added without a new block.
	Page string `yaml:"page,omitempty"`
	// Output names the dev command's own lines that start and end a build, for
	// a command that rebuilds by itself (cargo watch, air), so its rebuilds
	// reach the Build tab and the build state too.
	Output *BuildOutput `yaml:"output,omitempty"`
}

// BuildOutput holds regular expressions matched against each line the dev
// command prints, with terminal colours removed. Failed is optional.
type BuildOutput struct {
	Start  string `yaml:"start"`
	Done   string `yaml:"done"`
	Failed string `yaml:"failed,omitempty"`

	StartRe, DoneRe, FailedRe *regexp.Regexp `yaml:"-"`
}

// BuildPages are the build page values this lerd knows.
var BuildPages = []string{"compiling"}

// BuildSpec returns the definition's build step, nil when it declares none. A
// value this lerd does not know is refused by name rather than guessed at.
func (d *FrameworkDevServer) BuildSpec() (*DevServerBuild, error) {
	if d == nil || d.Build == nil {
		return nil, nil
	}
	b := *d.Build
	if strings.TrimSpace(b.Command) == "" {
		return nil, fmt.Errorf("dev_server.build declares no command")
	}
	if b.Page == "" {
		b.Page = "compiling"
	}
	if b.Page != "compiling" {
		return nil, fmt.Errorf("dev_server.build.page %q is not one this lerd knows (want one of %v); update lerd to use it", b.Page, BuildPages)
	}
	if b.Output != nil {
		o := *b.Output
		if o.Start == "" || o.Done == "" || o.Failed == "" {
			return nil, fmt.Errorf("dev_server.build.output needs start, done and failed: a failed rebuild prints no done line")
		}
		for _, p := range []struct {
			key, src string
			dst      **regexp.Regexp
		}{{"start", o.Start, &o.StartRe}, {"done", o.Done, &o.DoneRe}, {"failed", o.Failed, &o.FailedRe}} {
			if p.src == "" {
				continue
			}
			re, err := regexp.Compile(p.src)
			if err != nil {
				return nil, fmt.Errorf("dev_server.build.output.%s: %v", p.key, err)
			}
			*p.dst = re
		}
		b.Output = &o
	}
	for _, w := range b.Watch {
		if filepath.IsAbs(w) || !filepath.IsLocal(filepath.Clean(w)) {
			return nil, fmt.Errorf("dev_server.build.watch %q must be a path inside the project", w)
		}
	}
	return &b, nil
}

// BuildFingerprint summarises the build command and the watched paths under dir,
// each file and directory by size and mtime, so a new command or an added or
// removed entry counts as a change. Missing paths are skipped.
func BuildFingerprint(dir string, spec *DevServerBuild) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", spec.Command)
	for _, w := range spec.Watch {
		root := filepath.Join(dir, w)
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			fmt.Fprintf(h, "%s\x00%d\x00%d\n", p, info.Size(), info.ModTime().UnixNano())
			return nil
		})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Build states a dev server's build can be in.
const (
	BuildStateBuilding = "building"
	BuildStateFailed   = "failed"
	BuildStateBuilt    = "built"
)

// BuildState is what the build step last did for one checkout. Built stays true
// once any build succeeded, which is what tells a rebuild from a first build.
type BuildState struct {
	State       string    `json:"state"`
	Built       bool      `json:"built"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	Started     time.Time `json:"started,omitempty"`
	Finished    time.Time `json:"finished,omitempty"`
}

// buildStatePath keys the state by checkout path, so each worktree builds and
// reports on its own.
func buildStatePath(sitePath string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(sitePath)))
	name := filepath.Base(sitePath) + "-" + hex.EncodeToString(sum[:])[:8]
	return filepath.Join(DataDir(), "devserver-build", name+".json")
}

// BuildLogPath is the file the last build's output is written to.
func BuildLogPath(sitePath string) string {
	return strings.TrimSuffix(buildStatePath(sitePath), ".json") + ".log"
}

// ReadBuildState returns the checkout's build state, the zero value when none
// was ever written.
func ReadBuildState(sitePath string) BuildState {
	var st BuildState
	data, err := os.ReadFile(buildStatePath(sitePath))
	if err == nil {
		_ = json.Unmarshal(data, &st)
	}
	return st
}

// WriteBuildState records the checkout's build state.
func WriteBuildState(sitePath string, st BuildState) error {
	p := buildStatePath(sitePath)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := p + ".tmp" + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// DevServerSocket says the server takes its listening socket from LISTEN_FDS, so
// a restart by its own watcher queues requests. Check gates it on the project:
// only an app written for it (Rust's listenfd) takes the socket over binding.
type DevServerSocket struct {
	Mode  string         `yaml:"mode"`
	Check *FrameworkRule `yaml:"check,omitempty"`
}

// SocketModes are the socket modes this lerd knows.
var SocketModes = []string{"inherit"}

// InheritsSocket reports whether lerd should hand the project at dir its
// listening socket. A mode this lerd does not know is refused by name.
func (d *FrameworkDevServer) InheritsSocket(dir string) (bool, error) {
	if d == nil || d.Socket == nil {
		return false, nil
	}
	if d.Socket.Mode != "inherit" {
		return false, fmt.Errorf("dev_server.socket.mode %q is not one this lerd knows (want one of %v); update lerd to use it", d.Socket.Mode, SocketModes)
	}
	return d.Socket.Check == nil || MatchesRule(dir, *d.Socket.Check), nil
}

// UnmarshalYAML takes `socket: inherit` as the block with no check.
func (s *DevServerSocket) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		s.Mode = value.Value
		return nil
	}
	type plain DevServerSocket
	return value.Decode((*plain)(s))
}

// BuildTool is a tool that makes a compiled server's builds faster or its
// restarts smoother. Doctor suggests it, never requires it, and never writes
// the snippet into the project: it prints what to add.
type BuildTool struct {
	Name string `yaml:"name"`
	// Binary lists the executables that each provide the tool; any one counts.
	Binary  []string          `yaml:"binary"`
	Why     string            `yaml:"why,omitempty"`
	Install string            `yaml:"install,omitempty"`
	Snippet *BuildToolSnippet `yaml:"snippet,omitempty"`
}

// BuildToolSnippet is the config that puts an installed tool to use. Files are
// where it may live, the first being where to add it; one that holds Contains
// means the tool is configured. A path starting ~/ is in the user's home.
type BuildToolSnippet struct {
	Files    []string `yaml:"files"`
	Contains string   `yaml:"contains"`
	Content  string   `yaml:"content"`
}

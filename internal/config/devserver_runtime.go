package config

import (
	"fmt"
	"regexp"
)

// DevServerRuntime is the toolchain a dev server needs on the host, installed
// with mise when none of its binaries is there.
type DevServerRuntime struct {
	// Name is the mise tool, such as rust, go, python or ruby.
	Name  string `yaml:"name"`
	Label string `yaml:"label,omitempty"`
	// Version is what mise installs; latest when empty.
	Version string `yaml:"version,omitempty"`
	// Binary lists the executables that each mean the runtime is there.
	Binary []string `yaml:"binary"`
}

var (
	runtimeNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9:_.-]*$`)
	runtimeVersionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	runtimeBinaryRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
)

// RuntimeSpec returns the declared runtime once it is safe to hand to mise, nil
// when there is none. A name or version that is not a plain token is refused.
func (d *FrameworkDevServer) RuntimeSpec() (*DevServerRuntime, error) {
	rt := d.Runtime
	if rt == nil {
		return nil, nil
	}
	if !runtimeNameRe.MatchString(rt.Name) {
		return nil, fmt.Errorf("dev_server.runtime.name %q is not a mise tool name", rt.Name)
	}
	if rt.Version != "" && !runtimeVersionRe.MatchString(rt.Version) {
		return nil, fmt.Errorf("dev_server.runtime.version %q is not a version", rt.Version)
	}
	if len(rt.Binary) == 0 {
		return nil, fmt.Errorf("dev_server.runtime %q names no binary", rt.Name)
	}
	for _, b := range rt.Binary {
		if !runtimeBinaryRe.MatchString(b) {
			return nil, fmt.Errorf("dev_server.runtime.binary %q is not a program name", b)
		}
	}
	return rt, nil
}

// Tool is the runtime as mise names it, tool@version.
func (rt *DevServerRuntime) Tool() string {
	v := rt.Version
	if v == "" {
		v = "latest"
	}
	return rt.Name + "@" + v
}

// DisplayName is the label, or the name when the definition gives none.
func (rt *DevServerRuntime) DisplayName() string {
	if rt.Label != "" {
		return rt.Label
	}
	return rt.Name
}

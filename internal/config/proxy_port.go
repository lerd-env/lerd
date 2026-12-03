package config

import (
	"regexp"
	"strconv"
)

// CanMovePort reports whether the dev server may start on another port: its
// framework says it binds the injected one, and the command names no port.
func (p *ProxyConfig) CanMovePort(fw *Framework) bool {
	if fw == nil || fw.DevServer == nil || !fw.DevServer.MovePort || p.Command == "" {
		return false
	}
	named := regexp.MustCompile(`(^|\D)` + strconv.Itoa(p.Port) + `(\D|$)`)
	return !named.MatchString(p.Command)
}

// ProjectProxy is the dev server lerd runs for dir: the .lerd.yaml proxy block over
// the framework's dev_server, or either alone; nil for a container project. An
// empty command in a block stays empty, a server the user starts.
func ProjectProxy(dir string, proj *ProjectConfig) *ProxyConfig {
	return projectProxy(dir, proj, GetFrameworkForDirLocal)
}

// ProjectProxyForLink is ProjectProxy for a link or init, which may fetch a
// definition this machine has not pulled yet; starts and pages read disk only.
func ProjectProxyForLink(dir string, proj *ProjectConfig) *ProxyConfig {
	return projectProxy(dir, proj, GetFrameworkForDir)
}

func projectProxy(dir string, proj *ProjectConfig, lookup func(name, dir string) (*Framework, bool)) *ProxyConfig {
	if proj == nil || proj.Container != nil && proj.Container.Port > 0 {
		return nil
	}
	name := proj.Framework
	if name == "" {
		name, _ = DetectFrameworkForDir(dir)
	}
	var ds *FrameworkDevServer
	if fw, ok := lookup(name, dir); ok && fw != nil {
		ds = fw.DevServer
	}
	if proj.Proxy == nil {
		if ds == nil || ds.Command == "" {
			return nil
		}
		return &ProxyConfig{Command: ds.Command, Port: ds.Port, PortEnvKey: ds.PortEnvKey, HostEnvKey: ds.HostEnvKey}
	}
	p := *proj.Proxy
	if ds != nil {
		if p.Port == 0 {
			p.Port = ds.Port
		}
		if p.PortEnvKey == "" {
			p.PortEnvKey = ds.PortEnvKey
		}
		if p.HostEnvKey == "" {
			p.HostEnvKey = ds.HostEnvKey
		}
	}
	return &p
}

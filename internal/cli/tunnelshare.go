package cli

import (
	"bufio"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/hostbin"
	"github.com/geodro/lerd/internal/plugins"
)

// Public tunnels started from the UI. Unlike LAN share proxies these are
// deliberately not persisted: a tunnel dies with lerd-ui and is never
// resurrected. Systemd kills the control group and Pdeathsig covers a
// non-systemd run; on macOS neither applies, so StopAllTunnels runs from the
// shutdown handler and anything that outlived a SIGKILL is reaped at the next
// start (see tunnel_reap.go).

// TunnelInfo describes a running tunnel for the sites payload. External marks
// one started by "lerd share" in a terminal rather than from the dashboard.
type TunnelInfo struct {
	Tool     string `json:"tool"`
	URL      string `json:"url"`
	External bool   `json:"external,omitempty"`
}

type tunnelProc struct {
	// domain is the one it sends requests to, fixed for as long as it runs.
	domain    string
	tool      string
	url       string
	cmd       *exec.Cmd
	stopProxy func()
	done      chan struct{}
	// container names the tunnel's container when the tool runs as one. Killing
	// the podman client does not stop it, so the name is what tears it down.
	container string
}

var (
	tunnelsMu sync.Mutex
	tunnels   = map[string]*tunnelProc{}
)

var tunnelStartTimeout = 45 * time.Second

// ShareToolStatus reports one tunnel tool and whether its binary is in PATH.
type ShareToolStatus struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	Binary    string `json:"binary"`
	Installed bool   `json:"installed"`
	// Containerised says the tool has no binary here but runs from a published
	// image instead, so the menu offers it rather than sending the user to an
	// install page they do not need.
	Containerised bool `json:"containerised,omitempty"`
	// NeedsToken says the image is the only route left and it cannot run
	// without a token, so the menu points at the token rather than at an
	// install page the user does not have to visit.
	NeedsToken bool   `json:"needs_token,omitempty"`
	InstallURL string `json:"install_url,omitempty"`
	// Options are the settings a plugin's tool declares, for the menu's cog.
	Options []plugins.OptionState `json:"options,omitempty"`
}

// ShareToolsInfo is the response for GET /api/share-tools.
type ShareToolsInfo struct {
	Tools   []ShareToolStatus `json:"tools"`
	Auto    string            `json:"auto,omitempty"`
	Default string            `json:"default,omitempty"`
	// BaseDomain is the Cloudflare-managed domain a share is served under, and
	// BaseDomainAnswered says whether that answer was remembered, so the share
	// menu knows whether it still has to ask.
	BaseDomain         string `json:"base_domain,omitempty"`
	BaseDomainAnswered bool   `json:"base_domain_answered,omitempty"`
	// NgrokTokenSet reports only whether a token is stored. The token itself is
	// a credential and never leaves the machine through this endpoint.
	NgrokTokenSet bool `json:"ngrok_token_set,omitempty"`
	// NgrokArgs are the extra flags every ngrok share passes to ngrok. Not a
	// credential, so unlike the token it is read back for the form to show.
	NgrokArgs string `json:"ngrok_args,omitempty"`
	// PublicBaseDomain is the domain a public (reverse-proxy) share is served
	// under, as "<site>.<base>". Empty when none is configured.
	PublicBaseDomain string `json:"public_base_domain,omitempty"`
}

var shareToolMeta = map[string]struct{ label, installURL string }{
	"ngrok":         {"ngrok", "https://ngrok.com/download"},
	"cloudflare":    {"Cloudflare Tunnel", "https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/"},
	"expose":        {"Expose", "https://expose.dev"},
	"serveo":        {"Serveo", ""},
	"localhost-run": {"localhost.run", ""},
	"pinggy":        {"Pinggy", ""},
}

// ShareTools reports every supported tunnel tool, which ones are installed,
// and what the auto pick would use right now.
func ShareTools() ShareToolsInfo {
	defaultTool, baseDomain, answered, ngrokToken, ngrokArgs := "", "", false, "", ""
	if cfg, err := config.LoadGlobal(); err == nil {
		defaultTool = cfg.Share.DefaultTool
		baseDomain, answered = cfg.Share.BaseDomain, cfg.Share.BaseDomainAnswered
		ngrokToken, ngrokArgs = cfg.Share.NgrokToken, cfg.Share.NgrokArgs
	}
	info := ShareToolsInfo{
		Default:            defaultTool,
		Auto:               autoShareToolName(defaultTool, ngrokToken),
		BaseDomain:         baseDomain,
		BaseDomainAnswered: answered,
		NgrokTokenSet:      ngrokToken != "",
		NgrokArgs:          ngrokArgs,
		PublicBaseDomain:   PublicBaseDomain(),
	}
	for _, t := range shareTools {
		meta := shareToolMeta[t.name]
		_, found := hostbin.Look(t.binary)
		// ngrok is the one tool with a published image, so a missing binary is
		// only a dead end when there is no token to run the image with.
		image := !found && t.name == "ngrok"
		info.Tools = append(info.Tools, ShareToolStatus{
			Name:          t.name,
			Label:         meta.label,
			Binary:        t.binary,
			Installed:     found || (image && ngrokToken != ""),
			Containerised: image && ngrokToken != "",
			NeedsToken:    image && ngrokToken == "",
			InstallURL:    meta.installURL,
		})
	}
	// A missing binary disables the menu row without hiding the tool.
	for _, t := range plugins.ShareTools() {
		binary := t.Binary
		if binary == "" {
			binary = t.Plugin.Name
		}
		info.Tools = append(info.Tools, ShareToolStatus{
			Name:       t.ID(),
			Label:      t.Label,
			Binary:     binary,
			Installed:  t.Installed(),
			InstallURL: t.InstallURL,
			Options:    t.OptionStatus(),
		})
	}
	return info
}

// autoShareToolName mirrors pickShareTool's auto-detect order without its
// side effects, so the UI can display what a bare start would pick.
func autoShareToolName(defaultTool, ngrokToken string) string {
	if bin, ok := shareToolBinary(defaultTool); ok {
		if _, found := hostbin.Look(bin); found {
			return defaultTool
		}
	}
	if defaultTool == "ngrok" && ngrokToken != "" {
		return "ngrok"
	}
	if t := plugins.ShareToolByID(defaultTool); t != nil {
		if t.Installed() {
			return defaultTool
		}
		return ""
	}
	for _, name := range []string{"ngrok", "cloudflare", "expose"} {
		bin, _ := shareToolBinary(name)
		if _, found := hostbin.Look(bin); found {
			return name
		}
	}
	// Mirrors pickShareTool: with nothing installed, a stored token puts ngrok
	// ahead of the SSH fallback.
	if ngrokToken != "" {
		return "ngrok"
	}
	if _, found := hostbin.Look("ssh"); found {
		return "localhost-run"
	}
	return ""
}

// resolveTunnelTool maps a UI tool name to the shareTool the CLI flags would
// produce. Empty or "auto" runs the same auto-detection as a bare lerd share.
func resolveTunnelTool(name, defaultTool, ngrokToken, pinggyToken string) (*shareTool, error) {
	var ngrok, cloudflare, expose, serveo, localhostRun, pinggy bool
	switch name {
	case "", "auto":
	case "ngrok":
		ngrok = true
	case "cloudflare":
		cloudflare = true
	case "expose":
		expose = true
	case "serveo":
		serveo = true
	case "localhost-run":
		localhostRun = true
	case "pinggy":
		pinggy = true
	default:
		if t := plugins.ShareToolByID(name); t != nil {
			if err := checkPluginShareBinary(t); err != nil {
				return nil, err
			}
			return &shareTool{mode: shareModePlugin, plugin: t}, nil
		}
		return nil, fmt.Errorf("unknown tunnel tool %q: use %s, or auto", name, strings.Join(shareToolNames(), ", "))
	}
	if name != "" && name != "auto" {
		defaultTool = ""
	}
	return pickShareTool(ngrok, cloudflare, expose, serveo, localhostRun, pinggy, "", defaultTool, ngrokToken, pinggyToken)
}

func shareToolCanonicalName(t *shareTool) string {
	switch t.mode {
	case shareModeNgrok:
		return "ngrok"
	case shareModeCloudflare:
		return "cloudflare"
	case shareModeExpose:
		return "expose"
	case shareModeSSH:
		return t.ssh.name
	case shareModePlugin:
		return t.plugin.ID()
	}
	return ""
}

var tunnelURLPatterns = map[string][]*regexp.Regexp{
	"ngrok":      {regexp.MustCompile(`"url":"(https://[^"]+)"`)},
	"cloudflare": {regexp.MustCompile(`(https://[a-z0-9-]+\.trycloudflare\.com)`)},
	"expose": {
		regexp.MustCompile(`(?i)(?:expose-url|public https):\s*(https?://\S+)`),
		regexp.MustCompile(`(https://[a-zA-Z0-9.-]+\.sharedwithexpose\.com\S*)`),
		// A custom domain is announced only on the "Public URL" row of the connection table.
		regexp.MustCompile(`(?i)public url\b.*?(https?://[^\s│|\x1b]+)`),
	},
	"serveo":        {regexp.MustCompile(`(https://[a-zA-Z0-9.-]+\.serveo\.net\S*)`)},
	"localhost-run": {regexp.MustCompile(`(https://[a-z0-9-]+\.lhr\.life\S*)`)},
	// Pinggy has handed out *.free.pinggy.net, *.pinggy.link and
	// *.pinggy-free.link shapes, so the pattern accepts any of them rather
	// than pinning one tier's spelling.
	"pinggy": {regexp.MustCompile(`(https://[a-zA-Z0-9.-]+\.pinggy(?:-free)?\.(?:net|link)\S*)`)},
}

// parseTunnelURL extracts the public URL from one line of tool output.
func parseTunnelURL(tool, line string) (string, bool) {
	// Only a plugin tool's name carries a colon, and a plugin announces its
	// URL in one agreed line rather than in output lerd has to learn.
	if strings.Contains(tool, ":") {
		return plugins.ParseShareURL(line)
	}
	for _, re := range tunnelURLPatterns[tool] {
		if m := re.FindStringSubmatch(line); m != nil {
			return m[1], true
		}
	}
	return "", false
}

// cloudflareConnected matches the line a named tunnel logs once it is carrying
// traffic. Both spellings cloudflared has used are accepted.
var cloudflareConnected = regexp.MustCompile(`(?i)(registered tunnel connection|connection [0-9a-f-]+ registered)`)

// tunnelURLFromLine reports the public URL a line of output announces. A named
// Cloudflare tunnel serves a hostname that is known before it starts, so there
// the scan waits for the connection to register and reports that hostname.
func tunnelURLFromLine(tool, known, line string) (string, bool) {
	if known != "" {
		return known, cloudflareConnected.MatchString(line)
	}
	return parseTunnelURL(tool, line)
}

// tunnelKey identifies a running tunnel. A worktree fronts its own domain, so
// it gets a key of its own rather than replacing the parent site's tunnel. The
// bare site name is kept as the key for the site itself.
func tunnelKey(siteName, branch string) string {
	if branch == "" {
		return siteName
	}
	return siteName + "@" + branch
}

// tunnelStatusByKey returns the running tunnel registered under key, falling
// back to one a "lerd share" in a terminal recorded for us.
func tunnelStatusByKey(key string) (TunnelInfo, bool) {
	tunnelsMu.Lock()
	p := tunnels[key]
	tunnelsMu.Unlock()
	if p != nil && p.url != "" {
		return TunnelInfo{Tool: p.tool, URL: p.url}, true
	}
	return cliTunnelStatus(key)
}

// TunnelStatus returns the running tunnel for a site, or for one of its
// worktrees when branch is set, if one has a URL yet.
func TunnelStatus(siteName, branch string) (TunnelInfo, bool) {
	return tunnelStatusByKey(tunnelKey(siteName, branch))
}

// TunnelActive reports whether a tunnel is running OR still opening for the site
// (or worktree). Unlike TunnelStatus it is true during the open window before a
// URL arrives, so a competing public share can be refused for that window too.
func TunnelActive(siteName, branch string) bool {
	key := tunnelKey(siteName, branch)
	tunnelsMu.Lock()
	_, inProc := tunnels[key]
	tunnelsMu.Unlock()
	if inProc {
		return true
	}
	_, ok := cliTunnelStatus(key)
	return ok
}

// resolveShareBaseDomain settles which base domain a start serves under. One
// given for this run only works with Cloudflare Tunnel, the same way --domain
// does; the configured one simply does not apply to the other tools.
func resolveShareBaseDomain(tool *shareTool, requested, configured string) (string, error) {
	d, err := normalizeBaseDomain(requested)
	if err != nil {
		return "", err
	}
	if tool.mode != shareModeCloudflare {
		if d != "" {
			return "", fmt.Errorf("a base domain only works with Cloudflare Tunnel, pick that tool instead")
		}
		return "", nil
	}
	if d == "" {
		d = configured
	}
	return d, nil
}

// SetShareBaseDomain records the answer to the base-domain question. remember
// false forgets it, so the next share asks again.
func SetShareBaseDomain(baseDomain string, remember bool) error {
	domain, err := normalizeBaseDomain(baseDomain)
	if err != nil {
		return err
	}
	if !remember {
		domain = ""
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	if cfg.Share.BaseDomain == domain && cfg.Share.BaseDomainAnswered == remember {
		return nil
	}
	cfg.Share.BaseDomain, cfg.Share.BaseDomainAnswered = domain, remember
	return config.SaveGlobal(cfg)
}

// SetShareNgrokArgs stores the extra flags every ngrok share passes to ngrok,
// or clears them when empty. They are checked here rather than at share time,
// so a typo is caught while it is still being typed.
func SetShareNgrokArgs(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		args, err := splitNgrokArgs(raw)
		if err != nil {
			return err
		}
		if err := validateNgrokArgs(args, false); err != nil {
			return err
		}
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	if cfg.Share.NgrokArgs == raw {
		return nil
	}
	cfg.Share.NgrokArgs = raw
	return config.SaveGlobal(cfg)
}

// SetShareNgrokToken stores the ngrok auth token, or clears it when empty.
func SetShareNgrokToken(token string) error {
	return setShareToken(token, func(cfg *config.GlobalConfig) *string { return &cfg.Share.NgrokToken })
}

// SetSharePinggyToken stores the Pinggy access token, or clears it when empty.
func SetSharePinggyToken(token string) error {
	return setShareToken(token, func(cfg *config.GlobalConfig) *string { return &cfg.Share.PinggyToken })
}

// setShareToken writes one provider's token. The config file holds a credential
// once any token is set, so it is written back with owner-only permissions.
func setShareToken(token string, field func(*config.GlobalConfig) *string) error {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	token = strings.TrimSpace(token)
	stored := field(cfg)
	if *stored == token {
		return nil
	}
	*stored = token
	if err := config.SaveGlobal(cfg); err != nil {
		return err
	}
	if token == "" {
		return nil
	}
	// WriteFile keeps an existing file's mode, so tightening it once holds for
	// every later save rather than being widened back to the default.
	return os.Chmod(config.GlobalConfigFile(), 0600)
}

// TunnelStart starts a public tunnel for the site, or for one of its worktrees
// when branch is set, and blocks until the tool reports its public URL. An empty
// toolName auto-picks like the CLI does. baseDomain serves the site on
// "<site>.<base domain>" through a Cloudflare named tunnel for this run;
// empty falls back to the configured one.
func TunnelStart(siteName, branch, toolName, baseDomain string) (string, error) {
	// A site is exposed one way at a time: refuse a tunnel while a reverse-proxy
	// public share or a LAN share is live for the same target.
	if (branch == "" && (PublicShareRunning(siteName) || LANShareRunning(siteName))) ||
		(branch != "" && (PublicShareWorktreeRunning(siteName, branch) || LANShareWorktreeRunning(siteName, branch))) {
		return "", errShareBusy
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return "", err
	}
	target, err := shareTargetFor(site, branch)
	if err != nil {
		return "", err
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return "", err
	}
	httpPort, httpsPort := config.NginxPorts()
	tool, err := resolveTunnelTool(toolName, cfg.Share.DefaultTool, cfg.Share.NgrokToken, cfg.Share.PinggyToken)
	if err != nil {
		return "", err
	}
	if err := applyNgrokArgs(tool, "", cfg.Share.NgrokArgs); err != nil {
		return "", err
	}
	base, err := resolveShareBaseDomain(tool, baseDomain, cfg.Share.BaseDomain)
	if err != nil {
		return "", err
	}

	// A named tunnel serves a hostname known before it starts, so the scan has
	// nothing to parse out of the output and waits for the connection instead.
	tunnelName, known := "", ""
	if base != "" {
		hostname, hErr := shareHostname(target.domain, cfg.DNS.TLD, base)
		if hErr != nil {
			return "", hErr
		}
		if tunnelName, err = ensureCloudflareTunnel(target.name, hostname, false); err != nil {
			return "", err
		}
		known = "https://" + hostname
	}

	cmd, stopProxy, err := buildTunnelCommand(tool, tunnelName, target, httpPort, httpsPort, true)
	if err != nil {
		return "", err
	}
	container := ""
	if tool.mode == shareModeNgrok && tool.ngrok.container {
		container = ngrokContainerName(target.name, "")
	}
	return startTunnelProcess(tunnelKey(siteName, branch), target.domain, shareToolCanonicalName(tool), cmd, stopProxy, tunnelStartTimeout, known, container)
}

// startTunnelProcess runs the tool, scans its output for the public URL, and
// registers the tunnel under key. It replaces any tunnel already running for
// that key. After a successful Start the exit watcher owns stopProxy.
func startTunnelProcess(key, domain, toolName string, cmd *exec.Cmd, stopProxy func(), timeout time.Duration, known, container string) (string, error) {
	stopTunnelByKey(key)
	if stopProxy == nil {
		stopProxy = func() {}
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stopProxy()
		return "", err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		stopProxy()
		return "", err
	}
	cmd.SysProcAttr = tunnelSysProcAttr()
	if err := cmd.Start(); err != nil {
		stopProxy()
		return "", err
	}

	p := &tunnelProc{domain: domain, tool: toolName, cmd: cmd, stopProxy: stopProxy, done: make(chan struct{}), container: container}
	tunnelsMu.Lock()
	tunnels[key] = p
	tunnelsMu.Unlock()
	recordTunnel(cmd.Process.Pid, cmd.Args)

	urlCh := make(chan string, 1)
	var tailMu sync.Mutex
	var tail []string
	var readers sync.WaitGroup
	scan := func(r io.Reader) {
		defer readers.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 256*1024)
		for sc.Scan() {
			line := sc.Text()
			tailMu.Lock()
			if tail = append(tail, line); len(tail) > 12 {
				tail = tail[1:]
			}
			tailMu.Unlock()
			if u, ok := tunnelURLFromLine(toolName, known, line); ok {
				select {
				case urlCh <- u:
				default:
				}
			}
		}
	}
	readers.Add(2)
	go scan(stdout)
	go scan(stderr)
	go func() {
		readers.Wait()
		_ = cmd.Wait()
		stopProxy()
		forgetTunnel(cmd.Process.Pid)
		close(p.done)
		tunnelsMu.Lock()
		if tunnels[key] == p {
			delete(tunnels, key)
		}
		tunnelsMu.Unlock()
	}()

	select {
	case u := <-urlCh:
		tunnelsMu.Lock()
		p.url = u
		tunnelsMu.Unlock()
		return u, nil
	case <-p.done:
		tailMu.Lock()
		out := strings.TrimSpace(strings.Join(tail, "\n"))
		tailMu.Unlock()
		return "", fmt.Errorf("%s exited before printing a public URL: %s", toolName, out)
	case <-time.After(timeout):
		tunnelsMu.Lock()
		if tunnels[key] == p {
			delete(tunnels, key)
		}
		tunnelsMu.Unlock()
		killTunnel(p)
		return "", fmt.Errorf("timed out waiting for %s to print a public URL", toolName)
	}
}

// TunnelStop stops the tunnel for a site, or for one of its worktrees when
// branch is set, wherever it was started from. A no-op when none is running.
// Our own tunnel is the one the dashboard is showing when both exist, so that
// is the one a stop acts on; the CLI share behind it stays up and takes over
// the display.
func TunnelStop(siteName, branch string) error {
	key := tunnelKey(siteName, branch)
	if !stopTunnelByKey(key) {
		stopCLITunnel(key)
	}
	return nil
}

// StopSiteTunnels kills the site's own tunnel and every tunnel its worktrees
// hold, whether started by the daemon or recorded by a `lerd share` in a
// terminal. Worktrees tunnel their own domain under a key of their own, so
// stopping the site's key alone leaves them pointed at a site that is gone.
func StopSiteTunnels(siteName string) {
	for _, k := range siteTunnelKeys(siteName) {
		if !stopTunnelByKey(k) {
			stopCLITunnel(k)
		}
	}
}

// stopMovedTunnels stops the tunnels under key, the daemon's and a terminal's,
// that send requests to another domain than the one their target answers on now.
func stopMovedTunnels(key, domain string) {
	tunnelsMu.Lock()
	p := tunnels[key]
	tunnelsMu.Unlock()
	if p != nil && p.domain != "" && p.domain != domain {
		stopTunnelByKey(key)
	}
	if st, ok := readTunnelStates()[key]; ok && st.Domain != "" && st.Domain != domain {
		stopCLITunnel(key)
	}
}

// siteTunnelKeys lists the site's own tunnel key and those its worktrees and
// instances hold, the daemon's and the ones a terminal recorded.
func siteTunnelKeys(siteName string) []string {
	keys := map[string]bool{siteName: true}
	tunnelsMu.Lock()
	for k := range tunnels {
		if tunnelKeyBelongsToSite(k, siteName) {
			keys[k] = true
		}
	}
	tunnelsMu.Unlock()
	for k := range readTunnelStates() {
		if tunnelKeyBelongsToSite(k, siteName) {
			keys[k] = true
		}
	}
	return slices.Sorted(maps.Keys(keys))
}

// tunnelKeyBelongsToSite reports whether a tunnel key is the site's own or one
// of its worktrees'. The separator matters: acme-shop is not a worktree of acme.
func tunnelKeyBelongsToSite(key, siteName string) bool {
	return key == siteName || strings.HasPrefix(key, siteName+"@")
}

// stopTunnelByKey kills the tunnel registered under key and reports whether
// there was one.
func stopTunnelByKey(key string) bool {
	tunnelsMu.Lock()
	p := tunnels[key]
	delete(tunnels, key)
	tunnelsMu.Unlock()
	if p == nil {
		return false
	}
	killTunnel(p)
	return true
}

// StopAllTunnels kills every running tunnel.
func StopAllTunnels() {
	tunnelsMu.Lock()
	procs := make([]*tunnelProc, 0, len(tunnels))
	for name, p := range tunnels {
		procs = append(procs, p)
		delete(tunnels, name)
	}
	tunnelsMu.Unlock()
	for _, p := range procs {
		killTunnel(p)
	}
}

// killTunnel terminates the whole process group (ssh and cloudflared may have
// children) and escalates to SIGKILL if it lingers.
func killTunnel(p *tunnelProc) {
	// The container is removed either way: the escalation below ends with a
	// SIGKILL the client cannot forward, which would leave the tunnel serving.
	defer removeNgrokContainer(p.container)
	if p.cmd.Process == nil {
		return
	}
	pgid := -p.cmd.Process.Pid
	_ = syscall.Kill(pgid, syscall.SIGTERM)
	if groupGone(p.done, pgid, 3*time.Second) {
		return
	}
	_ = syscall.Kill(pgid, syscall.SIGKILL)
	groupGone(p.done, pgid, 3*time.Second)
}

// groupGone waits for the leader to be reaped and every process of its group
// to be gone. The leader exiting is not enough: a child it started can outlive
// it, and once the share is forgotten nothing would stop that child.
func groupGone(done <-chan struct{}, pgid int, timeout time.Duration) bool {
	deadline := time.After(timeout)
	select {
	case <-done:
	case <-deadline:
		return false
	}
	for syscall.Kill(pgid, 0) == nil {
		select {
		case <-deadline:
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
	return true
}

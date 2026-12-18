package cli

import (
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/hostbin"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/spf13/cobra"
)

// NewShareCmd returns the share command.
func NewShareCmd() *cobra.Command {
	var useNgrok bool
	var useCloudflare bool
	var useExpose bool
	var useServeo bool
	var useLocalhostRun bool
	var usePinggy bool
	var domain string
	var token string
	var ngrokArgs string
	var toolName string
	var instance string

	cmd := &cobra.Command{
		Use:   "share [site]",
		Short: "Expose the current site publicly via a tunnel",
		Long: `Starts a public tunnel to the current site.

Auto-detection order: ngrok → Cloudflare Tunnel → Expose → localhost.run (SSH, no signup).

Supported tools:
  ngrok          https://ngrok.com/download
  cloudflared    https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/
  expose         https://expose.dev
  localhost.run  free SSH tunnel, no account needed (--localhost-run)
  serveo.net     free SSH tunnel, no account needed (--serveo)
  Pinggy         free SSH tunnel, no account needed (--pinggy); a token from
                 "lerd share:token pinggy" gives a stable subdomain

A default tool can be set with "lerd share:tool"; flags override it per run.
--tool picks any tool by the name "lerd share:tool" lists, including the
tools installed plugins add, which have no flag of their own.

--domain selects Cloudflare Tunnel on its own: a named tunnel is created (or
reused) and the given hostname is routed to it, so the site is served on your
own domain instead of a random trycloudflare.com URL. The domain's DNS must be
managed by Cloudflare. With --ngrok it pins the tunnel to a domain reserved on
your ngrok account instead, which has to exist there already.

A base domain set with "lerd share:domain" does the same without the flag: a
Cloudflare share is served on "<site>.<base domain>".

--ngrok-args passes flags straight to ngrok for this run, for the features lerd
has no setting of its own for (--host-header=rewrite, --traffic-policy-file).
"lerd share:ngrok-args" stores them for every share, including from the
dashboard.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return runShare(args, instance, useNgrok, useCloudflare, useExpose, useServeo, useLocalhostRun, usePinggy, domain, token, ngrokArgs, toolName)
		},
	}

	cmd.Flags().BoolVar(&useNgrok, "ngrok", false, "Use ngrok")
	cmd.Flags().BoolVar(&useCloudflare, "cloudflare", false, "Use Cloudflare Tunnel (cloudflared)")
	cmd.Flags().BoolVar(&useExpose, "expose", false, "Use Expose")
	cmd.Flags().BoolVar(&useServeo, "serveo", false, "Use serveo.net (SSH, no signup)")
	cmd.Flags().BoolVar(&useLocalhostRun, "localhost-run", false, "Use localhost.run (SSH, no signup)")
	cmd.Flags().BoolVar(&usePinggy, "pinggy", false, "Use Pinggy (SSH, no signup)")
	cmd.Flags().StringVar(&domain, "domain", "", "Serve on your own Cloudflare-managed hostname (implies Cloudflare Tunnel)")
	cmd.Flags().StringVar(&token, "token", "", "Auth token for this run, overriding the stored one (ngrok, or Pinggy with --pinggy)")
	cmd.Flags().StringVar(&toolName, "tool", "", "Use the tool with this name, as \"lerd share:tool\" lists them")
	cmd.Flags().StringVarP(&instance, "instance", "i", "", "share one instance of an app with instances, instead of the main")
	cmd.Flags().StringVar(&ngrokArgs, "ngrok-args", "", "Extra flags passed straight to ngrok for this run, overriding the stored ones")
	return cmd
}

type shareMode int

const (
	shareModeNgrok      shareMode = iota
	shareModeExpose     shareMode = iota
	shareModeSSH        shareMode = iota
	shareModeCloudflare shareMode = iota
	shareModePlugin     shareMode = iota
)

type shareTool struct {
	mode   shareMode
	ssh    sshProvider // only for shareModeSSH
	domain string      // only for shareModeCloudflare: user's own hostname (named tunnel)
	// ngrok / ngrokToken are only for shareModeNgrok: which route runs the
	// tool, and the token that authenticates it on either of them.
	ngrok      ngrokRunner
	ngrokToken string
	plugin     *plugins.PluginShareTool // only for shareModePlugin
}

// sshProvider is the connection shape of one SSH tunnel provider. The providers
// disagree on every part of the invocation, so the mode carries the whole shape
// rather than just a host.
type sshProvider struct {
	name string // canonical tool name
	host string
	port int    // 0 uses ssh's default port
	user string // "" connects without a user part
	// remotePort is the remote side of the -R forward; "0" asks the server to
	// pick one, which is how Pinggy allocates a tunnel.
	remotePort string
}

var sshProviders = map[string]sshProvider{
	"serveo":        {name: "serveo", host: "serveo.net", user: "nokey", remotePort: "80"},
	"localhost-run": {name: "localhost-run", host: "localhost.run", user: "nokey", remotePort: "80"},
	"pinggy":        {name: "pinggy", host: "free.pinggy.io", port: 443, remotePort: "0"},
}

// pinggyProHost serves tokened Pinggy tunnels; the token rides as the SSH user.
const pinggyProHost = "pro.pinggy.io"

// pinggySSHProvider is the pinggy entry with the stored token applied: a token
// moves the connection to the pro endpoint and becomes the SSH user.
func pinggySSHProvider(token string) sshProvider {
	p := sshProviders["pinggy"]
	if token != "" {
		p.host, p.user = pinggyProHost, token
	}
	return p
}

func runShare(args []string, instance string, useNgrok, useCloudflare, useExpose, useServeo, useLocalhostRun, usePinggy bool, domain, token, ngrokArgs, toolName string) error {
	if toolName != "" && (useNgrok || useCloudflare || useExpose || useServeo || useLocalhostRun || usePinggy || domain != "") {
		return fmt.Errorf("--tool picks the tool on its own, drop the other tool flags and --domain")
	}
	site, branch, err := resolveShareSite(args)
	if err != nil {
		return err
	}
	if branch, err = shareKey(site, branch, instance); err != nil {
		return err
	}
	target, err := shareTargetFor(site, branch)
	if err != nil {
		return err
	}

	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	ngrokToken, pinggyToken := shareTokens(cfg.Share.NgrokToken, cfg.Share.PinggyToken, token, usePinggy || toolName == "pinggy")

	var tool *shareTool
	if toolName != "" {
		tool, err = resolveTunnelTool(toolName, "", ngrokToken, pinggyToken)
	} else {
		tool, err = pickShareTool(useNgrok, useCloudflare, useExpose, useServeo, useLocalhostRun, usePinggy, domain, cfg.Share.DefaultTool, ngrokToken, pinggyToken)
	}
	if err != nil {
		return err
	}
	if err := applyNgrokArgs(tool, ngrokArgs, cfg.Share.NgrokArgs); err != nil {
		return err
	}

	// A configured base domain serves the site on "<site>.<base>" without the
	// flag, so a bare share matches what the dashboard does.
	if tool.mode == shareModeCloudflare && tool.domain == "" && cfg.Share.BaseDomain != "" {
		if tool.domain, err = shareHostname(target.domain, cfg.DNS.TLD, cfg.Share.BaseDomain); err != nil {
			return err
		}
	}

	fmt.Printf("Sharing %s...\n", target.domain)
	fmt.Println("Press Ctrl+C to stop.")
	fmt.Println()

	tunnelName := ""
	if tool.mode == shareModeCloudflare && tool.domain != "" {
		if tunnelName, err = ensureCloudflareTunnel(target.name, tool.domain, true); err != nil {
			return err
		}
		fmt.Printf("Public URL: https://%s\n\n", tool.domain)
	}

	cmd, stop, err := buildTunnelCommand(tool, tunnelName, target, false)
	if err != nil {
		return err
	}
	defer stop()

	// Record the share so the dashboard shows it like one of its own, teeing
	// the tool's output through the recorder to catch the URL it announces.
	key := tunnelKey(site.Name, branch)
	state := tunnelState{Site: site.Name, Branch: branch, Tool: shareToolCanonicalName(tool), PID: os.Getpid(), Domain: target.domain}
	switch {
	case tool.domain != "":
		state.URL = "https://" + tool.domain
	case tool.ngrok.domain != "":
		state.URL = ngrokURL(tool.ngrok.domain)
	}
	recorder := newTunnelStateWriter(key, state)
	defer recorder.clear()

	// A plugin's script may start the real tunnel as a child, so it runs in a
	// group of its own and is stopped as a group, as the dashboard stops it.
	group := tool.mode == shareModePlugin
	if group {
		cmd.SysProcAttr = tunnelSysProcAttr()
	} else {
		cmd.Stdin = os.Stdin
	}
	cmd.Stdout = io.MultiWriter(os.Stdout, recorder)
	cmd.Stderr = io.MultiWriter(os.Stderr, recorder)

	// The dashboard stops a CLI share by signalling this process, which the
	// tool itself never sees, so pass it on and let the run end normally.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	return runUntilStopped(cmd, group, sigs)
}

// shareTokens lays a --token over the stored ones for a single run, without
// replacing them. It goes to Pinggy when Pinggy was picked explicitly, by
// --pinggy or --tool pinggy, and keeps meaning ngrok everywhere else.
func shareTokens(storedNgrok, storedPinggy, flag string, pinggy bool) (ngrok, pinggyToken string) {
	switch {
	case flag == "":
		return storedNgrok, storedPinggy
	case pinggy:
		return storedNgrok, flag
	default:
		return flag, storedPinggy
	}
}

// runUntilStopped runs cmd until it exits, or until a signal asks it to stop. A
// group is out of Ctrl+C's reach, so it gets the dashboard's SIGTERM, then
// SIGKILL, or a tool ignoring SIGTERM would hang the share.
func runUntilStopped(cmd *exec.Cmd, group bool, sigs <-chan os.Signal) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(exited)
	}()
	select {
	case <-exited:
		return waitErr
	case <-sigs:
	}
	if group {
		killTunnel(&tunnelProc{cmd: cmd, done: exited})
		return nil
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	<-exited
	return nil
}

// shareTarget is what a tunnel fronts: the domain nginx routes on and whether
// that vhost is served over HTTPS. A worktree resolves to its own subdomain
// under the parent's TLS state, the same way the LAN share proxy does.
type shareTarget struct {
	// name identifies the target when a tool needs a stable handle for it,
	// which today is the Cloudflare named tunnel.
	name    string
	domain  string
	secured bool
	// storage is the site's bucket on lerd's RustFS, served through the tunnel
	// with the site; nil when it keeps no files there.
	storage *shareStorage
}

// checkoutLabel is the one DNS label a CheckoutKey is shared under beside the
// site's name: "eu", "eu--feat" for eu in a worktree, whose two dashes no branch
// slug holds, or a worktree's own label, which domain starts with.
func checkoutLabel(key, domain string) string {
	branch, instance := config.SplitCheckoutKey(key)
	if branch == "" {
		return instance
	}
	if instance == "" {
		label, _, _ := strings.Cut(domain, ".")
		return label
	}
	return instance + "--" + gitpkg.SanitizeBranch(branch)
}

// shareTargetFor resolves a site, or the worktree or instance a
// config.CheckoutKey names, to the domain a tunnel should front.
func shareTargetFor(site *config.Site, key string) (shareTarget, error) {
	domain, err := siteops.CheckoutDomain(site, key)
	if err != nil {
		return shareTarget{}, err
	}
	branch, _ := config.SplitCheckoutKey(key)
	name, path := site.Name, site.Path
	if key != "" {
		name = site.Name + "-" + checkoutLabel(key, domain)
	}
	if branch != "" {
		// a worktree keeps its own env file, and with it a bucket of its own
		wts, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
		if err != nil {
			return shareTarget{}, fmt.Errorf("detecting worktrees: %w", err)
		}
		i := slices.IndexFunc(wts, func(wt gitpkg.Worktree) bool { return wt.Branch == branch })
		if i < 0 {
			return shareTarget{}, fmt.Errorf("no worktree for branch %q on %s", branch, site.Name)
		}
		path = wts[i].Path
	}
	return shareTarget{name: name, domain: domain, secured: site.Secured, storage: siteShareStorage(path)}, nil
}

// normalizeBaseDomain cleans up what a user typed for a Cloudflare base domain
// and rejects anything that is not a bare registrable domain. Empty stays
// empty: that means "no base domain", not a mistake.
func normalizeBaseDomain(s string) (string, error) {
	d := strings.Trim(strings.ToLower(strings.TrimSpace(s)), ".")
	if d == "" {
		return "", nil
	}
	if strings.ContainsAny(d, "/:@ \t") || strings.HasPrefix(d, "*") {
		return "", fmt.Errorf("base domain %q must be a bare domain like example.com, without a scheme, port, path or wildcard", s)
	}
	if !strings.Contains(d, ".") {
		return "", fmt.Errorf("base domain %q needs at least one dot, like example.com", s)
	}
	for _, label := range strings.Split(d, ".") {
		if !isDNSLabel(label) {
			return "", fmt.Errorf("base domain %q is not a valid domain name", s)
		}
	}
	return d, nil
}

// isDNSLabel reports whether s is usable as one label of a hostname.
func isDNSLabel(s string) bool {
	if s == "" || len(s) > 63 || strings.HasPrefix(s, "-") || strings.HasSuffix(s, "-") {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// shareHostLabel is the single label a site is served under on a base domain.
// It comes from the domain the user picked, not from the folder the project
// happens to sit in, so scorediviner.test is shared as scorediviner. A
// worktree's subdomain flattens into that same label, because a Cloudflare
// certificate covers one level of subdomain and no more.
func shareHostLabel(domain, tld string) string {
	d := strings.Trim(strings.ToLower(domain), ".")
	if tld != "" && strings.HasSuffix(d, "."+tld) {
		d = strings.TrimSuffix(d, "."+tld)
	} else if i := strings.LastIndex(d, "."); i > 0 {
		d = d[:i]
	}
	return strings.ReplaceAll(d, ".", "-")
}

// shareHostname composes the public hostname a site's domain is served on under
// a base domain.
func shareHostname(domain, tld, baseDomain string) (string, error) {
	base, err := normalizeBaseDomain(baseDomain)
	if err != nil {
		return "", err
	}
	if base == "" {
		return "", nil
	}
	label := shareHostLabel(domain, tld)
	if !isDNSLabel(label) {
		return "", fmt.Errorf("domain %q cannot be used as a hostname label under %s", domain, base)
	}
	return label + "." + base, nil
}

// buildTunnelCommand builds the tunnel tool invocation for a target plus a stop
// func for the local helper proxy the cloudflare/ssh modes need. headless
// swaps interactive output for parseable logs so a caller can scrape the
// public URL.
func buildTunnelCommand(tool *shareTool, tunnelName string, target shareTarget, headless bool) (*exec.Cmd, func(), error) {
	stop := func() {}
	var cmd *exec.Cmd
	switch tool.mode {
	case shareModeNgrok:
		proxyPort, stopProxy, err := startHostProxy(target.domain, config.NginxPorts, target.secured, target.storage)
		if err != nil {
			return nil, nil, fmt.Errorf("starting local proxy: %w", err)
		}
		name := ngrokContainerName(target.name, "")
		stop = stopProxy
		if tool.ngrok.container {
			// The container outlives the podman client, so tearing the tunnel
			// down has to remove it by name rather than signal a process.
			stop = func() { removeNgrokContainer(name); stopProxy() }
		}
		cmd = tool.ngrok.cmd(proxyPort, tool.ngrokToken, headless, name)
	case shareModeExpose:
		proxyPort, stopProxy, err := startHostProxy(target.domain, config.NginxPorts, target.secured, target.storage)
		if err != nil {
			return nil, nil, fmt.Errorf("starting local proxy: %w", err)
		}
		stop = stopProxy
		args := []string{"share", fmt.Sprintf("http://127.0.0.1:%d", proxyPort)}
		// Expose derives the subdomain from the shared host, which here is the
		// throwaway proxy port, so the site's own label has to be asked for.
		if sub := shareHostLabel(target.domain, ""); isDNSLabel(sub) {
			args = append(args, "--subdomain="+sub)
		}
		cmd = exec.Command(hostbin.Path("expose"), args...)
	case shareModeCloudflare:
		proxyPort, stopProxy, err := startHostProxy(target.domain, config.NginxPorts, target.secured, target.storage)
		if err != nil {
			return nil, nil, fmt.Errorf("starting local proxy: %w", err)
		}
		stop = stopProxy
		if tunnelName != "" {
			cmd = exec.Command(hostbin.Path("cloudflared"), "tunnel", "run",
				"--url", fmt.Sprintf("http://127.0.0.1:%d", proxyPort), tunnelName)
		} else {
			cmd = exec.Command(hostbin.Path("cloudflared"), "tunnel",
				"--url", fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
		}
	case shareModeSSH:
		// Start a local reverse proxy that rewrites Host so nginx routes correctly.
		proxyPort, stopProxy, err := startHostProxy(target.domain, config.NginxPorts, target.secured, target.storage)
		if err != nil {
			return nil, nil, fmt.Errorf("starting local proxy: %w", err)
		}
		stop = stopProxy
		if !headless {
			httpPort, _ := config.NginxPorts()
			fmt.Printf("Local proxy started on port %d (Host: %s → nginx:%d)\n\n", proxyPort, target.domain, httpPort)
		}
		args := []string{
			"-o", "StrictHostKeyChecking=no",
			"-o", "ServerAliveInterval=30",
		}
		if tool.ssh.port != 0 {
			args = append(args, "-p", strconv.Itoa(tool.ssh.port))
		}
		dest := tool.ssh.host
		if tool.ssh.user != "" {
			dest = tool.ssh.user + "@" + dest
		}
		// "--" ends option parsing: a Pinggy token rides as the SSH user, so a
		// token starting with "-" would otherwise reach ssh as a flag.
		args = append(args, "-R", fmt.Sprintf("%s:localhost:%d", tool.ssh.remotePort, proxyPort), "--", dest)
		cmd = exec.Command(hostbin.Path("ssh"), args...)
	case shareModePlugin:
		proxyPort, stopProxy, err := startHostProxy(target.domain, config.NginxPorts, target.secured, target.storage)
		if err != nil {
			return nil, nil, fmt.Errorf("starting local proxy: %w", err)
		}
		env, err := tool.plugin.OptionEnv()
		if err != nil {
			stopProxy()
			return nil, nil, err
		}
		maps.Copy(env, plugins.Env(map[string]string{
			"port": strconv.Itoa(proxyPort), "site": target.name, "domain": target.domain,
		}))
		cmd, err = tool.plugin.Plugin.Command(tool.plugin.Run, plugins.SurfaceShare, nil, env)
		if err != nil {
			stopProxy()
			return nil, nil, err
		}
		cmd.Dir = tool.plugin.Plugin.Dir
		stop = stopProxy
	default:
		// Unreachable through pickShareTool, but a nil command here would be a
		// nil dereference in the caller rather than an error it can report.
		stop()
		return nil, nil, fmt.Errorf("unsupported share tool")
	}
	return cmd, stop, nil
}

// resolveShareSite finds the site for the given name arg (or CWD if no arg),
// plus the worktree branch when the CWD is one. Naming a site explicitly always
// means the site itself, never a branch of it.
func resolveShareSite(args []string) (*config.Site, string, error) {
	if len(args) == 1 {
		site, err := config.FindSite(args[0])
		if err != nil {
			return nil, "", fmt.Errorf("site %q not found — run 'lerd sites' to list registered sites", args[0])
		}
		return site, "", nil
	}

	cwd, err := os.Getwd()
	if err != nil {
		return nil, "", err
	}

	site, err := config.FindSiteByPath(cwd)
	if err == nil {
		return site, "", nil
	}
	if parent, branch, ok := findOwningWorktree(cwd); ok {
		return parent, branch, nil
	}

	// Fall back: treat the directory name as a site name.
	name, _ := siteops.SiteNameAndDomain(filepath.Base(cwd), "test")
	if site, err = config.FindSite(name); err == nil {
		return site, "", nil
	}
	return ensureSiteAndBranchForCwd()
}

func pickShareTool(useNgrok, useCloudflare, useExpose, useServeo, useLocalhostRun, usePinggy bool, domain, defaultTool, ngrokToken, pinggyToken string) (*shareTool, error) {
	count := 0
	for _, f := range []bool{useNgrok, useCloudflare, useExpose, useServeo, useLocalhostRun, usePinggy} {
		if f {
			count++
		}
	}
	if count > 1 {
		return nil, fmt.Errorf("only one of --ngrok, --cloudflare, --expose, --serveo, --localhost-run, --pinggy may be specified")
	}
	fromDefault := false

	// --domain is a hostname the user owns, which Cloudflare Tunnel and ngrok can
	// both serve. With no tool flag it picks Cloudflare and outranks the
	// configured default, because a named tunnel needs nothing reserved up front
	// while an ngrok domain has to exist on the account. Another explicit tool
	// flag is a real conflict, so say so instead of silently overriding it.
	if domain != "" {
		if count > 0 && !useCloudflare && !useNgrok {
			return nil, fmt.Errorf("--domain works with Cloudflare Tunnel or ngrok, drop the other tool flag")
		}
		if !useNgrok {
			useCloudflare = true
		}
	} else if count == 0 && defaultTool != "" {
		// No tool flag: fall back to the configured default before auto-detecting.
		fromDefault = true
		switch defaultTool {
		case "ngrok":
			useNgrok = true
		case "cloudflare":
			useCloudflare = true
		case "expose":
			useExpose = true
		case "serveo":
			useServeo = true
		case "localhost-run":
			useLocalhostRun = true
		case "pinggy":
			usePinggy = true
		default:
			if t := plugins.ShareToolByID(defaultTool); t != nil {
				if err := checkPluginShareBinary(t); err != nil {
					return nil, fmt.Errorf("%w%s", err, defaultToolHint(fromDefault))
				}
				return &shareTool{mode: shareModePlugin, plugin: t}, nil
			}
			return nil, fmt.Errorf("unknown default share tool %q in config: run \"lerd share:tool\" to fix it", defaultTool)
		}
	}

	if useNgrok {
		runner, err := ngrokRunnerFor(ngrokToken)
		if err != nil {
			return nil, fmt.Errorf("%w%s", err, defaultToolHint(fromDefault))
		}
		runner.domain = domain
		return &shareTool{mode: shareModeNgrok, ngrok: runner, ngrokToken: ngrokToken}, nil
	}
	if useCloudflare {
		if _, ok := hostbin.Look("cloudflared"); !ok {
			return nil, fmt.Errorf("cloudflared not found — install it from https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/%s", defaultToolHint(fromDefault))
		}
		return &shareTool{mode: shareModeCloudflare, domain: domain}, nil
	}
	if useExpose {
		if _, ok := hostbin.Look("expose"); !ok {
			return nil, fmt.Errorf("expose not found — install it from https://expose.dev%s", defaultToolHint(fromDefault))
		}
		return &shareTool{mode: shareModeExpose}, nil
	}
	if useServeo {
		return &shareTool{mode: shareModeSSH, ssh: sshProviders["serveo"]}, nil
	}
	if useLocalhostRun {
		return &shareTool{mode: shareModeSSH, ssh: sshProviders["localhost-run"]}, nil
	}
	if usePinggy {
		return &shareTool{mode: shareModeSSH, ssh: pinggySSHProvider(pinggyToken)}, nil
	}

	// Auto-detect.
	if _, ok := hostbin.Look("ngrok"); ok {
		return &shareTool{mode: shareModeNgrok}, nil
	}
	if _, ok := hostbin.Look("cloudflared"); ok {
		return &shareTool{mode: shareModeCloudflare}, nil
	}
	if _, ok := hostbin.Look("expose"); ok {
		return &shareTool{mode: shareModeExpose}, nil
	}
	// Nothing is installed. A token is a deliberate choice of ngrok, so the
	// image stands in ahead of the signup-free SSH tools, but never ahead of a
	// tool already on the machine: pulling one is the slower way to the same URL.
	if ngrokToken != "" {
		return &shareTool{mode: shareModeNgrok, ngrok: ngrokRunner{container: true}, ngrokToken: ngrokToken}, nil
	}
	if _, ok := hostbin.Look("ssh"); ok {
		fmt.Println("ngrok/cloudflared/Expose not found — using localhost.run (SSH, no signup required)")
		return &shareTool{mode: shareModeSSH, ssh: sshProviders["localhost-run"]}, nil
	}

	return nil, fmt.Errorf("no tunnel tool found — install ngrok (https://ngrok.com/download), cloudflared (https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/), or Expose (https://expose.dev), or ensure ssh is in PATH")
}

// defaultToolHint explains that a missing binary was picked by the configured
// default rather than by a flag, so a bare "lerd share" does not look broken.
func defaultToolHint(fromDefault bool) string {
	if !fromDefault {
		return ""
	}
	return "\nIt is your \"lerd share:tool\" default; run \"lerd share:tool auto\" to go back to auto-detection"
}

// cloudflaredCertPath returns the origin certificate cloudflared writes after
// "tunnel login". TUNNEL_ORIGIN_CERT overrides it, mirroring cloudflared itself.
func cloudflaredCertPath() string {
	if p := os.Getenv("TUNNEL_ORIGIN_CERT"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".cloudflared", "cert.pem")
}

// ensureCloudflareTunnel makes sure a named tunnel exists for the site and that
// domain routes to it, logging in interactively first if needed. interactive is
// false for the dashboard, which has no terminal to run the login in and says so
// rather than hanging on a prompt nobody can see.
// Returns the tunnel name to pass to "cloudflared tunnel run".
func ensureCloudflareTunnel(siteName, domain string, interactive bool) (string, error) {
	if _, err := os.Stat(cloudflaredCertPath()); err != nil {
		if !interactive {
			return "", fmt.Errorf("cloudflared is not authorized for your Cloudflare account yet: run \"cloudflared tunnel login\" in a terminal once, then share again")
		}
		fmt.Println("cloudflared is not logged in yet, a browser window will open to authorize it.")
		login := exec.Command(hostbin.Path("cloudflared"), "tunnel", "login")
		login.Stdin = os.Stdin
		login.Stdout = os.Stdout
		login.Stderr = os.Stderr
		if err := login.Run(); err != nil {
			return "", fmt.Errorf("cloudflared tunnel login: %w", err)
		}
		if _, err := os.Stat(cloudflaredCertPath()); err != nil {
			return "", fmt.Errorf("cloudflared login finished but %s is still missing", cloudflaredCertPath())
		}
	}

	name := "lerd-" + siteName
	out, err := exec.Command(hostbin.Path("cloudflared"), "tunnel", "create", name).CombinedOutput()
	reused := err != nil && strings.Contains(string(out), "already exists")
	if err != nil && !reused {
		return "", fmt.Errorf("cloudflared tunnel create %s: %w\n%s", name, err, out)
	}
	// A tunnel that exists on the account but has no local credentials file
	// (the ~/.cloudflared creds were cleared, or it was created on another
	// machine) cannot be run and "create" won't overwrite it. Recover by
	// deleting it and creating a fresh one, which writes new local credentials,
	// rather than failing and asking the user to do it by hand.
	if reused && credentialsMissing(name) {
		if interactive {
			fmt.Printf("Cloudflare tunnel %q has no local credentials; recreating it.\n", name)
		}
		if out, derr := exec.Command(hostbin.Path("cloudflared"), "tunnel", "delete", name).CombinedOutput(); derr != nil {
			return "", fmt.Errorf("recreating tunnel %s: could not delete the orphaned tunnel: %w\n%s", name, derr, out)
		}
		if out, cerr := exec.Command(hostbin.Path("cloudflared"), "tunnel", "create", name).CombinedOutput(); cerr != nil {
			return "", fmt.Errorf("recreating tunnel %s: create after delete failed: %w\n%s", name, cerr, out)
		}
	}

	// Point the hostname at this tunnel. A record that already exists for a lerd
	// share hostname is a stale one from an earlier tunnel: cloudflared refuses to
	// overwrite it, and a stale CNAME to a gone tunnel is exactly Cloudflare error
	// 1033. So on "already exists" retry with --overwrite-dns to repoint it at the
	// current tunnel rather than leaving the site unreachable.
	out, err = exec.Command(hostbin.Path("cloudflared"), "tunnel", "route", "dns", name, domain).CombinedOutput()
	if err != nil && (strings.Contains(string(out), "already exists") || strings.Contains(string(out), "already configured")) {
		if interactive {
			fmt.Printf("DNS record for %s already exists; repointing it at tunnel %q.\n", domain, name)
		}
		out, err = exec.Command(hostbin.Path("cloudflared"), "tunnel", "route", "dns", "--overwrite-dns", name, domain).CombinedOutput()
	}
	if err != nil {
		return "", fmt.Errorf("cloudflared tunnel route dns %s %s: %w\n%s", name, domain, err, out)
	}
	if interactive && strings.Contains(string(out), "Added CNAME") {
		fmt.Printf("Routed %s to tunnel %q. The record is new, so give it a moment: opening it too early can leave your resolver caching the miss for up to 30 minutes.\n", domain, name)
	}
	return name, nil
}

// credentialsMissing reports whether an existing named tunnel has no local
// credentials file. Without it "tunnel run" dies with an opaque cloudflared
// error, which is what happens when the tunnel was created on another machine or
// the ~/.cloudflared credentials were cleared. Callers recover by recreating the
// tunnel. Unknowable states (list fails, no cert) report false, so recovery is
// only attempted when the missing file is certain.
func credentialsMissing(name string) bool {
	out, err := exec.Command(hostbin.Path("cloudflared"), "tunnel", "list", "--name", name, "--output", "json").Output()
	if err != nil {
		return false
	}
	var tunnels []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(out, &tunnels); err != nil || len(tunnels) == 0 {
		return false
	}
	cert := cloudflaredCertPath()
	if cert == "" {
		return false
	}
	creds := filepath.Join(filepath.Dir(cert), tunnels[0].ID+".json")
	_, err = os.Stat(creds)
	return err != nil
}

// startHostProxy serves domain from nginx on a random loopback port, rewriting the
// site's own URLs to the tunnel host on the way out. A secured site is dialled on
// the HTTPS port, as the HTTP one would only redirect in a loop.
func startHostProxy(domain string, ports func() (httpPort, httpsPort int), secured bool, storage *shareStorage) (int, func(), error) {
	target := func() *url.URL {
		httpPort, httpsPort := ports()
		if secured {
			return &url.URL{Scheme: "https", Host: fmt.Sprintf("localhost:%d", httpsPort)}
		}
		return &url.URL{Scheme: "http", Host: fmt.Sprintf("localhost:%d", httpPort)}
	}

	proxy := httputil.NewSingleHostReverseProxy(target())

	// For secured sites the upstream uses a local mkcert cert — clone the default
	// transport (preserving connection pooling/timeouts) and add TLS skip-verify.
	if secured {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true, ServerName: domain} //nolint:gosec
		proxy.Transport = t
	}

	orig := proxy.Director
	proxy.Director = func(req *http.Request) {
		// Save the incoming tunnel host before overwriting.
		tunnelHost := tunnelPublicHost(req)
		orig(req)
		// Looked up each time, as lerd nginx:ports can move nginx while we run.
		req.URL.Host = target().Host
		// Tell Laravel (and any other framework) the real public host/scheme.
		req.Header.Set("X-Forwarded-Host", tunnelHost)
		req.Header.Set("X-Forwarded-Proto", "https")
		// Rewrite Host so nginx routes to the right vhost.
		req.Host = domain
		// Ask upstream to send uncompressed bodies so ModifyResponse can rewrite
		// asset URLs without having to decompress every text response.
		req.Header.Set("Accept-Encoding", "identity")
	}

	proxy.ModifyResponse = func(resp *http.Response) error {
		tunnelHost := resp.Request.Header.Get("X-Forwarded-Host")
		if tunnelHost == "" {
			return nil
		}

		// Rewrite the headers that carry an absolute URL back to the client.
		// An external redirect is not always a Location: a framework can hand
		// one to its own client through a header of its own instead.
		for _, h := range []string{"Location", "Content-Location", "X-Inertia-Location"} {
			if v := resp.Header.Get(h); v != "" {
				resp.Header.Set(h, string(storage.rewrite([]byte(rewriteTunnelURL(v, domain, tunnelHost)), tunnelHost)))
			}
		}
		// Frameworks send asset preloads as Link headers, several URLs per
		// value, and a dev server URL carries the .test origin.
		for i, v := range resp.Header.Values("Link") {
			resp.Header["Link"][i] = string(storage.rewrite(rewriteTunnelBody([]byte(v), domain, tunnelHost), tunnelHost))
		}

		ct := resp.Header.Get("Content-Type")
		if !isTextContent(ct) {
			return nil
		}

		// Rewrite body for text content (HTML/CSS/JS) so absolute asset URLs
		// pointing to the local .test domain are replaced with the tunnel host.
		// Most upstreams honour Accept-Encoding: identity, but some (PHP-FPM
		// behind nginx with gzip on) compress anyway, so decode gzip ourselves.
		enc := resp.Header.Get("Content-Encoding")
		var body []byte
		var err error
		switch enc {
		case "", "identity":
			body, err = io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				return err
			}
		case "gzip":
			gr, gErr := gzip.NewReader(resp.Body)
			if gErr != nil {
				return nil // leave untouched if we can't decompress
			}
			body, err = io.ReadAll(gr)
			gr.Close()
			resp.Body.Close()
			if err != nil {
				return err
			}
			resp.Header.Del("Content-Encoding")
		default:
			return nil // unknown encoding, leave untouched
		}

		body = storage.rewrite(rewriteTunnelBody(body, domain, tunnelHost), tunnelHost)
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
		return nil
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, nil, err
	}

	srv := &http.Server{Handler: withShareStorage(proxy, storage)}
	go srv.Serve(ln) //nolint:errcheck

	port := ln.Addr().(*net.TCPAddr).Port
	return port, func() { srv.Close() }, nil
}

// tunnelPublicHost trusts X-Forwarded-Host only when Host is loopback, which is
// Expose: it sets Host to the proxy's address and the public host there. Other
// tunnels pass a visitor's own X-Forwarded-Host through, so their Host wins.
func tunnelPublicHost(req *http.Request) string {
	host := req.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return req.Host
	}
	forwarded, _, _ := strings.Cut(req.Header.Get("X-Forwarded-Host"), ",")
	if forwarded = strings.TrimSpace(forwarded); forwarded != "" {
		return forwarded
	}
	return req.Host
}

// dropMovedPort takes the port nginx moved to off the site's own addresses, as an
// app's links name it and a share's visitor reaches another host and port.
func dropMovedPort(v, domain string) string {
	httpPort, httpsPort := config.NginxPorts()
	for _, p := range []int{httpPort, httpsPort} {
		if p != 80 && p != 443 {
			v = cutAfter(v, domain, fmt.Sprintf(":%d", p))
		}
	}
	return v
}

// cutAfter removes suffix wherever it directly follows word. It only ever takes
// text out of v, so a redirect passed through it gains no host it did not have.
func cutAfter(v, word, suffix string) string {
	var b strings.Builder
	for {
		i := strings.Index(v, word+suffix)
		if i < 0 {
			return b.String() + v
		}
		b.WriteString(v[:i+len(word)])
		v = v[i+len(word)+len(suffix):]
	}
}

// rewriteTunnelURL swaps the site's own domain for the public one in a single
// URL. The tunnel is always TLS, so a plain-http local URL is upgraded rather
// than handed back as the mixed content a browser refuses to load.
func rewriteTunnelURL(v, domain, tunnelHost string) string {
	v = dropMovedPort(v, domain)
	v = strings.ReplaceAll(v, "://"+domain, "://"+tunnelHost)
	if strings.HasPrefix(v, "http://"+tunnelHost) {
		v = "https://" + v[len("http://"):]
	}
	return v
}

// rewriteTunnelBody does the same across a whole response body. JSON escapes its
// slashes, so the same URL also reaches the browser as https:\/\/domain\/x, and
// a payload embedded in a page or returned from an XHR only carries that form.
func rewriteTunnelBody(body []byte, domain, tunnelHost string) []byte {
	body = []byte(dropMovedPort(string(body), domain))
	for _, sep := range []string{"://", `:\/\/`} {
		for _, scheme := range []string{"https", "http"} {
			body = bytes.ReplaceAll(body,
				[]byte(scheme+sep+domain), []byte("https"+sep+tunnelHost))
		}
	}
	return body
}

// isTextContent returns true for Content-Type values whose body should be
// scanned and rewritten (HTML, CSS, JS, JSON).
func isTextContent(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.Contains(ct, "text/html") ||
		strings.Contains(ct, "text/css") ||
		strings.Contains(ct, "application/javascript") ||
		strings.Contains(ct, "text/javascript") ||
		strings.Contains(ct, "application/json")
}

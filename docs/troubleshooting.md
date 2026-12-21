---
title: "Troubleshooting .test domains, ports and Podman"
description: Fixes for common Lerd problems, each under its exact error message, .test domains not resolving, port 80 in use, certificate warnings, rootless Podman errors, workers and macOS.
---

# Troubleshooting

When something isn't working, run `lerd doctor`: it checks Podman, systemd, DNS, ports, images and config, and prints a fix for each failure, and `lerd doctor --fix` applies the safe ones. Below, each common problem sits under its exact error message, grouped by area.

```bash
lerd doctor   # full check: podman, systemd, DNS, ports, images, config
lerd status   # quick health snapshot of all running services
```

`lerd doctor` reports OK/FAIL/WARN for each check with a hint for every failure.

It checks the machine, not your projects. A site's own findings, a missing database, an unwired service, a stale config cache, come from [`lerd site:doctor`](reference/commands.md), run inside the project or with its domain:

```bash
lerd site:doctor acme.test
```

On Ubuntu or Debian with a native MySQL or MariaDB server installed, that server's AppArmor profile attaches by path to `/usr/sbin/mysqld` or `/usr/sbin/mariadbd`, and rootless podman applies no profile of its own, so it would also confine the server in lerd's database container. lerd starts the server from a copy under `/usr/local/sbin` instead, which the profile does not match, so the native server and its profile can stay as they are. A database service lerd ran before this change switches over the next time it restarts.

Among the machine checks, `lerd doctor` fails when a PHP container still mounts a folder that no longer exists. Podman refuses to start a container whose mount source is gone, so every site on that PHP version answers 502 until `lerd start` rewrites the container without it.

`lerd site:doctor` also validates the project's `.lerd.yaml`, which is what `lerd check` used to do on its own; `check` still works as a deprecated alias for it.

## Repairing findings automatically

`lerd doctor --fix` runs the same diagnostic and then offers to repair the findings it safely can. It confirms each fix before applying it, so you can pick and choose:

```bash
lerd doctor --fix             # confirm each repair
lerd doctor --fix --yes       # apply without prompting (heavy fixes still confirm)
lerd doctor --fix --dry-run   # list what would be repaired, change nothing
```

Run without a terminal, over ssh with no tty or from a script, every prompt takes its own default rather than waiting for an answer that cannot come, and says which way it went. The defaults are the cautious ones, so a confirmation nobody is there to give is declined: `lerd uninstall` piped from a script stops rather than proceeding, and `--yes` is how you say you meant it. Reading a prompt from a pipe that stays open used to block until the command was killed.


The fixes fall into three groups. lerd applies the safe ones itself, creating a missing data or config directory, enabling linger so services survive logout, installing the network-online drop-in, rebuilding a missing PHP image, and, after you confirm the heavier ones, reinstalling the services or reclaiming podman disk. Anything that needs `sudo` lerd never runs for you; it prints the exact command to copy. That covers installing podman, crun, fuse-overlayfs, the rootless network helpers or adding a subuid range, and also `lerd dns:repair` and `lerd wsl:setup`, which rewrite the resolver and podman configuration through `sudo` and so are yours to run even though lerd knows the command. Findings that are external state, a foreign process already holding port 80, a config file with a syntax error, are left untouched with their hint. The same safe, non-heavy repairs are available to AI assistants through the MCP `diag` tool's `doctor_fix` action, which therefore never elevates on your behalf.

Reclaimable disk is listed separately as optional, because nothing is wrong when there is disk to reclaim. It runs the same interactive reclaim as `lerd cleanup`, so it takes the deep scope and can remove an unreferenced catalog image whoever pulled it, and the size doctor quotes is that same deep scope. If you run other podman workloads on the machine, run [`lerd cleanup --safe`](usage/cleanup.md) yourself instead. Optional fixes never count towards what a re-check reports as still outstanding.

## Filing a bug report

If you need help on the [issue tracker](https://github.com/lerd-env/lerd/issues), run:

```bash
lerd bug-report
```

This writes a single plain-text file (default: `./lerd-bug-report-<timestamp>.txt`) containing the full `lerd doctor` output, your `config.yaml`, `sites.yaml` and every linked site's `.lerd.yaml`, the state of every `lerd-*` systemd unit, recent journal and container logs for lerd's own infra units, listening sockets on the lerd ports, and a curated set of environment variables. Inside WSL2 it adds the WSL version, `/etc/wsl.conf`, `.wslconfig`, the Windows-side `lerd.exe` config and agent log, and the `.test` DNS rule lerd added to Windows, with the Windows profile path hidden as well.

What gets filtered before it lands on disk:

- Site `.env` files are excluded outright.
- Home paths render as `$HOME` and the username as `$USER`.
- Site names, domains and parked-directory paths are replaced with `site-1`/`site1.<tld>`/`$PARK_1` placeholders. Pass `--show-real-names` to keep the raw values for local debugging.
- Logs are kept only for lerd's own infra (`lerd-nginx`, `lerd-ui`, `lerd-dns`, `lerd-watcher`, `lerd-tray`, etc.). Preset services (mysql, redis, meilisearch, gotenberg, …), FPM containers and per-site workers still appear in the unit-state and container tables but their logs are dropped, they were producing repetitive request-shaped noise that didn't help triage.
- Custom services and per-site custom / FrankenPHP containers are omitted entirely so the report doesn't expose user app identifiers.
- Nginx structured error lines have their `request:` / `upstream:` / `referrer:` URI fields redacted, and HTTP access lines are dropped.

Skim the file before posting (it's plain text, open it in any editor) and attach it to your GitHub issue.

Override the destination with `--output`, change how many log lines per service to include with `--log-lines`, or keep raw site names with `--show-real-names`:

```bash
lerd bug-report --output /tmp/report.txt --log-lines 500
lerd bug-report --show-real-names
```

## Profiling lerd-ui

If lerd-ui itself is using more CPU or memory than it should, you can capture a Go profile from the running process and attach it to an issue. Profiling is off until you turn it on, and lerd-ui only serves it to the local machine.

Create the marker, capture, then remove it:

```bash
touch ~/.local/share/lerd/run/pprof.enabled
curl -o /tmp/lerd-cpu.prof 'http://127.0.0.1:7073/debug/pprof/profile?seconds=30'
rm ~/.local/share/lerd/run/pprof.enabled
```

The marker is read on every request, so nothing needs restarting. That matters when you are chasing a daemon that is busy right now, because restarting it would throw away the state worth capturing. Drive the site or wait for the symptom while the thirty seconds are running, otherwise you profile an idle process.

Other useful captures, once the marker is in place:

```bash
curl -o /tmp/lerd-heap.prof http://127.0.0.1:7073/debug/pprof/heap
curl 'http://127.0.0.1:7073/debug/pprof/goroutine?debug=1' | head -50
```

The watcher daemon answers the same requests on a unix socket instead of a port, behind the same marker:

```bash
curl --unix-socket ~/.local/share/lerd/run/watcher-pprof.sock -o /tmp/watcher-cpu.prof 'http://watcher/debug/pprof/profile?seconds=30'
```

Read a profile by passing the binary alongside it, or just attach the file to the issue:

```bash
go tool pprof -top ~/.local/bin/lerd /tmp/lerd-cpu.prof
```

Release binaries are stripped, so the plain-text views (`?debug=1`) print raw addresses rather than function names. Pass the binary as above and `go tool pprof` resolves them anyway, so a profile captured from an ordinary install is still readable.

Remove the marker when you are done. While it exists, anyone who can reach the machine's loopback interface can read goroutine stacks, the process command line, and heap contents, and can start a profile that occupies a core for as long as they ask for.

---

## DNS and `.test` domains

### `.test` domains not resolving (DNS_PROBE_FINISHED_NXDOMAIN, systemd-resolved)

First, confirm DNS is actually meant to be managed by lerd. If `lerd dns:check` reports `DNS managed externally`, you opted out of lerd-managed DNS during install and your sites should be on `*.localhost` rather than `*.test`. See [DNS](features/dns.md) for switching modes.

Otherwise, the fastest way to find the broken rung is `lerd doctor`. The DNS section walks the chain top to bottom and surfaces exactly where it breaks, with a hint per failure:

```
[DNS]
  DNS TLD (.test)                     OK
    lerd-dns                          running
    lerd-dns config                   address=/.test/127.0.0.1, port=5300
    port 5300 listening               127.0.0.1:5300
    dig @127.0.0.1 -p 5300            127.0.0.1
    resolver hookup                   NetworkManager dispatcher: /etc/NetworkManager/dispatcher.d/99-lerd-dns
    interface routes .test to 5300    enp14s0
    system DNS lookup                 127.0.0.1
```

The chain in order:

| Rung | What it checks | If it fails |
|---|---|---|
| `lerd-dns` | The lerd-dns service is running. | `lerd start` (or `journalctl --user -u lerd-dns` on Linux, `~/Library/Logs/lerd/lerd-dns.log` on macOS, to see why it stopped). |
| `lerd-dns config` | `~/.local/share/lerd/dnsmasq/lerd.conf` exists with `port=5300` and `address=/.<tld>/`. | `lerd start` regenerates the config from your registered TLD. |
| `port 5300 listening` | TCP/UDP 5300 is reachable on 127.0.0.1. | Another process owns the port. Find it with `ss -tlnp sport = :5300` on Linux, or `lsof -nP -iTCP:5300 -sTCP:LISTEN` on macOS. |
| `dig @127.0.0.1 -p 5300` | A direct query at port 5300 returns 127.0.0.1 for `lerd-probe.<tld>`, or the host's LAN IP when [`lan:expose`](usage/lan-sharing.md) is on. | lerd-dns is up but its config drifted. `lerd dns:repair`. |
| `resolver hookup` | The NetworkManager dispatcher script or systemd-resolved drop-in is installed. | Rerun `lerd install`. |
| `interface routes .test to 5300` | `resolvectl status` shows `127.0.0.1:5300` and `~<tld>` on the active interface. | `sudo systemctl restart NetworkManager`, or set the routing manually with `sudo resolvectl domain <iface> ~test ~.`. |
| `system DNS lookup` | `host lerd-probe.test` (the system resolver) returns 127.0.0.1, or the host's LAN IP under `lan:expose`. | The drop-in is installed but resolved isn't honouring it. Check whether cloud-init or another tool wrote a higher-priority resolver config. Common on EC2 / cloud images. With a VPN connected this rung is reported as a warning rather than a failure, see the VPN section below. |

You can also call this programmatically over MCP via the `diag` tool's `dns_diagnose` action, useful for AI-driven troubleshooting:

```bash
echo '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"diag","arguments":{"action":"dns_diagnose"}}}' | lerd mcp
```

The response includes a `steps` array with a `status` (`ok` / `fail` / `warn` / `skip`) and `hint` per rung, plus a `first_failure` index so an LLM can jump straight to the broken layer.

### `.test` domains stop resolving when offline (no internet)

On systemd-resolved systems, `.test` used to reach lerd-dns only through a route that depended on your real network being up: per interface (`resolvectl domain <iface> ~test`) when NetworkManager manages resolved, or a global drop-in otherwise. Either way, systemd-resolved refuses to resolve anything at all, over both `resolvectl` and the glibc/NSS path a browser uses, once no real link is routable, so a fresh `.test` lookup failed even though lerd-dns kept answering on `127.0.0.1:5300`. A common symptom was a page that still worked while the browser stayed open (cached DNS) but failed the moment you closed and reopened it.

Lerd now keeps an always-up dummy interface, `lerd0`, that carries the `~test` route. Because that link never goes down, systemd-resolved keeps forwarding `.test` to lerd-dns with no network connection at all. It is created by a small system service, `lerd-dns-link.service`, which starts on every boot, so the fix survives reboots and applies automatically on your next `lerd start`, nothing to run by hand. This applies to both systemd-resolved setups: with NetworkManager (Ubuntu, Fedora, CachyOS) and without it (Arch, omarchy).

If you also saw a stall of up to twenty seconds on `.test` while offline, that was an AAAA (IPv6) lookup. lerd's DNS config answers both `address=/.test/127.0.0.1` and `address=/.test/::1`, but the NetworkManager dispatcher used to regenerate that file from a v4-only template whenever an interface came up, dropping the AAAA record. dnsmasq then forwarded `.test` AAAA queries to your upstream, which times out once that upstream is unreachable. The dispatcher now leaves the address records alone, so AAAA is answered locally and returns instantly.

### What is the `lerd0` network interface?

`lerd0` is a dummy (virtual) network interface lerd creates on Linux so that `.test` domains keep resolving when you have no network at all. It connects to nothing; it exists to give systemd-resolved a link that is always up to hang the `.test` route on. See the offline entry above for why that is necessary. Because its `192.0.2.1` never changes and is not routed on your network, lerd also uses it as the host address containers reach the host on when netavark's `host.containers.internal` does not work: `host.containers.internal` in PHP containers (Xdebug) points at it, and [host-proxy](usage/host-proxy.md#binding) dev servers bind it.

It is deliberately marked unmanaged in NetworkManager (`/etc/NetworkManager/conf.d/lerd-dns-link.conf`), so it does not appear as a connection in your desktop's network menu and cannot be switched off by accident. Its only address is `192.0.2.1/32`, from the range RFC 5737 reserves for documentation and which never appears on a real network, so it cannot conflict with anything you connect to.

Alongside it, lerd turns off systemd-resolved's fallback DNS servers (`/etc/systemd/resolved.conf.d/lerd-fallback.conf`). This is the price of `lerd0`: it stops resolved refusing every lookup when you are offline, which is the point for `.test`, but the same switch makes resolved willing to try names it cannot reach, so it works through its fallback servers (Quad9, Cloudflare, Google) one at a time and every offline lookup of an ordinary domain hangs for 20 seconds or more instead of failing at once. Debian, Ubuntu and Fedora already ship these fallbacks off, so nothing changes there; on Arch and its derivatives this aligns them with the others. The trade is that if your own DNS server breaks, lookups now fail instead of quietly going to a public resolver. `lerd uninstall` puts the fallbacks back.

If it ever goes missing, `lerd doctor` reports it under the `offline .test route` check and the next `lerd start` recreates it. To recreate it by hand:

```bash
sudo systemctl restart lerd-dns-link.service
```

`lerd uninstall` removes the interface, its service, and the NetworkManager rule. To remove it without uninstalling lerd, use `lerd dns:disable`, which turns off lerd's DNS management entirely.

### DNS shows "Degraded" while connected to a VPN

VPN clients such as Cisco AnyConnect, ProtonVPN, Mullvad, and WireGuard take over the system resolver when they connect, rewriting systemd-resolved so `.test` no longer routes to lerd-dns through the normal path. lerd-dns itself keeps running and answering, so the dashboard shows a yellow **Degraded** pill rather than a red **Failed** one, and `lerd doctor` reports the `system DNS lookup` rung as a warning instead of a failure. Sites still resolve, because lerd-dns answers directly on `127.0.0.1:5300`.

The watcher subscribes to kernel rtnetlink link and address events on Linux, so it reacts to a VPN connect or disconnect within a second of the interface coming up or going down (a poll every 30 seconds covers the rare case of a missed kernel event). When the host resolver environment changes, it re-points the lerd network's aardvark-dns at the current host resolvers and reloads the network so containers pick them up with a fresh cache. This is what previously required a manual `lerd restart` after connecting the VPN before PHP could reach VPN-internal API endpoints. The re-sync briefly (about a second) interrupts DNS for lerd containers while aardvark-dns restarts.

If you want the system resolver path itself restored while the VPN is up, so the pill goes back to green, move `resolve` after `dns` in the `hosts:` line of `/etc/nsswitch.conf`:

```text
hosts: mymachines mdns_minimal [NOTFOUND=return] files myhostname dns resolve
```

This makes glibc consult the plain `dns` module before systemd-resolved's `nss-resolve`, which the VPN client no longer shadows.

### `php artisan` fails with "could not translate host name lerd-postgres" while the site works in the browser

The site's `.env` names the service container and its internal port, `lerd-postgres:5432`, which is correct: that is how nginx and PHP-FPM reach the database, and it is why the browser is fine. The name exists only on the lerd network, so a PHP that runs on the host cannot look it up, and every console command fails on the name while nothing else does. Pointing the `.env` at `127.0.0.1` swaps the symptom rather than fixing it, the CLI starts working and the site stops.

The command is meant to run inside the container, and normally does: `lerd install` puts a `php` shim in `~/.local/share/lerd/bin/` ahead of your PATH, and `php artisan migrate` routes through the project's PHP-FPM container. What breaks it is another PHP arriving in front of the shim. lerd writes its PATH line to your shell rc once, at install, so anything appended below it later, Herd, a Homebrew `shellenv`, mise, asdf or phpenv, takes `php` back, and so does an install that wrote to a different rc than your terminal reads.

Check which one you have:

```bash
which php        # expect ~/.local/share/lerd/bin/php
lerd doctor      # the Configuration section reports what leads
```

Doctor's `php on PATH` line names the binary in front when it is not lerd's. Move lerd's `export PATH` line to the end of your shell rc and open a new shell, and if the entry is missing entirely, `lerd path:enable` writes it back. To keep your own PHP in front deliberately, run `lerd path:disable` and type `lerd artisan migrate` instead, which always runs in the container whatever your PATH says.

### composer or npm fails with "could not resolve host" inside a container

Composer, npm and the framework store all run inside the container, not on the host, so they use the resolver the lerd network hands aardvark-dns rather than yours. Those two can differ: `.test` domains and container names are answered by aardvark-dns from its own records and keep working regardless, so a broken forwarder shows up only as downloads that fail with `could not resolve host` or `curl error 28 while downloading`, with nothing else complaining.

`lerd doctor` checks this directly. In the DNS section, the `internet DNS from containers` line asks the running nginx container to resolve the framework store's hostname, which is an ordinary internet name and the same lookup composer makes:

```
[DNS]
  ...
  internet DNS from containers (raw.githubusercontent.com)   OK
```

If it fails, the forwarders on the lerd network are stale or unreachable from inside the container network namespace. `lerd stop && lerd start` re-points them at your current host resolvers, which fixes it in most cases. To see what they are set to:

```bash
podman network inspect lerd --format '{{.NetworkDNSServers}}'
```

An address that is valid on the host but not routable from a rootless network namespace is the usual cause. This is worth checking on WSL2 in particular, where the Windows-side resolver address the WSL VM is given is not always reachable from inside the namespace.

The other cause is a boot where lerd's containers started before the host network was really up. NetworkManager can report the network online while only a link-down bridge such as Docker's `docker0` has an address, and pasta then builds podman's rootless network on that bridge, with no route out, and never revisits it. Doctor reports this as `container network route`, and `lerd start` detects it and rebuilds the network by restarting the lerd containers. If a container outside lerd is still on a podman bridge network, the old network survives the restart and `lerd start` says so; stop that container and run `lerd start` again.

### Containers can resolve `.test` over IPv4 but not over IPv6

Lerd 1.18+ creates the lerd podman network as dual-stack (v4 + v6) and writes both A and AAAA records for `.test` domains. If you upgraded from an older version, the existing v4-only `lerd` network is migrated automatically the next time you run `lerd install`: attached containers stop, the network is recreated with the `fd00:1e7d::/64` ULA prefix, the previous DNS server list is restored, and the containers restart. Quick check:

```bash
podman network inspect lerd --format '{{.Subnets}}'
# expect both an IPv4 subnet and one starting with fd00:1e7d::
```

If the v6 subnet is missing, run `lerd install` once to migrate. To verify resolution from inside a container:

```bash
podman run --rm --network lerd alpine sh -c 'nslookup laravel.test; nslookup -type=AAAA laravel.test'
```

### Every DNS lookup inside a lerd container stalls ~5 seconds

Symptom: pages that hit the database or any container-to-container hostname feel slow, and `time dig <anything> @<container>` takes roughly five seconds before returning an answer. The network looks fine in `podman network inspect lerd` (both IPv4 and IPv6 subnets present), but aardvark-dns's on-disk config has the v6 gateway absent from its listen-ips line.

Cause: `podman network rm` doesn't clean up `$XDG_RUNTIME_DIR/containers/networks/aardvark-dns/<name>` between rm and recreate, so a network that was originally v4-only can leave aardvark with a v4-only listen header even after the network is recreated dual-stack. The container's `/etc/resolv.conf` still lists the v6 gateway as the primary nameserver, queries to it time out (~5s), then glibc falls back to the v4 gateway.

Lerd 1.18+ detects this drift on `lerd install` (aardvark listen line is v4-only despite the network being dual-stack) and self-heals by recreating the network with the stale aardvark state wiped. If you're on an earlier 1.18 build or the heal didn't fire, force it:

```bash
lerd install
```

Manual verification:

```bash
cat "${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/containers/networks/aardvark-dns/lerd" | head -1
# expect both gateways, e.g.: fd00:1e7d::1,10.89.7.1 169.254.1.1
# if only 10.89.7.1 is present, the drift fix didn't run — re-run lerd install
```

## Ports 80 and 443

### Port 80 already in use: "bind: address already in use"

Another web server, often a distro Apache or nginx, or XAMPP, already holds port 80 or 443, so lerd's nginx cannot start and Podman reports `listen tcp 0.0.0.0:80: bind: address already in use`. During `lerd install` the same conflict ends the run with `lerd-nginx did not start, so no site is served: port 80/443 is already in use by …`, naming the process when lerd can see it, or a running system nginx, httpd, apache2, caddy or lighttpd service as the likely cause. A listener owned by root is hidden from `ss` without sudo, so the message always gives the `sudo` command that shows the real owner.

To leave the other server running, move lerd instead: `lerd nginx:ports 18080 18443`, and open sites at `https://myapp.test:18443`. A first install offers this itself when it finds 80 or 443 taken.

`lerd start` checks for port conflicts before starting containers. If another process is already using a required port, you'll see a warning:

```
Port conflicts detected:
  WARN: port 80 (nginx HTTP) already in use, may fail to start (check: ss -tlnp sport = :80)
```

Common culprits are Apache, another nginx instance, or a previously running lerd that wasn't stopped cleanly. Find and stop the conflicting process:

```bash
# Linux
ss -tlnp sport = :80

# macOS
lsof -nP -iTCP:80 -sTCP:LISTEN
```

The exact command lerd suggests in `lerd doctor` and `lerd start` output is already platform-correct, so you can copy it from there.

`lerd doctor` also checks for port conflicts as part of its full diagnostic, and adds a dedicated **[Stopped service ports]** section that flags installed services whose host port is already bound by another process. The same warning is shown next to the inactive status pill in the web UI, so you can spot the conflict without running anything: most often this is a system-installed service (Postgres, MySQL, Redis) listening on the default port. Stop the conflicting process and the warning clears on the next snapshot refresh.

### lerd-ui uses half a core while a dashboard is open

lerd 1.39.2 up to 1.40.0-beta.2 rebuilt the dashboard's status about once a second while any dashboard page was open, a browser tab, the installed app or the desktop app, on a machine where lerd installed mise. Reading mise's version was taken for a tool install, and an install asks lerd-ui to rebuild its status, which read the version again. Later versions only announce real installs. Until you update, closing every dashboard page brings lerd-ui back to idle.

### macOS: iCloud Private Relay turns off while lerd is running

macOS shows "some system settings prevent Private Relay from working" and turns iCloud Private Relay off. lerd 1.39.1 and 1.39.2 kept nginx's 80 and 443 on loopback with a pf rule, and macOS turns Private Relay off while any such rule is loaded. Newer versions use a launchd port forward instead, which leaves Private Relay alone, but the old rule stays until you run `lerd install` once to replace it. Private Relay comes back within a few seconds. See [how 80 and 443 stay on loopback](usage/remote-development.md).

### Error: rootlessport cannot expose privileged port 80

```
Error: rootlessport cannot expose privileged port 80, you can add 'net.ipv4.ip_unprivileged_port_start=80' to /etc/sysctl.conf (currently 1024), or choose a larger port number (>= 1024)
```

Rootless Podman cannot bind to ports below 1024 by default. Allow it:

```bash
sudo sysctl -w net.ipv4.ip_unprivileged_port_start=80
# Make permanent:
echo 'net.ipv4.ip_unprivileged_port_start=80' | sudo tee /etc/sysctl.d/99-lerd.conf
```

`lerd install` sets this automatically, but it may need to be re-applied after a kernel update.

### Every service fails with "rootlessport listen tcp [::1]:80: bind: cannot assign requested address"


Symptom: nothing starts. nginx, mysql, redis, mailpit and every other service exit with status 126, and the journal shows a bind failure on an IPv6 loopback address:

```
Error: rootlessport listen tcp [::1]:3306: bind: cannot assign requested address
lerd-mysql.service: Main process exited, code=exited, status=126/n/a
```

Cause: the host no longer has `::1`. IPv6 was turned off kernel-wide, either at boot with `ipv6.disable=1` or at runtime by a VPN client doing leak prevention (the NordVPN Linux client sets `net.ipv6.conf.{all,default,lo}.disable_ipv6=1` while connected). Lerd published each service on both `127.0.0.1` and `[::1]`, and podman treats a publish it cannot bind as fatal rather than falling back to the address that would have worked.

Lerd now checks for `::1` before writing a unit and publishes on IPv4 alone when it is gone, so a host in this state comes up normally. Existing units written by an older build are repaired on the next `lerd start`, which rewrites them and restarts whatever was already running. If IPv6 comes back later, the following start restores the dual-stack publish.

Note that this is a different check from the one the network schema uses. That one wants a routable address; the publish only needs loopback, so a VM with just `::1` and `fe80::` still gets its `[::1]` binds while the network stays v4-only.

## HTTPS and certificates

### NET::ERR_CERT_AUTHORITY_INVALID or SEC_ERROR_UNKNOWN_ISSUER (certificate warning)

The lerd CA must be installed in your browser's trust store. Ensure `certutil` / `nss-tools` is installed, then re-run `lerd install`:

- Arch: `sudo pacman -S nss`
- Debian/Ubuntu: `sudo apt install libnss3-tools`
- Fedora: `sudo dnf install nss-tools`

After installing the package, run `lerd install` again to register the CA.

On macOS, this can also show up after a reinstall even though everything worked the first time: a macOS update can drop a certificate's trust settings while leaving the certificate itself in the keychain. `lerd install` asks whether the keychain still trusts the CA now, rather than only whether the certificate is there, and repairs it (with the usual admin authorization prompt) when it finds that drifted state. Just re-run `lerd install`.

### "Secure Connection Failed" after the host wakes from suspend or hibernate

After a long suspend or hibernate, rootless podman networking can come back in a bad state: the lerd-nginx container loses its host port forward (or stops), so nothing listens on 443 and the browser shows a generic "Secure Connection Failed" for your `.test` sites, or lerd-dns stops and names no longer resolve.

On Linux the watcher now restarts nginx automatically. It notices the host has resumed from a real wall-clock gap in its tick loop (the timer is frozen while the machine is suspended), and on that one tick it checks whether lerd-nginx is accepting on its HTTPS port and restarts it if the listener died. Keying off the resume event rather than a continuous poll means it acts exactly once and can never fight a `lerd start` you ran yourself, since a start does not suspend the machine. DNS resolution is repaired by the same watcher's existing path, so `.test` names come back on their own too.

A stopped lerd-dns is healed too. Whenever the watcher finds `.test` broken it now asks lerd-dns directly on port 5300 whether it is alive, and restarts it when it is not, instead of only rewriting the host resolver config, which can never bring back a server that is gone. Waking is not the only way to lose it: the NetworkManager dispatcher restarts lerd-dns on every interface change, and a wake that brings wifi, ethernet and a VPN back at once used to fire enough restarts in a few seconds to exhaust systemd's start rate limit, which parks the unit in `failed` permanently. That limit is now lifted for lerd-dns, and the watcher clears any leftover failed state before it restarts.

One case it still leaves for `lerd start` rather than acting from a background timer: a host whose IPv6 support changed across the wake, since the lerd network must be recreated and that rebuilds every container. The same applies in the rare case the watcher itself was not running at the moment of resume.

### Nginx fails to start (missing certificates)

`lerd start` automatically detects SSL vhosts that reference missing certificate files and repairs them before starting nginx:

- **Registered sites**: the site is switched back to HTTP and the vhost is regenerated. The registry is updated (`Secured = false`).
- **Orphan SSL vhosts**: configs left behind by unlinked sites with missing certs are removed.

Repaired items are printed as warnings during startup:

```
  WARN: missing TLS certificate for myapp.test, switched to HTTP
```

To re-enable HTTPS after the automatic repair, run `lerd secure <name>`.

If nginx still fails to start, check the logs:

```bash
journalctl --user -u lerd-nginx -n 30 --no-pager
```

## Rootless Podman and container networking

### Image builds fail with "Operation not permitted" (rootless Podman)

A rootless Podman needs a subordinate uid and gid range for your user. Without one, building lerd's PHP images fails partway through extracting a layer, with a tar error ending in `Operation not permitted`. `lerd doctor` checks for it and names the fix:

```bash
echo "$USER:100000:65536" | sudo tee -a /etc/subuid
echo "$USER:100000:65536" | sudo tee -a /etc/subgid
podman system migrate
```

A missing `fuse-overlayfs` can fail the same way, so install it too if `lerd doctor` warns about it. A related start failure, `failed to mount runtime directory for rootless netns`, means the rootless network helpers are missing: `lerd doctor` lists which of netavark, aardvark-dns and pasta or slirp4netns to install.

### `podman exec` fails with "chdir: No such file or directory"

This happens when your project is outside your home directory (e.g. `/var/www/`, `/opt/projects/`). The PHP-FPM and nginx containers only mount `$HOME` by default.

Lerd handles this automatically: when you `lerd link`, `lerd park`, or run any exec command (`lerd php`, `composer`, `laravel new`) from an outside path, lerd adds the volume mount and restarts the affected containers.

If you see this error on an older lerd version, update to the latest and re-link the site:

```bash
lerd update
lerd unlink && lerd link
```

To verify the mounts are in place:

```bash
grep Volume ~/.config/containers/systemd/lerd-nginx.container
grep Volume ~/.config/containers/systemd/lerd-php*-fpm.container
```

You should see your project path listed alongside the `%h:%h` mount. The quadlet is only half the answer though, a container keeps the mounts it booted with, so check the running one too:

```bash
podman inspect lerd-php84-fpm --format '{{range .Mounts}}{{.Source}}
{{end}}'
```

If the path is in the quadlet but not in that output, `lerd restart` picks it up.

### Error: NetworkUpdate is not supported for backend CNI: invalid argument

Your system is likely configured to use the older CNI backend, which lacks support for the requested network operation. Edit or create the Podman configuration file at `/etc/containers/containers.conf` and add or modify the `network_backend` setting to `netavark`:

```toml
[network]
network_backend = "netavark"
```

To ensure a clean switch and recreate the networks with the new backend, reset the Podman storage. **Warning**: this will wipe all existing containers, pods, and networks:

```bash
podman system reset
```

### Error: unknown flag: --dns (during `lerd install`)

Symptom: `lerd install` aborts at the `podman network create` step with `Error: unknown flag: --dns`.

Cause: your podman is older than 4.5. The `--dns` flag on `podman network create` was added in podman 4.5 (April 2023), and lerd needs it to write upstream DNS servers into netavark's per-network JSON atomically (otherwise the post-create `network update --dns-add` path crashes on Ubuntu 24.04's netavark <1.11). Distributions that ship podman older than 4.5: Ubuntu 22.04 / Zorin 17 (3.4.4), Debian 12 (4.3.1), Debian 11 (3.0.1).

Fix: upgrade podman to 4.5 or newer. On Ubuntu 22.04 and Zorin 17 the main archive doesn't ship a new enough podman, but the [Kubic libcontainers OBS repo](https://podman.io/docs/installation#ubuntu-2204-2104-2010-2004) does (it's the path podman's own docs recommend). On Debian 12 enable bookworm-backports and run `sudo apt install -t bookworm-backports podman`. See the [requirements page](getting-started/requirements.md#podman-4-5-minimum) for the full distro/version table.

### A site answers 502 for up to 30 seconds after a service starts or stops (Ubuntu 24.04, WSL)

Symptom: right after a service container starts or stops (a pause, an unpause, a service toggled), a site stalls and returns 502, and nginx logs `could not be resolved (110: Operation timed out)` for the PHP container.

Cause: netavark older than 1.9, which Ubuntu 24.04 and the WSL distro ship (1.4.0), lets the lerd bridge take the lowest MAC address among its containers, so the address changes as containers come and go. Containers that cached the old one cannot reach the bridge, and with it aardvark-dns, until their cache expires.

Fix: on netavark older than 1.9, `lerd start` and `lerd install` pin the bridge to its current address once the containers are up, so it no longer moves. Newer netavark pins it itself and lerd leaves it alone. If it still happens, run `lerd stop && lerd start` and check `lerd start` printed no `pin the lerd bridge address` warning.

### Error: unable to parse ip fe80::...%18 specified in AddDNSServer: invalid argument

Your host's DNS configuration includes a zoned link-local IPv6 nameserver, typically advertised by your router via SLAAC + RDNSS. The zone identifier (`%18` is a kernel interface index) is meaningless inside a container's network namespace, and netavark refuses to accept it.

Lerd 1.18+ filters these addresses automatically before handing them to podman. If you're still on 1.17 or older, upgrade with `lerd update` and rerun `lerd install`. The filter is conservative: only zoned link-local (`fe80::...%iface`) addresses are dropped; globally routable IPv6 nameservers (e.g. `2606:4700:4700::1111`) are preserved.

When filtering empties the entire DNS list, lerd falls back to pasta's standard forwarder (`169.254.1.1`), which bridges into the host's resolver and preserves `.test` routing.

### Services fail to start with "aardvark-dns failed to bind [fd00:1e7d::1]:53"


Symptom: after `lerd install`, a subset of service containers (commonly `lerd-nginx`, `lerd-postgres`, `lerd-meilisearch`) fail to start. Journal shows:

```
Error: netavark: error while applying dns entries: IO error: aardvark-dns failed to start
Error starting server failed to bind udp listener on [fd00:1e7d::1]:53:
IO error: Cannot assign requested address (os error 99)
```

Cause: the host advertises IPv6 in the kernel but has no routable v6 address on any interface, only `::1` and `fe80::`, so netavark can't hold the ULA gateway on the rootless bridge, and aardvark-dns bind fails with `EADDRNOTAVAIL`. Typical in headless QEMU/KVM VMs and networks without v6 DHCP.

Lerd 1.18+ detects this on every `lerd install` by reading `/proc/net/if_inet6` (any non-loopback, non-link-local v6 address counts as usable) and falls back to a v4-only `lerd` network. An existing dual-stack network on a v6-less host is recreated as v4-only automatically. Force it:

```bash
lerd install
# look for: "Recreated lerd network as v4-only (host has no usable IPv6)."
```

If the host later gains v6 connectivity, the next `lerd install` will recreate the network as dual-stack again.

If you'd rather skip the dual-stack code path entirely, even on a v6-capable host, opt out:

```bash
lerd install --no-ipv6
# or persistently via shell rc:
export LERD_DISABLE_IPV6=1
```

Either path writes `~/.local/share/lerd/ipv6-probe-failed-lerd`, which `EnsureNetwork` honors on every code path (initial create, migration, recreate). To re-enable dual-stack, delete that marker file and re-run `lerd install`.

## Nginx, PHP and Node

### Nginx not serving a site

Check that nginx and the PHP-FPM container are running, then inspect the generated vhost:

```bash
lerd status                         # check nginx and FPM are running
podman logs lerd-nginx              # nginx error log
cat ~/.local/share/lerd/nginx/conf.d/my-app.test.conf   # check generated vhost
```

### My custom nginx directive disappeared after an update

Don't edit `~/.local/share/lerd/nginx/conf.d/*.conf` directly. Lerd regenerates those files on `lerd link`, `lerd secure`, `lerd site rebuild`, and every `lerd install` (which `lerd update` re-execs). Drop your snippet in `~/.local/share/lerd/nginx/custom.d/{domain}.conf` instead, the generated vhost ends with an `include` for that file, and lerd never writes into `custom.d/`. See [Nginx Overrides](./usage/nginx-overrides.md) for examples.

### nginx fails to start with "statfs /path: no such file or directory"

Podman refuses to start a container whose bind-mount source is gone, so a directory outside `$HOME` that lerd mounted while it existed, and that has since disappeared, stops the container dead. A Git branch checkout that removes a project subdirectory is the usual cause, and because nginx serves every site, one missing directory takes the whole stack down.

`lerd start` repairs this for you: it drops the stale mounts before starting anything and tells you which path and site was responsible.

```
WARN: /var/www/erp/Modules/Accounts no longer exists (site erp), removed from lerd-nginx
```

The mount comes back on its own once the directory is there again and you run any command from it, or after `lerd restart`.

### PHP-FPM container not running

Check the systemd unit status and logs:

```bash
systemctl --user status lerd-php84-fpm
systemctl --user start lerd-php84-fpm
podman logs lerd-php84-fpm
```

If the image is missing (e.g. after `podman rmi`, or an install whose image build failed), the next command that needs that PHP version builds it again before starting the container, from the CLI and from AI assistants alike. To rebuild it yourself:

```bash
lerd php:rebuild
```

### PHP image build is slow on first run

lerd normally pulls a pre-built base image from ghcr.io and finishes in ~30 seconds. If you see it fall back to a local build instead, the most common cause is being logged into ghcr.io with expired or unrelated credentials; the registry rejects the authenticated request even though the image is public.

lerd handles this automatically since v1.3.4 by always pulling anonymously. If you are on an older version, running `podman logout ghcr.io` before the build will fix it.

### `npm run build` fails on a Node version you never chose

lerd pins a Node default and puts `node`, `npm` and `npx` shims in `~/.local/share/lerd/bin/` ahead of your PATH, so a project builds under the version lerd drives through mise. A Node version manager takes them back two ways: its rc line sits below lerd's, or you ran something like `nvm use 16` in that terminal, which prepends its bin for the rest of the session. The build then runs on whatever that manager had active and fails on an API the project assumed, `structuredClone is not defined` on Node 16 being the usual one.

Check which one you have:

```bash
which node       # expect ~/.local/share/lerd/bin/node
lerd doctor      # the Configuration section reports what leads
```

Doctor's `node on PATH` line names the binary in front when it is not lerd's. If you switched by hand, a new shell is enough. If a manager's rc line is the cause, move lerd's `export PATH` line to the end of your shell rc, and `lerd path:enable` writes the entry back when it is missing entirely. To keep your own Node in front deliberately, run `lerd path:disable`.

## Workers and the watcher

### Watcher service not running

The watcher monitors parked directories, site config files, git worktrees, and DNS health. If sites aren't being auto-registered or queue workers aren't restarting on `.env` changes:

```bash
lerd status                            # shows watcher running/stopped
systemctl --user start lerd-watcher   # start it from the terminal
# or use the Start button in the UI under System > Watcher
```

The watcher reports itself ready as soon as its watch loops are live and does its boot reconciliation (registering parked projects, provisioning worktrees) after that, in the background. A worktree install that takes minutes therefore delays only that worktree; it can't hold the unit below its start timeout and put systemd in a restart loop.

To see what the watcher is doing:

```bash
journalctl --user -u lerd-watcher -f
# or open the live log stream in the UI under System > Watcher
```

For verbose output (DEBUG level), set `LERD_DEBUG=1` in the service environment:

```bash
systemctl --user edit lerd-watcher
# Add:
# [Service]
# Environment=LERD_DEBUG=1
systemctl --user restart lerd-watcher
```

### Why lerd starts and stops units one at a time (Linux)

Every unit start, stop, restart and daemon reload lerd asks systemd for passes file descriptors over the user's D-Bus socket. Fired all at once, say the watcher bringing up a dev server for every worktree after a restart, or idle-suspend waking nine services, they can push the user's file descriptors in flight past the kernel's limit, and the session's dbus-broker dies with "Too many references: cannot splice", taking the desktop session down with it. So lerd queues these jobs one at a time across all of its processes, the watcher, the dashboard and the CLI alike, and waits 150 ms after each before starting the next. A stack with many units takes a few seconds longer to start or stop. Only the start requests queue: waiting for each service to accept connections still happens side by side, so a site waking from idle-suspend is not held for every service's warm-up in turn.

### Workers missing after reinstall

If you ran `lerd uninstall` and then reinstalled, worker units and service quadlets are deleted during uninstall. Running `lerd start` after reinstalling automatically restores them from the `workers` list saved in each site's `.lerd.yaml`. If `.lerd.yaml` does not exist or was not committed, you will need to start workers again manually (`lerd queue:start`, etc.).

To check what was restored:
```bash
lerd status   # shows all active workers and services
```

### Workers failing or crash-looping

Check `lerd status`, the Workers section lists all active, restarting, or failed workers. In the web UI, failing workers show a pulsing red toggle and a **!** on their log tab.

To inspect the error:

```bash
journalctl --user -u lerd-queue-my-app -f    # or lerd-horizon-my-app, lerd-schedule-my-app
```

Common causes:
- Missing Redis when `QUEUE_CONNECTION=redis`, start it with `lerd service start redis`
- Missing dependencies after a fresh clone, run `lerd setup` to install them
- Bad `.env` values, run `lerd env` to reset service connection settings

When you unlink a site, crash-looping workers are automatically detected and stopped.

## Install, update and uninstall

### Error: could not fetch latest version: unexpected release URL format

Symptom: `lerd update` fails with `unexpected release URL format: https://github.com/lerd-env/lerd/releases/latest`.

Cause: your binary predates lerd 1.26 and still asks GitHub for releases under the old `geodro/lerd` path. Since the project moved to the `lerd-env` organisation, GitHub answers that path with a rename redirect to the new `/releases/latest` URL instead of the release itself, and older binaries only read the first redirect. The update command is the broken part, so no release can repair it remotely.

Fix: reinstall once. This only replaces the binary; your sites, services, and config are untouched:

```bash
curl -fsSL https://lerd.sh/install.sh | bash
```

Everything from 1.26 onwards resolves the organisation move on its own, so this is a one-time step.

On Homebrew, apt, dnf, or if you'd rather not pipe a script anywhere, [Updating from a version before 1.26](getting-started/updating-from-pre-1.26.md) has the route for each.

### Error: could not fetch latest pre-release: GitHub API rate limit exhausted

Symptom: `lerd update --beta` stops with `GitHub API rate limit exhausted for https://api.github.com/repos/lerd-env/lerd/releases, it resets in 46 min`.

Cause: pre-releases are not covered by the `/releases/latest` redirect the stable channel follows, so the beta check asks the GitHub API instead. An anonymous API call is charged to a bucket of 60 requests an hour shared by everything on your IP, and any other tooling on the machine can empty it before lerd gets there. The stable channel is unaffected.

Fix: wait for the reset the message names, or authenticate the call. Lerd sends `GITHUB_TOKEN` or `GH_TOKEN` if either is set in the environment, which raises the ceiling to 5,000 requests an hour:

```bash
export GITHUB_TOKEN=$(gh auth token)
lerd update --beta
```

The token needs no scopes, public release metadata is all lerd reads, and it is only ever sent to `api.github.com` over https, never to a mirror configured through `LERD_RELEASES_API_URL`.

A token that has expired or been revoked costs you nothing: GitHub answers it with a 401, and lerd drops the token and asks again anonymously, so the check still works on the 60 requests an hour every IP gets.

### Uninstall leaves the data directory behind

The full uninstall for each platform is in [Uninstall Lerd](/getting-started/uninstall).

Services write their files as a subuid inside the rootless user namespace, so MySQL, Postgres, MongoDB, Redis and RabbitMQ all leave trees under `~/.local/share/lerd` that your own user cannot delete. Both `lerd uninstall` and the installer's `--uninstall` remove them through `podman unshare`, which enters that namespace, so this normally happens without you noticing.

If podman is already gone by then, the uninstall finishes and tells you what survived. Remove it yourself with:

```bash
podman unshare rm -rf ~/.local/share/lerd
```

If podman is no longer installed either, `sudo rm -rf ~/.local/share/lerd` is the last resort.

An uninstall also takes `~/.cache/lerd`, the `lerd-tray` binary alongside `lerd`, both PATH entries lerd ever wrote into your shell rc, and the images it built itself (`lerd-php*-fpm`, `lerd-custom-*`, and `lerd-dnsmasq` if an install before 1.37 left it) when you accept the purge. Images it only pulled, your databases and your project files are never touched.

## Fedora Silverblue and atomic images

### Every container takes 90 seconds to start (Fedora Silverblue and other atomic images)

Symptom: `lerd start` sits there for a minute and a half per container, and after a reboot nothing is serving until well over a minute in. `systemctl --user list-units --state=failed` shows `podman-user-wait-network-online.service` failed with a timeout, and `lerd doctor` reports the `podman network-online wait` check as a warning.

Cause: podman's quadlet generator makes every rootless container `Wants=` and `After=podman-user-wait-network-online.service`, a unit that polls the system's `network-online.target` until it gives up after 90 seconds. That target is only reached when some unit pulls it in, and on atomic images (Silverblue, Kinoite, Bazzite, CoreOS) nothing does, so the wait can never succeed. Every container start, and the boot itself, pays the full timeout.

Lerd detects this on `lerd start` and `lerd install` and writes a drop-in that turns the wait into a no-op, since lerd publishes on loopback and needs no routable network:

```bash
lerd start   # writes ~/.config/systemd/user/podman-user-wait-network-online.service.d/10-lerd-no-network-wait.conf
```

The override only lands on hosts where `network-online.target` is genuinely inactive; on an ordinary distro the wait is left alone. To confirm the target is the one at fault:

```bash
systemctl is-active network-online.target   # "inactive" here means every quadlet start pays 90s
```

To go back to podman's stock behaviour, delete the drop-in and run `systemctl --user daemon-reload`.

### System tray missing on Fedora Silverblue and other atomic images

Symptom: no tray icon, and `systemctl --user is-system-running` reports `degraded` because `lerd-tray.service` failed with status 127.

Cause: `lerd-tray` links `libayatana-appindicator3.so.1`, which these images don't ship, and an immutable OS can't just install it into `/usr` on demand.

Lerd checks the helper's libraries at install time and leaves the tray unit stopped and disabled when one is missing, so the failure no longer drags the systemd user session into `degraded`. Everything else (CLI, dashboard, watcher, containers) is unaffected, the tray is the only thing you lose.

To get the tray back, layer the package and reboot, then re-enable the unit:

```bash
rpm-ostree install libayatana-appindicator-gtk3
systemctl reboot
lerd install   # re-enables the tray now that the library resolves
```

## macOS

### macOS keeps asking for access to Documents, Desktop or Downloads

Symptom: on macOS, "fnm would like to access files in your Documents folder" comes back for a project that never moved, most often right after lerd bumps the Node version manager it downloads. Allowing it does not make it stop.

Cause: macOS remembers a Files and Folders grant against the signing identity of the binary that asked. Tooling lerd runs for a site reads the project, macOS attributes that to the Node version manager rather than to lerd, and the fnm builds published upstream carry no signature at all. On Apple Silicon the system ad-hoc signs such a binary the first time it runs, and that identity is derived from the bytes, so the next pinned version is a stranger and the folder is asked for again. This is how macOS treats any unsigned tool; it is not specific to fnm.

The fix is a version manager the system can recognise again after an update, which is why new installs use mise:

```bash
lerd node:manager mise
```

mise is signed and notarized under a Developer ID that stays the same from release to release, so the answer you give keeps matching and the prompt does not come back. lerd drives whichever mise you already have, and installs one to `~/.local/bin/mise` only if you have none. The switch carries your installed Node versions across to mise and then removes lerd's fnm, which lerd does not install again. While a site in one of these folders still runs under fnm, `lerd site:doctor` flags it with a macOS folder access warning that points here.

Your own nvm avoids it too, being a shell function inside a terminal you have already granted:

```bash
lerd node:manager nvm
```

Keeping the project outside the folders macOS guards, `~/Documents`, `~/Desktop` and `~/Downloads`, works as well. A symlink from one of them does not help, the grant follows the real files.

### Podman Machine overlay-storage error (macOS)

Symptom: on macOS, `lerd start` fails and **every** container start reports a graph-driver / overlay error:

```
exit status 125: Error: getting graph driver info "<id>":
readlink /var/lib/containers/storage/overlay: invalid argument
```

Cause: the macOS host was shut down ungracefully (forced power-off, battery death, kernel panic) while the Podman Machine VM was still running. The VM's container storage is left with a stale overlay mount and corrupt container layers, so no container can start until the storage is remounted and the stale containers are rebuilt.

`lerd start` detects this and **self-heals automatically** on the first run: it restarts the Podman Machine to remount the storage, force-removes the stale `lerd-*` containers so they rebuild on fresh storage, and retries the start pass once. Your data is safe throughout: lerd bind-mounts every database and site directory to the host, not into the VM.

If the automatic recovery isn't enough (it prints guidance pointing here), recreate the VM:

```bash
lerd machine reset
```

This stops the VM, removes it, and re-initialises it. Databases and site data are preserved (they live on the host); container images are rebuilt automatically on the next `lerd start`. See [Start, Stop & Autostart → `lerd machine reset`](usage/lifecycle.md#lerd-machine-reset-macos).

### Building an image fails with "input/output error"

Symptom: `lerd php:rebuild`, or any other command that builds an image, stops at the first step with `creating overlay mount to ... input/output error` and `exit status 125`, while running containers keep working.

Cause: a write to the disk that holds the images failed earlier, most often because it ran out of space. On macOS that is the Podman Machine's disk, which fails when the Mac itself is full. Linux then refuses the kind of mount a build uses, even after the space is back.

Fix: free up disk space and run the build again. lerd clears the leftover error and retries the build once by itself. On an older version, clear it by hand on macOS with `podman machine ssh "sync -f /var"`, on Linux with `sync -f ~/.local/share/containers`; the command may report the old error the first time. If the build still fails, restart the Podman Machine, or the computer on Linux.

### PHP-FPM fails with "statfs /run/lerd/env: no such file or directory" (macOS)

Symptom: right after the Podman Machine boots, `lerd update` or another command that sets up PHP-FPM prints `podman run lerd-php84-fpm: exit status 125: Error: statfs /run/lerd/env: no such file or directory`, and the container is running a few seconds later anyway.

Cause: FPM mounts the provided env directory from inside the VM, and a freshly booted machine does not have it until `lerd start` creates it. Podman refuses a bind mount whose source is missing.

Fix: lerd now creates that directory before it writes the FPM container, so no earlier `lerd start` is needed. On an older version, run `lerd start` after each Podman Machine boot before running a command that sets up PHP-FPM; the directory lives in memory and is gone after every boot.

### nginx reload fails with "open() ... failed (No such file or directory)" on a vhost that exists (macOS)

Symptom: `lerd install` or another command that regenerates vhosts prints `[WARN] nginx reload: ... open() "/etc/nginx/conf.d/blog.test.conf" failed (2: No such file or directory)`, although the file is there and a later reload succeeds.

Cause: nginx reads `conf.d` through the Podman Machine's shared folder, which reports a file just renamed over as missing for about a second. lerd writes every vhost with a temp file and a rename, so a reload straight after a regen can land in that window.

Fix: lerd now waits a second and retries a reload that fails this way. If the warning still shows, the second attempt failed too; run the command again.

### A project on an external drive is created inside the VM (macOS)

Symptom: on macOS, `lerd new` on a path outside your home directory reports the project as created, then the run warns `chdir /Volumes/<drive>/<project>: no such file or directory` and the folder is nowhere on the drive.

Cause: on macOS every bind mount is resolved inside the Podman Machine VM, and the VM only sees the host trees it was given when it was created. A drive mounted under `/Volumes` is often not among them, so the container sees an empty directory at that path, composer writes the whole project into the VM, and it never lands on the disk.

lerd now checks that the container is really looking at your directory before it scaffolds, and stops with an explanation instead of creating a project you cannot find.

Machines lerd creates share `/Users`, `/private`, `/var/folders` and `/Volumes` with the VM, but a machine created before lerd asked for `/Volumes` (or one created by hand with `podman machine init`) keeps Podman's own defaults and never got it. Podman writes the guest mount units once at init, so this cannot be repaired by editing the machine config; recreate the VM instead:

```bash
lerd machine reset
```

`lerd start` points this out on its own when something is already served from outside your home directory. If the drive is still invisible after a reset, macOS is withholding access to it from the VM process rather than lerd failing to ask; keep the project under your home directory.

### An external drive will not eject while lerd is running (macOS)

Symptom: `diskutil unmount` or the eject button refuses with `dissented by PID ... com.apple.Virtualization.VirtualMachine`.

Cause: the Podman Machine VM shares `/Volumes` for as long as it runs, so macOS treats every drive under it as in use. Stopping the containers is not enough, the VM itself has to go down:

```bash
lerd stop
podman machine stop
```

The drive ejects after that, and `lerd start` brings the VM and your other sites back. Plugging the drive in again is picked up by a running VM on its own, no restart needed.

While the drive is away, lerd starts normally and every other site is unaffected: the missing path is dropped from the container mounts and the site on the drive stops being served. Your files are untouched, but the site is removed from `lerd sites`, so bring it back with `lerd link` and, if it was on HTTPS, `lerd secure` from the project directory.

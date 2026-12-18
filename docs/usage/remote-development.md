---
title: "Remote PHP development over your local network"
description: "Run your PHP projects on a Linux box at home and open them from your laptop at the same .test addresses, with HTTPS and no /etc/hosts edits."
---

# Remote / LAN Development

Lerd supports two remote workflows: per-site LAN sharing (quick demos to someone on the same wifi) via [`lerd lan:share`](lan-sharing.md), and full LAN exposure where a laptop browses `https://myapp.test` against a remote lerd server. This page covers the full setup.

## Full LAN exposure (all sites, DNS-based)

Lerd is designed to run on the machine you're developing from: install it, link a project, browse `myapp.test`, done. But there's a common variant of that workflow worth documenting: **the lerd server is a different machine from the one you're typing on**. Typical case: you have a beefier Linux box (desktop, NAS, mini PC) running the containers, and a laptop you carry around for editing.

This page walks through the full setup so the laptop can browse `https://myapp.test` against a remote server with no per-site `/etc/hosts` maintenance and no certificate warnings.

## Architecture

```
┌──────────── Laptop ────────────┐         ┌──────────── Server ────────────┐
│                                │         │                                │
│  Editor (VSCode Remote / etc.) │ ──ssh── │  ~/Projects/myapp              │
│  Browser to http(s)://myapp.test│ HTTP→  │  nginx :80 / :443              │
│  Resolver forwards .test ────────────→   │  lerd-dns :5300 (LAN)          │
│  mkcert root CA (trusted) ──────────────→│  cert issued by mkcert         │
│                                │         │                                │
└────────────────────────────────┘         └────────────────────────────────┘
```

The server runs lerd normally: containers, watcher, lerd-dns, nginx, certs. The laptop forwards `.test` queries to the server's lerd-dns and trusts the server's mkcert root CA. After that, every site you create on the server is reachable from the laptop with no laptop-side action.

## Server-side setup

### 1. Install lerd

Same as any other lerd install:

```bash
curl -sSL https://lerd.sh/install.sh | bash
```

### 2. Keep user services running after logout

By default systemd shuts down a user's services when they log out. On a headless server you want lerd's containers to keep running:

```bash
sudo loginctl enable-linger $(whoami)
```

This persists across reboots.

### 3. Open the firewall

The laptop needs to reach:

| Port | Protocol | Purpose |
|---|---|---|
| 80 | TCP | nginx (HTTP) |
| 443 | TCP | nginx (HTTPS) |
| 5300 | UDP + TCP | lerd-dns |
| 7073 | TCP | lerd dashboard + remote-setup endpoint |

For `ufw`:

```bash
sudo ufw allow from 192.168.1.0/24 to any port 80,443,5300,7073 proto tcp
sudo ufw allow from 192.168.1.0/24 to any port 5300 proto udp
```

For `firewalld`:

```bash
sudo firewall-cmd --permanent --add-port=80/tcp
sudo firewall-cmd --permanent --add-port=443/tcp
sudo firewall-cmd --permanent --add-port=5300/tcp
sudo firewall-cmd --permanent --add-port=5300/udp
sudo firewall-cmd --permanent --add-port=7073/tcp
sudo firewall-cmd --reload
```

### 4. Expose lerd to the LAN

By default lerd binds nginx to `127.0.0.1`, so sites are invisible to the network, safe for untrusted wifi (cafés, conference networks, hotels). Flip that with the unified LAN exposure switch:

```bash
lerd lan:expose
```

This single command:

- Rewrites `lerd-nginx` so ports 80 and 443 become reachable from other
  devices. Managed databases, caches, and mail services remain loopback-only
  unless you explicitly enable their LAN access.
- Restarts `lerd-nginx` so the new bind takes effect.
- Updates the lerd-dns config so `.test` queries return the server's auto-detected LAN IP instead of `127.0.0.1` (see [How the LAN IP is picked](#how-the-lan-ip-is-picked)), and starts the userspace `lerd-dns-forwarder.service` that bridges `LAN-IP:5300` to `127.0.0.1:5300` (rootless pasta cannot accept LAN-side traffic on its own).
- Persists `lan.exposed: true` in `~/.config/lerd/config.yaml` so reboots and reinstalls restore the exposed state.

Reverse with `lerd lan:unexpose` (also revokes any outstanding remote-setup code). Inspect the current state with `lerd lan:status`.

While LAN exposure is on, port 80 answers the whole network, so `http://lerd.localhost` no longer counts as local by itself on Linux. The first time a browser opens it, lerd sends it once through `http://127.0.0.1:7073`, which only this machine can reach, and sets a cookie on `lerd.localhost` that marks the browser as local until lerd-ui restarts. The address bar stays on `lerd.localhost`, and the browser lands back on the page it asked for, as long as that is a path on `lerd.localhost` itself; a return address pointing anywhere else, including a path with a backslash, tab or line break in it that a browser could read as another host, lands on the dashboard root instead. A backslash in the query string is kept. A device on the network that sends `Host: lerd.localhost` never gets that cookie, so it gets nothing beyond what the remote-control password allows on port 7073.

!!! note "macOS: how 80 and 443 stay on loopback"
    On macOS, gvproxy publishes container ports as your user, and macOS only lets root bind a single address below port 1024. So while LAN exposure is off, `lerd install` publishes `lerd-nginx` on `127.0.0.1:17080` and `127.0.0.1:17443` and adds a launchd job for each of 80 and 443 (`/Library/LaunchDaemons/com.lerd.port-forward-80.plist` and `-443.plist`). launchd holds ports 80 and 443 from boot and starts a small relay, `lerd port-forward`, as your user on the first connection, which passes traffic to nginx's ports. The relay serves connections from the network only while LAN exposure is on, and closes them otherwise, so a port scan from another device sees 80 and 443 open but gets nothing back. No lerd code runs as root, `lerd start`, `lerd stop` and `lerd lan:expose` need no password, and `lerd uninstall` removes both jobs. Without them, nginx falls back to 80 and 443 on every interface, and `lerd lan:status`, `lerd status` and `lerd doctor` warn that devices on the same network can reach your sites. The dashboard at `lerd.localhost` then asks the browser to prove it is local, as it does while LAN exposure is on, so those devices still cannot reach it.

    `lerd install` checks that a loopback connection to 80 and 443 really reaches nginx through the jobs, and when it does not, usually because another program already listens on port 80 or 443, takes them back out so nginx stays on 80 and 443 with the same warning. Stop that program and run `lerd install` again.

    lerd 1.39.1 and 1.39.2 used a pf rule (the `com.apple/lerd` anchor) for this instead, which also turned iCloud Private Relay off while it was loaded. `lerd start` keeps re-loading that rule until you run `lerd install` once, which removes it, along with its `/etc/sudoers.d/lerd-pf` grant, and installs the launchd jobs.

#### How the LAN IP is picked

lerd asks the kernel which local address it would use to reach the internet. When a VPN holds the default route (Cloudflare WARP in Traffic and DNS mode, WireGuard, OpenVPN, AnyConnect, ProtonVPN, Mullvad), that address belongs to the tunnel and nothing on the LAN can reach it, so lerd skips it and uses the first private address on a physical interface (Wi-Fi or Ethernet) instead. A tunnel is recognised by its interface name (`utun*`, `tun*`, `wg*`, `cscotun*`, `proton*`, `mullvad*`, `CloudflareWARP`, ...) or by the point-to-point flag every tunnel carries. The IPv6 answer follows the same rule, and when the only global IPv6 left is on the tunnel lerd publishes no AAAA record. The VPN can stay on while you work: `.test` keeps resolving to the LAN address.

#### Optional: expose managed services

On a trusted development network, you can allow remote database clients and
other tools to connect directly to Lerd-managed services:

```bash
lerd lan:services on
```

This setting is off by default and persists independently of `lan:expose`.
When both settings are on, Lerd publishes every installed managed service on
its configured host port. New services inherit the setting automatically.
Port changes are reapplied, stopped services have no endpoint, and inactive
services remain stopped. Use `lerd lan:services status` to inspect the setting
or `lerd lan:services off` to return all managed services to loopback.

This option exposes databases and caches without adding authentication. Limit
their ports with the host firewall and use it only on a trusted network.

The same controls are available on the dashboard **System** tab. **Managed
service LAN access** sits inside the **LAN exposure** card, below the expose
control it depends on, for databases, caches, mail, and custom services. The
terminal UI exposes both settings in its Settings and System views.

Both `lerd lan:services on` and `lerd remote-control full-access on` refuse to
run while LAN exposure is off, and the matching dashboard toggles are disabled,
since neither setting publishes anything while lerd is loopback-only. Turning
either one off always works, so a setting armed before an unexpose can still be
cleared.

The dashboard at port 7073 is gated independently. By default it returns 403 to LAN clients even when `lan:expose` is on; set HTTP Basic auth credentials with `lerd remote-control on` (or via the **Remote dashboard access** card in the dashboard) to grant LAN access. The two switches are independent: you can have sites LAN-reachable without exposing the dashboard, or vice versa.

### 5. Generate a one-time setup code

```bash
lerd remote-setup
```

This auto-enables `lerd lan:expose` when it isn't already active, then generates a one-time code (15-minute TTL by default).

Outputs something like:

```
Ensuring lerd is exposed on the LAN...
  • Saving LAN exposure flag
  • Rewriting container quadlets
  • Restarting lerd-nginx
  • Detecting primary LAN IP
  • Updating lerd-dns config (.test to 192.168.1.42)
  • Restarting lerd-dns
  • Installing lerd-dns-forwarder.service
  • Starting lerd-dns-forwarder
  • Done, lerd is reachable on 192.168.1.42

  Code: aB3xY9zQ
  Expires in: 15m0s

On the machine, run:

  curl -sSL 'http://192.168.1.42:7073/api/remote-setup?code=aB3xY9zQ' | bash

The endpoint is restricted to RFC 1918 private source IPs and the code
is single-use. Re-run this command to generate a new one if it expires.
```

The code is single-use (consumed on the first successful call) and expires after 15 minutes by default. Customize with `--ttl 1h`. Revoke an active code without generating a new one with `lerd remote-setup --revoke`.

## Laptop-side setup

Run the curl one-liner from the previous step on the laptop:

```bash
curl -sSL 'http://192.168.1.42:7073/api/remote-setup?code=aB3xY9zQ' | bash
```

The endpoint generates a self-contained bash script tailored to the calling client and pipes it into `bash`. The script:

1. Installs `mkcert` if missing (apt / dnf / pacman / brew)
2. Decodes the embedded lerd root CA (public only, the private key never leaves the server) into `$(mkcert -CAROOT)/rootCA.pem`
3. Runs `mkcert -install` to register the CA in the system trust store
4. Detects your local resolver and writes the appropriate dnsmasq dropin:
   - **NetworkManager dnsmasq plugin** (most desktop Linux distros): `/etc/NetworkManager/dnsmasq.d/lerd.conf`
   - **Standalone dnsmasq**: `/etc/dnsmasq.d/lerd.conf`
   - **macOS**: `/etc/resolver/test` (per-domain resolver, native macOS feature)
   - **systemd-resolved alone**: unsupported (it can't forward to a non-standard port); the script tells you to install dnsmasq locally
5. Restarts the resolver and prints a verification block

The script will prompt for `sudo` when it needs to write system files. Re-running is idempotent.

### Security model

The `/api/remote-setup` endpoint is **opt-in** and gated three ways:

- **Disabled until a code is generated**: the endpoint returns HTTP 404 (indistinguishable from "no such route") whenever no token is active. A network scanner probing the dashboard can't tell the endpoint exists until you run `lerd remote-setup`. After successful use the code is revoked and the endpoint disappears again.
- **Source IP**: with an active token, only RFC 1918 private addresses (10/8, 172.16/12, 192.168/16) and loopback are accepted. Public-internet requests are rejected with HTTP 403 so the legitimate user can diagnose a misconfigured VPN.
- **One-time code**: the code from `lerd remote-setup` must match exactly and not be expired. Successful calls revoke the code immediately so it can't be replayed.

The endpoint serves the script over plain HTTP (the dashboard runs on HTTP). Use only on trusted LANs.

## Verifying the setup

From the laptop:

```bash
# DNS resolves
dig myapp.test

# HTTPS works without cert warnings
curl -v https://myapp.test 2>&1 | grep -E "subject|SSL connection"

# Open in the browser
open https://myapp.test
```

The lerd dashboard is now also reachable at `http://<server-lan-ip>:7073` from the laptop.

## Troubleshooting

### Cert errors despite the script reporting success

- Make sure you ran the curl command with `| bash`, not just downloaded it. The trust store install runs as part of the script.
- Firefox uses its own cert store. Restart Firefox after running the script. If Firefox was running during install, mkcert may not have detected its profile.
- Chrome on Linux uses the NSS store. Some Chromium flavors (snap, flatpak) sandbox the trust store and won't see system additions. Run Chrome from the regular package or install the cert into the snap/flatpak's namespace manually.

### `.test` resolves but the browser hits localhost

You skipped step 4 (`lerd lan:expose`) on the server, so lerd-dns is still answering `127.0.0.1`. Re-run `lerd lan:expose`, then re-run `lerd remote-setup` and the curl one-liner.

### `.test` stopped resolving after the server moved networks

The bootstrap script writes the lerd server's LAN IP into the resolver dropin (NetworkManager dnsmasq config, systemd-resolved DNS=, dnsmasq.d, or `/etc/resolver/test`). If the server's LAN IP later changes (DHCP renew, new wifi, dock change, reboot on a different network) that hardcoded IP becomes stale and lookups fail or time out.

There's no automatic recovery (the server doesn't push updates and the remote machine doesn't poll). To fix it, **re-bootstrap**:

1. On the server, run `lerd remote-setup` again. It auto-detects the new LAN IP and prints a fresh curl one-liner.
2. On the remote machine, run the new curl one-liner. It overwrites the resolver dropin in place, no need to revert anything first.

If you move between networks regularly, consider giving the server a stable hostname via Tailscale, a router DHCP reservation, or a local DNS entry, and using that instead of an IP. That's outside lerd's scope but eliminates the re-bootstrap step.

### "remote-setup is only available from private LAN addresses"

The endpoint refuses requests from non-RFC-1918 source IPs as a defense-in-depth measure. If your laptop is on a non-private network (corporate VPN with public-range internal IPs, etc.) the check will reject. Workaround: SSH into the server, copy the mkcert root CA manually (`cat $(mkcert -CAROOT)/rootCA.pem`), and configure the laptop by hand following the manual steps below.

### Token expired before I could use it

Generate a new one: `lerd remote-setup --ttl 1h` for a longer window.

### `loginctl enable-linger` didn't help, services still die at logout

```bash
loginctl show-user $(whoami) | grep Linger
# Should print: Linger=yes
```

If linger is on but services still exit, make sure you're starting them under the user's systemd unit manager (`systemctl --user`), not the system one.

### Vite / HMR doesn't work from the laptop

Vite and similar dev servers default to binding `localhost` only. Add `--host 0.0.0.0` to your dev script or set `server.host = '0.0.0.0'` in `vite.config.js`. The HMR websocket also needs to point at the right hostname; set `server.hmr.host = 'myapp.test'` so the laptop reaches the right backend.

## Manual setup (no API)

If you can't or don't want to use the `/api/remote-setup` endpoint, every step is reproducible by hand:

### Install mkcert and trust the server's CA

On the server (on macOS the default is `~/Library/Application Support/mkcert` instead):

```bash
cat "${CAROOT:-${XDG_DATA_HOME:-$HOME/.local/share}/mkcert}/rootCA.pem" | base64
# scp the file or paste the base64 into the laptop's terminal
```

On the laptop:

```bash
# Linux
sudo apt install mkcert libnss3-tools    # or dnf / pacman equivalents

# macOS
brew install mkcert nss

# Drop the CA into mkcert's store and install into the system trust
echo "<base64 paste>" | base64 --decode > "$(mkcert -CAROOT)/rootCA.pem"
mkcert -install
```

### Configure DNS forwarding

**Linux with NetworkManager + dnsmasq plugin** (Ubuntu / Fedora desktop / etc.):

```bash
echo 'server=/test/192.168.1.42#5300' \
  | sudo tee /etc/NetworkManager/dnsmasq.d/lerd.conf
sudo systemctl restart NetworkManager
```

**Linux with standalone dnsmasq** (Arch / Alpine / etc.):

```bash
echo 'server=/test/192.168.1.42#5300' \
  | sudo tee /etc/dnsmasq.d/lerd.conf
sudo systemctl restart dnsmasq
```

**Linux with systemd-resolved only**: not directly supported. `[Resolve] DNS=` doesn't accept a port. Install `dnsmasq` locally and forward to it from systemd-resolved.

**macOS**:

```bash
sudo mkdir -p /etc/resolver
sudo tee /etc/resolver/test <<EOF
nameserver 192.168.1.42
port 5300
EOF
```

The macOS resolver picks `/etc/resolver/<tld>` files up automatically, no service restart needed.

## Dashboard remote access

The dashboard at port 7073 is gated by **two independent flags**:

| `cfg.LAN.Exposed` | `cfg.UI.PasswordHash` | LAN client to :7073 |
|---|---|---|
| off (default)    | empty (default) | 403, LAN exposure off                                       |
| off              | set             | 403, LAN exposure off (credentials are inert)              |
| on               | empty           | 403, no credentials configured                              |
| on               | set             | HTTP Basic auth required                                     |

Loopback (`127.0.0.1`, `::1`) always bypasses both checks, you can never lock yourself out of your own machine. The `/api/remote-setup` endpoint is independent of the gate (it has its own token + IP + brute-force protection) so laptop bootstrap still works before you set credentials.

`cfg.LAN.Exposed` is the **top-level** flag: even with valid credentials, LAN clients get 403 if `lan:expose` is off. This makes `lan:unexpose` a complete kill switch: stale credentials from a prior expose session can't survive it.

To open the dashboard up to LAN clients you need both flags on:

```bash
lerd lan:expose          # 1. flip nginx to LAN, set up the DNS forwarder
lerd remote-control on   # 2. set the Basic auth credentials
# Username: george         (defaults to $USER, override with --user)
# Password: ********
# Confirm:  ********
# Remote dashboard access enabled.
```

The password is bcrypt-hashed (default cost) and stored in `~/.config/lerd/config.yaml`. From this point on, loopback bypasses everything; LAN requests must present HTTP Basic auth. Actions run on the host that runs Lerd. Re-running `lerd remote-control on` rotates the password.

### Host actions stay local by default

An authenticated remote session drives the dashboard, but the actions that reach the host itself are held back: reading a site's raw `.env` (app key, database credentials, tokens), browsing the filesystem, linking arbitrary paths as sites, dropping or exporting databases, fetching, pulling, pushing or switching a site's git branch (which use your git credentials and run installs and migrations), adding or removing a site's instance (which runs its setup and migrations, or drops its units), opening a terminal, replacing tooling on the host's PATH, and shutting lerd down. A remote client asking for one of those gets 403 even with valid credentials, and the dashboard hides the controls that map to them.

Opt in when you want the full thing from another device:

```bash
lerd remote-control full-access on     # allow host actions remotely
lerd remote-control full-access status # on, off, or enabled-but-inert
lerd remote-control full-access off    # back to local-only
```

The same switch lives in the dashboard's **Remote dashboard access** card, as **Host actions from remote sessions**. Either way it can only be changed from the machine running lerd, so a remote session can never widen its own authority. `lerd remote-control off` clears it along with the credentials.

Turning it on means the dashboard password is the only thing between the LAN and your files, secrets and shell, so treat it the way you would an SSH key: trusted networks only, and rotate the password with `lerd remote-control on` if it has ever been shared.

Disable either flag at any time:

```bash
lerd remote-control off  # clear credentials, LAN clients get 403
lerd lan:unexpose        # flip nginx back to 127.0.0.1, stop forwarder
```

Check the current state with `lerd remote-control status` and `lerd lan:status`. Both can be run from a loopback shell at any time, even if you've forgotten the password.

The browser handles the Basic auth prompt natively the first time the user visits `http://<server-ip>:7073`. On that first success lerd sets a `lerd_session` cookie (HttpOnly, `SameSite=Lax`, one week) and accepts it in place of the Authorization header on later requests, so the device stays signed in across refreshes rather than re-prompting. The cookie is HMAC-signed with the stored password hash, so rotating or clearing the credentials invalidates every outstanding session. This matters on iOS Safari, which otherwise drops cached Basic credentials between page loads and pops the password dialog on every refresh. There is no separate UI login screen.

Once the dashboard is exposed and credentials are set, the **Remote dashboard access** card shows the `http://<server-ip>:7073` address alongside a QR code, so a phone on the same network can scan straight in.

`lerd remote-control on` refuses to run when `lan:expose` is off, since dashboard credentials are meaningless while the dashboard is loopback-only.

## Security caveats

- **Coffee shop wifi: leave `lan:expose` off.** That is the default, and it
  keeps sites and managed services invisible to other devices. Managed service
  ports remain loopback-only during normal LAN exposure unless you explicitly
  run `lerd lan:services on`. Only enable either setting on a trusted network.
- **Managed service LAN access can publish unauthenticated databases and caches.**
  MySQL, Redis, and similar development services may use weak or empty
  credentials. Restrict their ports with the host firewall before running
  `lerd lan:services on`.
- **A reverse proxy in front of the dashboard does not inherit local trust.**
  Tailscale Serve, Caddy or nginx relaying a remote browser connect from
  127.0.0.1, which would otherwise look local. lerd treats a loopback request
  carrying `X-Forwarded-For`, `X-Forwarded-Host`, `X-Real-IP` or `Forwarded` as
  remote, so it still faces the LAN gate and Basic auth. A browser on the
  machine itself is unaffected, including one reaching lerd by the machine's
  own hostname. A proxy configured to strip those headers would appear local,
  so terminate it in front of the auth you want, not behind it.
- **A reverse proxy on your own hostname has to be listed for live updates.**
  Opened on a name outside `.test`, `.localhost` and `.local`, the dashboard
  loads but its websocket is refused with a 400, because lerd cannot tell your
  hostname from a malicious domain rebound to your machine. List the exact
  address you open, then reload the page:

  ```yaml
  # ~/.config/lerd/config.yaml
  ui:
    trusted_origins:
      - https://lerd.dev.example.com
  ```

  The proxy has to pass the browser's Host header through (nginx:
  `proxy_set_header Host $http_host;`; Caddy does by default), so a page on
  that address cannot skip the proxy and reach lerd on `127.0.0.1:7073`
  itself. Even so, a page served from a listed address can open the
  dashboard's websockets through the proxy, so list only https addresses you
  control; `lerd doctor` warns about a plain http one. Everything else still
  applies: the LAN gate, the dashboard password and the cross-origin check on
  requests.
- **`lerd remote-control full-access on` puts your host behind one password.**
  Host actions are local-only by default for this reason. With the opt-in on,
  anyone who guesses or obtains the dashboard password can read every site's
  `.env`, browse the filesystem and run commands on the machine.
- **`lerd lan:expose` makes lerd-dns an open recursive resolver for anyone on the LAN.** Lock down with firewall rules to your subnet, not 0.0.0.0/0.
- **The mkcert root CA has authority over any HTTPS site on the trusting machine.** Only install the CA on devices you own. Treat the private key (which never leaves the server) as a high-value secret.
- **The `/api/remote-setup` endpoint hands out the public CA to anyone who can pass the source-IP and code checks.** Don't share active codes.
- **`lerd remote-control on` uses HTTP, not HTTPS.** The Basic auth credentials travel in plaintext on the LAN. Use only on networks you trust. The dashboard does not currently support HTTPS for itself; if you need TLS, run lerd behind a reverse proxy that terminates HTTPS and list its address under `ui.trusted_origins` (see above).
- **A page in your browser can't drive the dashboard behind your back.** Every state-changing request (POST/PUT/PATCH/DELETE) must prove it came from the lerd dashboard itself before it reaches a handler, even over loopback. The dashboard's own calls carry an `X-Lerd-CSRF` header and a same-origin `Sec-Fetch-Site` label; a request forged by another site you happen to have open arrives cross-site without that header and is rejected with 403. This closes the path where a malicious page could silently POST to `http://127.0.0.1:7073` and, for example, run code through a site's tinker endpoint. Local CLI helpers and the mailpit webhook are exempt because they reach lerd over the unix socket or from a host-owned source IP, not from a browser.
- **IPv6 bypasses v4-only firewall rules.** Lerd runs dual-stack where the host supports it (nginx listens on `[::]` alongside `0.0.0.0`, every loopback `PublishPort` is paired with a `[::1]` bind, and a LAN-exposed one opens on both stacks). Host firewalls that only filter IPv4 (iptables without matching ip6tables, or UFW / firewalld profiles that quietly default to v4 only) will not block the v6 side. Check both stacks when locking down a LAN-exposed host, e.g. `sudo ip6tables -L` and `sudo ufw status verbose` before trusting your ruleset.
- **`lan:expose` on a globally routable v6 LAN can reach beyond your v4 NAT.** With `lan:expose on`, lerd-dns answers AAAA for `*.test` with the host's primary global-unicast v6. On an ISP that hands out routable /64s via SLAAC (common for consumer v6 deployments) there is no NAT translating that address, so only the upstream router's v6 firewall stands between your dev sites and the wider internet. If you're not confident the router drops unsolicited inbound v6, keep `lan:expose` off or block inbound 80 / 443 on v6 explicitly.

## Reverting

To roll back the laptop side:

```bash
# Remove the resolver dropin (Linux)
sudo rm /etc/NetworkManager/dnsmasq.d/lerd.conf       # NetworkManager
sudo rm /etc/dnsmasq.d/lerd.conf                      # standalone dnsmasq
sudo systemctl restart NetworkManager                 # or dnsmasq

# Remove the resolver dropin (macOS)
sudo rm /etc/resolver/test

# Untrust the lerd root CA
mkcert -uninstall
rm "$(mkcert -CAROOT)/rootCA.pem"
```

To roll back the server side:

```bash
lerd remote-control off          # clear dashboard credentials
lerd lan:unexpose                # bind nginx back to 127.0.0.1, stop dns-forwarder
sudo ufw delete allow ...        # close the firewall ports
```

Both commands are idempotent and revoke any outstanding remote-setup tokens as part of the unexpose path.

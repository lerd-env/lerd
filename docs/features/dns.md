---
title: "Local DNS for .test domains on Linux and macOS"
description: "How .test domains resolve on Linux and macOS without editing /etc/hosts, and what to change if you'd rather not let Lerd manage your local DNS."
---

# DNS

By default lerd runs `lerd-dns`, a small DNS server built into the lerd binary since 1.37 that runs as a user service, and points the host resolver at it so every site under `*.test` resolves to `127.0.0.1` without any `/etc/hosts` editing. This is the recommended setup and the only mode that supports HTTPS.

Up to 1.36, `lerd-dns` was dnsmasq: a container on Linux and a Homebrew service on macOS. From 1.37 it is lerd's own implementation. `lerd install` replaces either on upgrade, removing the old container and its image on Linux, and keeps your resolver setup and `lerd.conf` as they are. On macOS the Homebrew `dnsmasq` package is left installed, since lerd cannot tell whether something else uses it; `brew uninstall dnsmasq` is safe if nothing does. `lerd update --rollback` brings the old setup back, the dnsmasq container on Linux and the Homebrew dnsmasq service on macOS. If you downgrade by hand on Linux instead, delete `~/.config/systemd/user/lerd-dns.service` before running the older `lerd install`, or the old version keeps starting a unit it cannot run.

Like dnsmasq, the built-in server reads every file in `~/.local/share/lerd/dnsmasq/`, skipping dotfiles and editor backups. It understands `port=`, `address=`, `server=` upstreams, per-domain `server=/corp/10.0.0.1` routes and `log-queries`. Anything else, such as a `cname=`, is ignored and named in the lerd-dns log when the files are loaded, so check that log if you had customised the old dnsmasq setup. A per-domain `server=` whose target it cannot use refuses that domain's names rather than sending them to the default upstream.

## Disabling lerd-managed DNS

Some users would rather not have lerd touch the system resolver, particularly on hosts where another local DNS pipeline (corporate VPN resolver, custom split-horizon setup, strict `systemd-resolved` config) gets confused by the resolver tweak. Answering `n` to the install prompt picks the disabled mode:

```
--> Let lerd manage DNS for local sites (No: use *.localhost, no lerd-dns, no HTTPS)? [Y/n] n
```

This prompt appears only at the first install; afterward the choice is remembered and you switch with `lerd dns:disable` / `lerd dns:enable` (see [Switching modes](#switching-modes)).

When DNS is disabled lerd will:

- skip the `lerd-dns` service, its config, and the sudoers rule
- skip the mkcert root CA install (no trusted CA, no HTTPS)
- leave NetworkManager / `/etc/resolver` untouched
- write its config with `dns.tld: localhost` so newly created sites use a TLD that the system resolver libraries hardwire to `127.0.0.1` per RFC 6761

In this mode your sites are reachable at `http://<name>.localhost`. HTTPS is intentionally unavailable, the `lerd init` wizard skips the "Enable HTTPS?" question, `lerd setup` leaves out its `lerd secure` step, the dashboard replaces the per-site HTTPS toggle with a muted lock icon that explains HTTPS needs lerd-managed DNS, `lerd secure` refuses with a clear message, and the API endpoint returns the same. `lerd dns:check` reports `DNS managed externally` instead of probing, the dashboard DNS panel shows a `disabled` pill, the System tab drops the DNS row, and the tray shows a muted dot for DNS so you do not get nagged that the service is missing.

## LAN exposure in disabled-DNS mode

`*.localhost` is hardwired to `127.0.0.1` on every device per RFC 6761, so a remote machine cannot resolve your sites by name no matter what. The dashboard, on the other hand, listens on `0.0.0.0:7073` regardless and is gated by HTTP Basic auth. To make that reachable from another device on the LAN, lerd combines the two steps into a single button:

- Open the dashboard, System tab, lerd panel
- The "Remote dashboard access" section in disabled-DNS mode shows a single "Enable dashboard on LAN" button
- It opens a credentials modal, persists the username and bcrypt-hashed password, and flips `lan:expose` in one go

From the CLI the same flow runs as `lerd lan:expose`, which prompts inline for credentials when none are stored yet. The traditional "LAN exposure" panel that talks about exposing sites is hidden in disabled-DNS mode because the only thing the LAN flag actually unlocks here is the dashboard.

For sites, use `lerd lan:share` per project. That assigns a stable port and runs a host-level reverse proxy that rewrites the `Host:` header, so a remote device can reach the site at `http://<host-ip>:<port>` without any DNS setup. `lerd remote-setup` is unavailable in disabled-DNS mode because it relies on the lerd-dns forwarder.

## Switching modes

The mode lives in `~/.config/lerd/config.yaml` under the `dns` key:

```yaml
dns:
  enabled: true
  tld: test
```

The DNS question is asked once, at your first `lerd install`, and then remembered in `config.yaml`. Neither a later `lerd install`, `lerd update`, nor a reinstall over data an uninstall kept asks again or changes the mode, so a deliberate choice is never undone by a reinstall. To flip an existing install, use the dedicated commands:

- `lerd dns:enable` turns lerd-managed DNS on (lerd-dns, `.test`, HTTPS)
- `lerd dns:disable` turns it off, tears down `lerd-dns`, and moves sites to `*.localhost`
- `lerd dns:repair` re-runs the setup to fix a broken but enabled `.test` (dead CA, lerd-dns, or resolver) without changing the mode

`dns:enable` and `dns:disable` detect the TLD change, list the affected sites, and offer to migrate everything in one pass:

- stored domains in the registry and `.lerd.yaml`
- each project's `.env` `APP_URL` plus `VITE_REVERB_*` keys
- git-worktree vhosts and per-worktree `.env` files
- stale primary vhost confs and (when disabling) the previous TLS cert and key

The round trip is lossless for HTTPS. Disabling flips a site to plain `http` because there is no trusted CA on `*.localhost`, but the project's committed HTTPS intent in `.lerd.yaml` is left untouched. Re-enabling reads that intent back and re-secures every site that wanted HTTPS, reissuing the cert and syncing `.env` back to `https://`, so a site served over HTTPS before a `dns:disable` comes back to HTTPS on `dns:enable`. Sites you deliberately kept on plain HTTP stay that way.

The lerd-dns service itself is torn down on the disable transition, `systemctl stop` plus quadlet remove on Linux, `launchctl bootout` plus plist remove on macOS. The resolver hooks go with it on both platforms: the NetworkManager dispatcher, the `lerd0` link and its service, the `FallbackDNS` drop-in and the per-interface routing on Linux, the `/etc/resolver` files on macOS. That takes sudo, so expect a prompt. Running `dns:enable` while DNS is already on simply repairs the setup, the same as `dns:repair`.

Custom TLDs (anything other than `test` or `localhost`) are preserved across toggles, lerd only flips the canonical defaults.

## Pinning the upstream DNS

For everything that is not `*.test`, lerd-dns forwards queries to your system's upstream DNS servers. lerd auto-detects those from `systemd-resolved`, `/etc/resolv.conf`, or NetworkManager, which means it follows whatever DNS your connection is actually using: the servers your router hands out over DHCP, or the ones you set yourself on the connection, since NetworkManager already resolves that conflict in your favour.

Pinning matters more than it used to. lerd turns off systemd-resolved's fallback servers (see below), so a wrong or unreachable upstream now fails instead of quietly falling through to a public resolver. On some setups the detection also runs before DHCP has handed out the real resolver, so internal hostnames served by your LAN resolver stop resolving.

When that happens, pin the upstream yourself under the `dns` key:

```yaml
dns:
  enabled: true
  tld: test
  upstream:
    - 192.168.100.129
```

Entries are plain IPs; an optional `#port` suffix is supported (e.g. `192.168.100.129#5353`). When `upstream` is set it takes precedence over auto-detection everywhere, both when lerd writes the lerd-dns config and when the NetworkManager dispatcher rewrites it after a network change. Run `lerd start` after editing the file to apply it, then confirm with `cat ~/.local/share/lerd/dnsmasq/lerd.conf`.

To use a DNS proxy running on the host, pin its loopback IP and custom port in **System → DNS → Config** or in `dns.upstream`:

```yaml
dns:
  upstream:
    - 127.0.0.1#5354
```

The native `lerd-dns` answers its local TLD and forwards other queries to the proxy. The proxy can use an encrypted upstream such as DoQ. For loopback addresses, specify a port other than 53 (system DNS) or 5300 (lerd-dns). Container DNS uses its own reachable upstreams.

On Linux with NetworkManager and systemd-resolved, a loopback pin makes lerd use its own DNS listener as the only DNS server on the managed uplink while lerd-dns is running. The dispatcher preserves the pins across reconnects and leaves more-specific routes on other links alone. With a single proxy pin, ordinary host lookups through lerd-dns depend on that proxy being available. Clearing the pin restores the regular uplink DNS policy. `lerd quit` restores the connection's DNS servers and search domains before stopping lerd-dns, and `lerd start` applies the pin again. On platforms that route only the local TLD to lerd-dns, configure the system's default resolver separately to send external queries to the proxy.

## Reacting to network changes

lerd reacts to host network changes on its own, so the resolver and any LAN exposure keep working when you switch Wi-Fi, dock, or get a new DHCP lease without you re-running anything.

- **Upstream re-detection (Linux).** A NetworkManager dispatcher hook re-resolves the upstream DNS servers and rewrites the lerd-dns config after a connection comes up. The hook preserves upstreams applied from `dns.upstream`. When updating detected upstreams it only touches the upstream `server=` lines; the `address=` records that map `*.test` are lerd's own and are carried across untouched, so a `lan:expose` mapping survives a network change. It only points the connection at `127.0.0.1:5300` while lerd-dns is actually listening there; with lerd-dns stopped it leaves the connection's own DNS alone, and `lerd start` puts the route back once lerd-dns is up. Only an uplink gets the route: an Ethernet or Wi-Fi device, or any other link that carries the default route. A VPN, overlay or container link (`tailscale0`, `wg0`, `docker0`) keeps its own DNS, because a catch-all route on it would send every lookup to that link's resolver.
- **Working offline (Linux, systemd-resolved).** systemd-resolved refuses to resolve anything once no link is routable, which used to take `.test` down with your Wi-Fi even though lerd-dns was still answering. lerd keeps a dummy link, `lerd0`, whose only job is to carry the `~test` route so resolved still forwards `.test` to lerd-dns with no network at all. It is created by `lerd-dns-link.service` at boot, marked unmanaged so it never appears in your desktop's network menu, and carries no address you could collide with. See [Troubleshooting](../troubleshooting.md) for the detail.
- **Fallback DNS is disabled (Linux).** Keeping resolved willing to answer `.test` offline is the same switch that makes it chase ordinary names it cannot reach, so lerd writes `FallbackDNS=` empty in `/etc/systemd/resolved.conf.d/lerd-fallback.conf`. Without it every offline lookup of a non-`.test` name hangs for twenty seconds or more instead of failing immediately. Debian, Ubuntu and Fedora already ship these fallbacks off, so this only changes anything on Arch and its derivatives, and `lerd uninstall` puts them back. They also come back on their own if the link ever stops working: the fallbacks are only worth turning off while `lerd0` is there, so a start that cannot bring the link up removes the drop-in again rather than leaving you with neither.
- **LAN-IP healing.** When you expose a site to the LAN (see [LAN sharing](../usage/lan-sharing.md)) and the host's LAN IP later changes, `lerd-watcher` notices the drift, re-renders the `lan:expose` mapping to the current IP, and restarts `lerd-dns` so the exposed hostnames keep pointing at the right address. This runs even while lerd is otherwise idle.
- **macOS network watcher.** On macOS the watcher subscribes to the kernel's `PF_ROUTE` socket and triggers the same healing the moment an interface or route changes, rather than waiting for the next poll.

This is why a manual `lerd remote-setup` re-run after an IP change is usually no longer necessary.

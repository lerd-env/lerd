# Pre-release VM test plan

Internal maintainer checklist, not part of the published docs. Run it before
tagging a release. It exercises the whole app end to end on real guests, not
just the unit suite: install, upgrade, rollback, uninstall, a real framework on
a real site, services, workers, worktrees, and every user-facing surface.

CI and `/lerd-preflight` cover the code. This plan covers the parts only a real
machine can tell you about: the host installer, sudo bootstrap, systemd units,
DNS resolvers, podman networking, and the browser.

The phases that run over ssh have scripts in `tests/vm/`: `tests/vm/vm.sh run
<guest> <phase|all>` runs them on a guest and prints one PASS or FAIL line per
check, with the full output in `tests/vm/logs/`. Phase 10 (browser, tray) and
phase 14 (macOS) stay by hand. See `tests/vm/guests.example` to describe your
own machines; the scripts need no particular VM.

While developing, run only the phases a change touches, as a list in order
(`vm.sh run <guest> 05,06`); a long phase is cut into parts, so `6b` runs only
phase 6's sleeping services. A phase run alone refuses a guest whose installed
lerd differs from the pushed build in `~/rc`. `vm.sh timings <guest>` shows how
long each phase of the last run took and its slowest checks. A release still
runs `all`.

---

## Execution rules

These bind whoever runs the plan, a person or an agent, and whoever writes the
prompt that hands a lane to an agent. Nobody runs a plan of their own making.

1. **Every checkbox in a lane's phases is executed, in order, as written,**
   unless the tier rules below allow it to be carried. No
   scoping a phase down ("the basics", "one database", "where practical"), no
   substituting an easier check, no merging two items into one. A lane prompt
   names the lane, the guest and the phases, and nothing that narrows them.
2. **The only allowed skips are the ones this plan names:** a guest that cannot
   reach the item (the matrix and guest notes say which), a platform the item is
   not for, and the surfaces listed under "What this matrix cannot reach". Disk,
   time, turn limits, rate limits and "not driveable over ssh" are blockers, not
   skips: stop, fix the environment or report the blocker, and finish the item.
   An image item run in phase 0's images step is recorded in the lane as `SKIP
   covered in phase 0` with that step's result, not rerun.
3. **Every checkbox gets a line in the lane's results**, carrying the item's
   text word for word, then `PASS`, `FAIL` or `SKIP`, then the evidence (the
   command and the real output or HTTP code) or the named reason for the skip.
   A lane whose results have fewer lines than its phases have checkboxes is not
   done, whatever else it reports.
4. **Findings are reported FAILs first.** A lane summary opens with its FAIL and
   SKIP counts. "Every site answered 200" is never the headline.
5. **"Fixed" means the whole lane was rerun on the affected guests**, not only
   the finding's repro. A fix touching shared code (paths, mounts, unit naming,
   env wiring) reruns every lane that exercises that code.
6. **The results are compared with the previous run's**, item by item. An item
   that ran last time and did not run this time is a FAIL of the run, not a
   difference to note. A `CARRIED` item (see tiers below) counts as run.

---

## Tiers: what runs every time and what can be carried

Items are ordered by how likely a user is to hit them, and a run spends its time
where people live. The first install, the upgrade and the first sites are what
decides whether someone stays with lerd, so they are never carried.

**Tier 1, every run, never carried.** Phase 1 (except the IPv6-off pass, the
network-down pull and the macOS splash), phase 2, phase 9's detection, console
and first 200 on the second framework, phase 12, and phase 13's uninstall,
keep-data reinstall and 200 on a re-linked project. From the phases below them:
phase 5's first-use start, `lerd env` wiring, `db:create`, migrations and the
200 on a database route; phase 6's `queue:start`/`schedule:start`, `worker
list` and self-heal; phase 7's `lerd worktree add`, its 200, bare-git add and
`lerd worktree remove`.

**Tier 2, run when their code changed.** Everything not named in tier 1 or tier
3. Before a run, `git diff --stat <last-passing-commit> <candidate>` decides:
an item whose phase touches a changed package (for example `internal/dns`,
`internal/nginx` or `internal/certs` for phase 3, `internal/serviceops` for
phase 5, `internal/ui` for phase 10, `internal/plugins`, `internal/mcp` and
`internal/siteops` for phase 15, `internal/watcher` and `internal/systemd`
for phase 16) runs; when the diff leaves its packages
alone it may be recorded as `CARRIED <commit>`, naming the candidate it last
passed on, with that run's evidence. When in doubt it runs. Nothing is carried
across more than one minor release.

**Tier 3, once per release.** The IPv6-off pass, the network-down pull, the
legacy 7.4 and 8.6 items, the late-NIC network rig, the reboot items,
`lerd uninstall --force` on a second guest, and phase 14. They run on the first
candidate of a release and are carried to its later candidates unless their
code changed.

A lane's ledger still carries one line per checkbox: `PASS`, `FAIL`, `SKIP` or
`CARRIED <commit>`, so a carried item is visible and its age is known.

---

## The 200 rule

**A phase is not done until a real site answers a real HTTP request with 200.**

CLI output that says "started", a green dashboard pill, and a passing unit test
are all evidence of intent, not of a working stack. After every phase below, run
the check against the site you created in phase 2:

```bash
curl -s -o /dev/null -w '%{http_code}\n' -k https://demo.test        # expect 200
curl -s -o /dev/null -w '%{http_code}\n' http://demo.test            # expect 200 or 302 to https
```

On a `.localhost` guest (external-DNS mode, see phase 3) the same check is:

```bash
curl -s -o /dev/null -w '%{http_code}\n' http://demo.localhost       # expect 200
```

Anything other than 200 (or the documented 302) fails the phase, even if every
command before it printed success. Record the code you actually saw in the
sign-off table, not the code you expected.

---

## Guest matrix

Guests live under **system** libvirt (`qemu:///system`). George is in the
`libvirt` group, so `virsh -c qemu:///system start|console|shutdown` works
without sudo. **Run at most two guests at a time** (the host has 32 GB).

| Guest | Distro | Lane | Why it's in the matrix |
|---|---|---|---|
| `ubuntu26.04` | Ubuntu 26.04 | A — full pass | Primary reference platform, systemd-resolved |
| `ubuntu26.04` (snapshot) | Ubuntu 26.04 | B — upgrade/rollback | Needs an N-1 install to upgrade *from* |
| `omarchy` | Arch, Hyprland | C — DNS variants | NetworkManager + `dns=dnsmasq`, resolved masked |
| `fedora43-2-clone` | Fedora 44 | D — packaging | Homebrew-on-Linux path, `/usr`-owned binary |
| `silverblue` | Fedora Silverblue | E — immutable | rpm-ostree host, no writable `/usr` |
| `bazzite` | Bazzite (Kinoite) | E — immutable | The one guest kept in `.localhost` mode |

Lane A is mandatory every release. Lanes B and C are mandatory for any release
that touches the installer, DNS, or systemd units. Lanes D and E are mandatory
for a minor or major bump, optional for a patch that touches neither packaging
nor the host layer.

Guest notes worth remembering: never `pacman -Sy` on `omarchy`, its package set
is old enough that a partial upgrade breaks it, and it is the only guest with a
real graphical session, so the tray and a spawned terminal only appear there.
`bazzite` is deliberately left on `.localhost`, so put it back with
`lerd dns:disable` if a run converts it, and it is the guest lane E's
external-DNS phases belong on. `virsh shutdown` is ignored on `ubuntu26.04`:
`sync` over SSH then `virsh destroy`. The `ubuntu25.10` domain is not Ubuntu, it
boots Zorin to a login screen with no sshd, so nothing in this plan can drive
it.

---

## What 1.36.0 adds to this plan

The checks a release brings live in the phase they belong to rather than in a
section of their own, so a phase is always the whole story for its subject. This
index is only a reminder of where 1.36.0's went, and of what to delete from the
phases once the next release makes it ordinary.

| Change | Phase |
|---|---|
| Lerd Glance in place of the tray on Omarchy | 1, 13 |
| Node driven through mise by default | 1, 10, 12 |
| The ODBC stack in every PHP image, `lerd php:odbc` | 4 |
| `php:ports` actually publishing, tinker on the served PHP | 4 |
| `php:ondemand` switching the FPM pool | 4 |
| A service moving off a port taken while it was down | 5 |
| lerd's vhost following service installs, RustFS console logins | 5 |
| SpamAssassin scoring caught mail, admin tools fronting several engines | 5 |
| Store values an older binary cannot honour refused, schema-tree fetch | 5, 8 |
| Vite kept on plain HTTP, Vite+ `vp dev` served on the site domain | 6 |
| A partial user overlay keeping store detection | 6 |
| A SQLite project's worktree getting its own database copy | 7 |
| The MCP worktree tool leaving a tree ready, and picking its database | 7 |
| `db_isolated` living in `.lerd.local.yaml` | 7 |
| A parked site coming back when it is linked again | 8 |
| Debug lenses for ray, the app log, exceptions and messages | 10 |
| N+1 bursts grouped, test runs kept out of the buffer | 10 |
| Streaming mode hiding private workspaces | 10 |
| Desktop accents (Omarchy, KDE, GNOME, Yaru) and themed embedded dashboards | 10 |
| The dashboard as a chromeless app window on Linux | 10 |
| One header frame, git state on worktree tabs, card ordering | 10 |
| Notifications no longer silenced by a background tab | 10 |
| The tray unit disarmed when the tray is off | 10 |
| Doctor naming a Node manager in front of the shim | 11 |
| Store presets of installed services refreshed by the watcher | 12 |
| Uninstall removing the port drop-in and warning about dracut | 13 |
| Get started card, desktop theme suggestion, pre-release badges | 10 |
| Slug project names, nvm behind an npm prefix | 2, 11 |
| A framework's own installer, suggested services | 2, 9 |
| Initialize git on a site without a repository | 10 |
| Animations paused while the dashboard is unfocused | 10 |
| A reinstall keeping the preset it reads | 5 |
| A removed service staying removed, orphaned containers offered for removal | 5 |
| Removing a service from a site on its Overview, suggested services faded | 2, 10 |
| LAN share links and form posts on a secured Inertia site | 8 |
| Worktree envs following their site's port and runtime changes | 7 |
| The AI assistants switch on the System page | 10 |
| Keyboard and screen reader use, the installed app's title | 10 |
| Omarchy light themes, per-theme tones, the embedded frame's background | 10 |
| Embedded dashboards opening in the dashboard's language | 10 |
| Dashboard chrome following window focus on Plasma | 10 |
| A service stop logged once, no log stream for a stopped service | 10 |
| Composer's own home used for a global auth.json | 11 |
| Node versions read from mise files, `lerd worktree setup`, empty manifests settling | 7, 10 |
| Native capture seams, rebuilt native builds, no shared FPM containers on native | 14 |
| Idle-suspend putting services to sleep, waking them per request | 6 |
| Doctor explaining repeated macOS folder prompts, Xdebug across a runtime switch | 14 |

---

## What 1.38.0 adds to this plan

| Change | Phase |
|---|---|
| Plugins: every surface, the catalog, plugin services and the `plugin` MCP tool | 15 |
| NetworkManager hook keeps a stopped lerd-dns off the uplink | 3 |
| A command cut short takes what it started with it, in the container and on the host | 4, 14 |

## Phase 0 — baseline snapshots

Before touching anything, take two snapshots per guest so the destructive phases
are repeatable without a reinstall.

```bash
virsh -c qemu:///system snapshot-create-as ubuntu26.04 clean-no-lerd
```

Then install the **previous stable** release, create a site, and snapshot again
as `n-minus-1-with-site`. Lane B restores that one.

### Images first, once per candidate

Pulling and building images is most of a lane's wall time, and the candidate's
images do not change between lanes. So they are made and checked once, up
front, and every lane after that runs against the cache:

1. On each guest, from `clean-no-lerd`, add a `mirror.gcr.io` registry mirror
   for docker.io (every guest shares the host's NAT address, and Docker Hub
   rate-limits it mid-run otherwise).
2. Install the candidate, then pull or build every image the lanes use: each
   PHP version the plan names (8.3 to 8.6, 7.4), FrankenPHP, and every service
   preset phase 5 touches. Warm composer's and npm's caches by scaffolding one
   Laravel and one Symfony project and deleting them.
3. Run the image checkboxes here, where a download really happens: phase 1's
   download disclosure, `--no-pull`, `LERD_OFFLINE` and network-down items,
   phase 4's `php:rebuild`, `fetch`, legacy and prerelease items, and phase 5's
   pull disclosure items. They are not repeated in the lanes.
4. `lerd uninstall`, keeping podman's image store, and snapshot the guest as
   `images-cached`. Every lane except B restores `images-cached`, so its fresh
   install finds the images already there and spends no time pulling.

Rebuild the `images-cached` snapshots whenever the candidate changes anything
under `internal/podman/` that affects an image (a Containerfile, a pinned
tool, an image tag); otherwise a new candidate reuses them.

### Running the lanes

Run lanes in parallel, up to the host's guest limit, one runner per lane.
Split a lane at a phase boundary when it would outlast one runner (lane A at
phase 6). Keep every reboot item to the end of its phase so a phase reboots
once.

- [ ] `clean-no-lerd` snapshot exists on each guest in the matrix
- [ ] `n-minus-1-with-site` snapshot exists on the lane B guest
- [ ] `images-cached` snapshot exists on each guest, taken from the current
      candidate or from one whose images are unchanged

---

## Phase 1 — fresh install

Restore `clean-no-lerd` first.

- [ ] Ports 80, 443 and 5300 are free (`ss -ltnp | grep -E ':80|:443|:5300'`)
- [ ] `wget -qO- https://lerd.sh/install.sh | bash` completes without a traceback
- [ ] sudo is asked for **once**, up front, and the prompt names what it needs
- [ ] The one-off `sudo lerd bootstrap --system` step is visible in the output
- [ ] A new shell has `lerd` on PATH and `lerd --version` prints the RC version
- [ ] `lerd status` shows DNS, nginx, watcher healthy, no update notice
- [ ] `lerd doctor` is clean, or every finding is a known pre-existing one
- [ ] `lerd dns:check` walks the full chain and every layer is green

Repeat once with the local-build path on any guest, since the release binary and
the local one exercise different install branches:

```bash
make build && bash install.sh --local ./build/lerd
```

- [ ] `--local` install completes and `lerd status` is healthy
- [ ] Re-running the installer on this machine does **not** ask the DNS question
      again and does not change the mode it settled on
- [ ] A fresh install drives Node through mise, reusing a host mise when there
      is one, `lerd status` and the dashboard show no fnm, and
      `lerd node:manager fnm` is refused while the host has no fnm
- [ ] On Omarchy a fresh install turns the tray off and puts Lerd Glance on the
      bar, and a Glance plugin already installed is left as it was

Nothing may download without saying so first, and there has to be a way to say
no. The estimates are read off the registry manifest, so working them out must
itself download nothing.

- [ ] `lerd start --dry-run` reports what a start would pull or rebuild, and
      exits without starting anything
- [ ] Every command that can pull names the image and roughly its size before
      the first byte moves: `start`, `install`, `fetch`, `php:rebuild`, the
      service install and update paths, the FrankenPHP switch
- [ ] `--no-pull` and `LERD_OFFLINE=1` skip pulls and rebuilds unless the image
      is missing outright, and an already-working stack still starts
- [ ] Pull an image with the network down: the failure names the image, and
      nothing is left half-installed

A host with IPv6 turned off used to exit every container, so it gets its own
pass on one guest:

- [ ] With IPv6 disabled on the host, `lerd install --no-ipv6` (or
      `LERD_DISABLE_IPV6=1`) brings the stack up and **https → 200**

Then the ways in that are not a terminal:

- [ ] Opening the dashboard on a stopped lerd offers a Start button, and the
      start streams back unit by unit rather than leaving a dead page
- [ ] The Linux application entry cold-starts lerd and reports its progress
- [ ] macOS: the Lerd app's splash reads the same stream
- [ ] `lerd install` with no terminal asks nothing about the desktop app
- [ ] With `nginx.http_port: 18080`, `nginx.https_port: 18443`, no
      `/etc/sysctl.d/99-lerd-ports.conf` and the limit back at 1024, `lerd install`
      leaves both alone and nginx is published on 18443
- [ ] `lerd install --http-port 18080 --https-port 18443` on an installed lerd names
      `lerd nginx:ports` instead, and the same port given twice is refused, both
      with the ports unchanged
- [ ] A first install with another program on port 80 asks whether to serve on
      18080 and 18443: yes publishes nginx there, Enter keeps 80 and 443, and the two options take
      other ports without asking
- [ ] At a terminal a first `lerd install` greets, asks everything on its own
      pages, and shows only what applies: the dump tool follows the database,
      other ports come up when 80 is taken. The password is asked once, by
      sudo itself, and a wrong one leads back to the page
- [ ] The picked database and services run when it ends, and the others are not
      installed
- [ ] On a Mac without `install.sh` it also asks where PHP and the services run
      and the VM's memory, and ends up with what was picked
- [ ] macOS, by hand: native PHP picked on a fresh Mac builds no PHP image
      (`podman images` lists no `lerd-php`), and on Apple silicon comes with Apple
      containers picked. With them, on a Mac without Podman, the install ends without it, a site and a service answer,
      `lerd doctor` does not ask for it, and `lerd update` does not either
- [ ] macOS, by hand: on that Mac `lerd container:runtime podman` installs Podman,
      starts its machine, and the services answer again
- [ ] The install itself runs full screen: the bar only moves forward, **d** shows the
      details, and the end offers the dashboard or close. The output is kept in
      `~/.local/share/lerd/install.log`
- [ ] With the network off, `lerd install` stops with the reason, and **enter**
      goes on once it is back. Ctrl+C leaves a normal terminal
- [ ] `lerd install --check` reports missing packages, and fails without Podman
- [ ] macOS, by hand: after an uninstall that kept the data and removed Podman and
      container, `lerd install` asks where PHP and the services run with the saved
      answers picked, and Enter brings container back without Podman. A Lerd disk
      image left open does not hide the desktop app question
- [ ] With the service store out of reach, a first install after an earlier one
      still asks which database, from the services that earlier install saved
- [ ] The install asks whether Lerd starts at login, ticked by default, and
      `lerd autostart status` says enabled after it. Unticked, it says disabled

---

## Phase 2 — a real framework on a real site

This is the phase the 200 rule anchors on. Use a genuine framework scaffold, not
an `index.php` with `echo`.

```bash
cd ~/Projects
lerd new demo                # Laravel by default
cd demo
lerd setup --all --skip-open
```

- [ ] `lerd new` scaffolds through the framework's own create command
- [ ] `lerd setup --all` runs composer install, npm install, `lerd env`, and the
      framework's own setup steps (migrations, storage link) without prompting
- [ ] `.env` exists, and the backup is named after the file the framework
      actually reads and sits beside it (`.env.before_lerd` at the root for a
      plain dotenv project). `.lerd.yaml` is written on demand, by the commands
      that have something to record in it, so a freshly scaffolded project not
      having one yet is correct
- [ ] `lerd sites` lists `demo` with the right PHP version and doc root
- [ ] `lerd which` resolves PHP version, Node version, doc root, nginx config
- [ ] **`curl -k -s -o /dev/null -w '%{http_code}' https://demo.test` → 200**
- [ ] The framework's welcome page renders in a browser with a valid padlock
- [ ] `lerd site:doctor` is clean
- [ ] `lerd new "My Demo"` refuses the name and suggests `my-demo`, the
      wizard slugs the name as you type, and linking a folder with spaces in
      its name puts dashes in the domain, **200**
- [ ] With nvm as the Node manager and a `prefix` set in `~/.npmrc`, `lerd
      setup --all` runs every npm step, and `~/.npmrc` is left untouched;
      with Node management declined, `lerd npm` outside a project adds no
      version to nvm, and with nvm's default an alias of another alias
      (`lts/*`) the Vite worker's unit names the same version `lerd node -v`
      reports
- [ ] On a project whose packages want a service (Redis, Meilisearch), the setup
      wizard suggests one, naming the package, and puts forward the one this
      machine already runs. A linked site shows the same as a Suggested card on
      its Overview; Add wires it into `.env` and keeps every key already there
      (`APP_KEY` included), dismiss keeps it gone for good

A `.lerd.yaml` is committed, so the answers that belong to this machine alone
live beside it and have to win without ever being written back to the repo:

- [ ] A suggested service's card is drawn dashed and faded until hovered, so it
      does not read as one the site already uses
- [ ] A key set in `.lerd.local.yaml` overrides the same key in `.lerd.yaml`,
      and a save from any command keeps the local key out of the committed file
- [ ] A PHP or Node version pinned only in the local file is the one the link
      applies and the one `lerd which` reports
- [ ] Changing a key the local file owns from the CLI says so rather than
      appearing to take
- [ ] `git status` in the project is clean after all of it

### The `.test` HTTP / HTTPS toggle

The most-used toggle in the app, and the one with the most moving parts: nginx
vhost, mkcert cert, `.env` `APP_URL`, and the framework's own URL generation.
Test it in both directions, twice, and check both schemes after each flip. A
site is only correct when the *other* scheme behaves correctly too.

Start secured (`lerd secure demo` if it isn't):

- [ ] **`curl -k https://demo.test` → 200**
- [ ] **`curl http://demo.test` → 302 redirecting to `https://demo.test`**
- [ ] `curl https://demo.test` **without** `-k` also returns 200, proving the
      mkcert CA is trusted by the system store, not just tolerated
- [ ] `APP_URL` in `.env` is `https://demo.test`
- [ ] The browser shows a valid padlock, no mixed-content warnings in the console
- [ ] Generated asset and route URLs in the page source are `https://`

Flip to plain HTTP:

- [ ] `lerd unsecure demo`
- [ ] **`curl http://demo.test` → 200**
- [ ] `https://demo.test` no longer serves a redirect loop or a stale cert: it
      refuses cleanly, and the browser shows no half-secured state
- [ ] `APP_URL` in `.env` is `http://demo.test`
- [ ] Page source now emits `http://` asset and route URLs
- [ ] `lerd sites` and the dashboard both show the site as HTTP

Flip back:

- [ ] `lerd secure demo` reissues the cert
- [ ] **`curl -k https://demo.test` → 200** and **`curl http://demo.test` → 302**
- [ ] `APP_URL` is back to `https://`, nothing else in `.env` was rewritten
- [ ] `lerd secure --renew demo` reissues on demand, expiry resets, **https → 200**

Then the same toggle from the other surfaces, since they take different code
paths than the CLI:

- [ ] Dashboard per-site HTTPS toggle: off → **http 200**, on → **https 200**
- [ ] TUI inline toggle does the same
- [ ] Toggle three times in a row with no `lerd restart` in between and confirm
      nginx never ends up serving a stale vhost, **200 after each flip**
- [ ] A second site secured while the first is unsecured: both serve correctly
      at the same time, **200 each on their own scheme**
- [ ] `lerd stop && lerd start` with one secured and one unsecured site: both
      come back on the right scheme, **200 each**

---
- [ ] A project set up before it had git: its first commit carries no
      `.lerd.local.yaml`

## Phase 3 — the `.localhost` path and the DNS round trip

Both TLD modes must serve. Phase 2 covered `.test` on both schemes; this phase
covers external-DNS mode and, more importantly, the transition between the two,
which is where the interesting failures live.

Starting from lerd-managed DNS (`.test`):

- [ ] `lerd dns:disable` tears down `lerd-dns` and moves sites to `*.localhost`
- [ ] `lerd sites` now shows `demo.localhost`
- [ ] **`curl -s -o /dev/null -w '%{http_code}' http://demo.localhost` → 200**
- [ ] `lerd secure` refuses with a clear message about needing managed DNS
- [ ] `lerd init` skips the HTTPS question
- [ ] `lerd dns:check` prints "DNS managed externally", does not probe
- [ ] The dashboard DNS panel shows a `disabled` pill, System tab drops the row,
      the tray shows a muted DNS dot
- [ ] The per-site HTTPS toggle is a muted lock with an explanation

Back the other way:

- [ ] `lerd dns:enable` brings `lerd-dns` up and moves sites to `*.test`
- [ ] Sites that were HTTPS before the disable come back **as HTTPS**, cert
      reissued, `.env` synced to `https://`
- [ ] Sites deliberately left on plain HTTP stay HTTP
- [ ] **`curl -k ... https://demo.test` → 200**

On a guest with a custom TLD configured, confirm the toggle preserves it rather
than flipping it to the canonical default.

On a NetworkManager plus systemd-resolved guest, the dispatcher hook routes the
uplink at `127.0.0.1:5300` only while lerd-dns is serving (#2278). A dead server
left there is where resolved fails over after one dropped upstream query:

- [ ] With lerd-dns up, reconnecting the uplink puts `127.0.0.1:5300` on it
- [ ] With lerd-dns stopped, reconnecting the uplink leaves its DHCP DNS alone
- [ ] Internet lookups still resolve while lerd-dns is stopped
- [ ] `lerd start` puts `127.0.0.1:5300` back on the uplink
- [ ] **`curl -k ... https://demo.test` → 200** after that `lerd start`
- [ ] After saving a host-local upstream, external lookups use it and local
      HTTPS still works after `lerd start` and a network reconnect. `lerd quit`
      restores the connection's DNS and internet lookups work immediately.

---

## Phase 4 — PHP versions

- [ ] `lerd php:list` shows the installed versions
- [ ] `lerd use 8.5` builds/pulls and switches the global version
- [ ] `lerd isolate 8.3` in the site writes `.php-version`, updates `.lerd.yaml`,
      re-links, and `lerd which` reports 8.3
- [ ] **https → 200 on the isolated version**
- [ ] `lerd fetch` pulls a prebuilt base for a version not yet installed
- [ ] `lerd php:rebuild` completes and sites still serve
- [ ] `lerd xdebug on 8.3 --mode debug`, `lerd xdebug status` reflects it,
      **https → 200 with Xdebug loaded** (`lerd php -m | grep xdebug`)
- [ ] `lerd xdebug off 8.3`, **https → 200**
- [ ] `lerd php:ext add ds` rebuilds and the extension is loaded (redis already
      ships in every image, so adding it is refused)
- [ ] `lerd php:ext remove ds` rebuilds cleanly
- [ ] `lerd php:ini shared` opens in `$EDITOR` and an edit survives a rebuild
- [ ] Legacy tier: `lerd isolate 7.4` on a throwaway site pulls the frozen image
      and serves **200**, then put the site back on 8.4
- [ ] PHP 8.6: a bare `lerd fetch` builds it, `lerd use 8.6` serves a
      released build with no stage mark anywhere a version is picked,
      **https → 200** on it, and FrankenPHP does not offer it
- [ ] On 8.6 the image ships redis, imagick and mongodb (built without pecl,
      which 8.6 removed) and advertises no igbinary, pcov or xdebug
- [ ] `lerd shell 8.5` drops into that version's container from anywhere, and
      the dashboard's shell button opens the same one
- [ ] `lerd php:ports` and `lerd php:pkg` report the version's ports and packages
- [ ] `lerd php:ports add 5199` really publishes the port (`podman port` on the
      FPM container shows it), and `php:ports remove` takes it back off
- [ ] `lerd php -m` lists odbc and PDO_ODBC on every version, and
      `lerd php:odbc add <name> <driver.so>` registers a vendor driver that
      `php:odbc list` shows loading, **https → 200** after `remove`
- [ ] A site linked on one version while its `.lerd.yaml` pins a version that
      is not installed runs tinker (the dashboard's editor) and `lerd logs` on the version it is
      served with, the one the dashboard shows
- [ ] `lerd php:rebuild` discloses the base image and its size before pulling
- [ ] `lerd fetch` names the versions whose image is built but that nothing
      serves from yet, and points at `lerd php:rebuild`, so `lerd php:list` and
      `lerd new` no longer contradict the command before them
- [ ] A site whose `.lerd.yaml` declares `env_provider`: `lerd env` with no
      terminal refuses it and names `lerd env --yes`; `lerd env --yes` runs it
      and writes `$XDG_RUNTIME_DIR/lerd/env/<site>.env` with mode 0600, and
      none of its values lands in the site's `.env`
- [ ] **https → 200** with the provided values on the page, a quoted
      multi-line value (a PEM key) whole, and `lerd php` in the site sees them
      too, while an exec whose `LERD_SITE` names another site loads nothing
- [ ] Two sites on the same FPM container giving one key different values
      never see each other's across 400 alternating concurrent requests
- [ ] A changed provider value reaches the next request after
      `lerd env --yes`, with no restart
- [ ] The demo's queue worker runs a job that sees the demo's provided value
- [ ] Unlinking a site removes its provided-env file
- [ ] `lerd php`, `lerd artisan` and a `vendor/bin` command stopped with
      SIGTERM, SIGINT or SIGHUP take what they started in the container with
      them, a child in a session of its own and one that ignores SIGTERM included
- [ ] A run killed with `kill -9`, and a run that ended on its own but left a
      background child, are cleaned up by lerd-watcher within a minute, and two
      runs at once: stopping one leaves the other running
- [ ] Ctrl+C on a terminal, and closing the terminal, stop the run in the
      container
- [ ] Closing an MCP session during an `artisan` call ends the call and
      `lerd mcp` exits
- [ ] The dashboard's tinker gives up after 30 seconds, and when the browser
      disconnects, and what it started in the container goes with it
- [ ] A host command (`lerd sail` runs `vendor/bin/sail` on the host) stopped
      with SIGTERM or `kill -9` takes its whole process group with it, and
      Ctrl+Z, `fg` and Ctrl+C in an interactive shell stop, resume and end it
      with the shell still usable
- [ ] A root CA added on the host (a company CA in the distro's local anchor
      folder) is refused inside the PHP image until `lerd php:trust-host-ca on`
      and `lerd php:rebuild`, then trusted, and gone again after `off` and a rebuild
- [ ] Changing `.php-version` on a **secured** site rewrites the HTTPS vhost it is
      served from (no `<domain>-ssl.conf` left beside it) and answers on the new version
- [ ] `lerd php:ext add amqp` with no `--apk-deps` rebuilds and amqp is loaded
- [ ] An installed PHP version whose image is gone (a failed build, `podman rmi`)
      builds it again on the next `lerd php` instead of failing to start
- [ ] In a Laravel 11 project not linked yet, `lerd isolate 8.5` is refused with
      nothing written, `--force` pins it and says link will run 8.4, and
      `lerd link` names the `.php-version` pin it moved
- [ ] A project whose `composer.json` requires `"php": "^8"` takes
      `lerd isolate 8.4`, the bare major read as `^8.0`
- [ ] PHP 8.6, which ships no pecl: `lerd php:ext add lzf` builds it from its
      release tarball and it is loaded
- [ ] With a provider set, `lerd site:doctor` shows no Env Drift for a key
      `.env.example` lists and only the provider supplies
- [ ] A provider that is a CLI in `~/.local/bin` runs from `lerd env` under
      systemd's bare `PATH` (`env -i PATH=/usr/bin:/bin`), as the watcher's
      start on boot runs it
- [ ] A changed provider command run by `lerd env` with no terminal waits for
      approval and removes the site's provided-env file
- [ ] A provider that fails after giving values removes the site's
      provided-env file, and the next request sees none of the values it gave
- [ ] `lerd env` runs the provider after it writes `.env`: with `APP_URL`
      removed, a provider that reads it from `.env` sees the value restored
- [ ] With an IDE listening on port 9003 that never answers, `lerd xdebug on 8.3
      --mode debug` and `lerd xdebug off 8.3` both finish
- [ ] `lerd php:ondemand on` restarts the FPM containers with `pm = ondemand`
      (`php-fpm -tt` in the container says so), the site still serves
      **https → 200**, and `php:ondemand off` puts `pm = dynamic` back
- [ ] The MCP `runtime` tool's `trust_host_ca` reports the setting, and its
      `mode: off` saves it and rebuilds the PHP images
- [ ] `DB_CONNECTION=other lerd php -r …` in a site whose `.env` sets another
      value warns on stderr naming the variable and not its value, and with
      `LERD_PASSTHROUGH_ENV=DB_CONNECTION` the value arrives and nothing is said;
      a command run from a subfolder of the project warns the same

---

## Phase 5 — services

Add, use, and remove at least one database and one non-database service.

- [ ] `lerd service preset` lists presets, `lerd service search redis` filters
- [ ] `lerd service start mysql` auto-installs on first use and comes up
- [ ] MySQL runs with the binary log off: `SELECT @@log_bin` returns `0`
- [ ] `lerd env` wires `DB_*` into the site `.env` from the preset
- [ ] `lerd db:create demo` creates `demo`, and `demo_testing` only when the
      project's tests use that database rather than SQLite
- [ ] Migrations run against the service (`lerd artisan migrate`)
- [ ] **https → 200 on a route that hits the database**
- [ ] `lerd service start redis`, env wiring lands, cache/queue driver works
- [ ] `lerd service start mailpit`, its web UI answers on its published port
- [ ] Stop mailpit, bind its web port with another process, start it again: it
      moves to a free port instead of restart-looping, and `.env` and the
      dashboard follow
- [ ] `lerd service preset spamassassin` rewires mailpit with no setting, a
      caught message shows a score, and removing it unwires mailpit
- [ ] A Laravel mail carries `X-Lerd-View` naming its Blade templates, and the
      Mail lens shows them
- [ ] `lerd service list` shows status, version, and the Update column
- [ ] `lerd service port mysql 3307` moves the published port, `.env` follows,
      **https → 200**
- [ ] `lerd service expose mysql 33061:3306` publishes an extra port
- [ ] `lerd service pin redis` / `unpin` persists across a restart
- [ ] `lerd service update mysql` applies the in-strategy update, **https → 200**
- [ ] `lerd service rollback mysql` swaps back, **https → 200**
- [ ] `lerd service migrate mysql <target>` does the dump + restore and the old
      data dir and dump are under `~/.local/share/lerd/backups`
- [ ] `lerd service reinstall redis` comes back at the same version, and a
      reinstall keeps the preset it reads instead of refetching it from the store
- [ ] A removed service stays removed: `lerd start`, `lerd install` and a link of
      a site whose `.lerd.yaml` still lists it do not bring it back, and a
      service container nothing owns shows as orphaned in the resources card
      with a trash action that removes it
- [ ] A site's Overview X on a service takes it out of `.lerd.yaml` and puts
      the env keys it wired back to the project's example values, leaving the
      service and its data alone; a plus on an env-only service records it in
      `.lerd.yaml` without rewiring, **200** after each
- [ ] Start RustFS after `lerd start`, from the CLI and from the dashboard: its
      console opens straight away through lerd's own vhost, already logged in on
      the bucket clicked, and again once its session has run out
- [ ] With phpMyAdmin and Adminer both installed, a PostgreSQL card opens
      Adminer on PostgreSQL, the higher `admin_rank` wins on MySQL, and the
      suggestion banner stays quiet
- [ ] pgAdmin opened over plain `http://127.0.0.1:7073` keeps its session
      across actions
- [ ] On Fedora or Silverblue, `mysqldump --result-file ~/dump.sql` through the
      shim writes the file instead of failing on SELinux
- [ ] `lerd service remove mailpit` stops and removes it cleanly
- [ ] `lerd service remove mysql --purge` renames the data dir aside as
      `mysql.pre-remove-<ts>` and leaves it recoverable
- [ ] After removing mysql the site degrades honestly: `lerd site:doctor` names
      the missing database rather than the app 500ing silently
- [ ] Reinstall mysql, restore, **https → 200 again**

A service can be reached on a domain rather than on a port:

- [ ] A preset that declares one is served at its own `.test` domain, answers a
      browser preflight there, and `lerd env` writes that domain into the site
- [ ] The app and the browser use the same address, and `lerd site:doctor` calls
      the site wired whether its PHP runs in a container or on the host

Database operations:

- [ ] `lerd db:export -o dump.sql` then `lerd db:import dump.sql` round trips
- [ ] `lerd db:snapshot before-change`, change data, `lerd db:restore
      before-change` puts it back, `lerd db:snapshots` lists it,
      `lerd db:snapshot:rm` removes it
- [ ] Settings > Snapshots lists every engine's snapshots with a Service
      column, filters by service, and acts on the right engine
- [ ] `lerd db:snapshot:auto` schedules snapshots globally and per site,
      retention drops the oldest past the window, and `lerd db:snapshot:keep`
      exempts one from it for good
- [ ] `lerd db:snapshot:auto database mysql <name> on` lists a database no
      site points at in the status, and refuses a site's own database naming
      the site
- [ ] `lerd db:shell` opens an interactive shell
- [ ] `lerd db:move --from mysql --to mysql-9-7 --site demo` (a move stays
      within one engine family) moves the schema and
      repoints `.env`, **https → 200**
- [ ] `lerd db:extension` lists what the engine can create, and adds one
- [ ] `lerd minio:migrate` moves an existing MinIO volume onto RustFS

Every service path that can pull says what it will fetch first:

- [ ] The install, update, migrate, rollback and reinstall paths each name the
      image and roughly its size before downloading
- [ ] The dashboard turns the same estimate into a confirmation naming the image
      and the download, and an image already in the local store needs no click
- [ ] The MCP server answers with the image and its size instead of starting a
      download on behalf of someone who never typed the command


Removing a service and what it leaves behind:

- [ ] `lerd service remove <svc>` on a service a site's `.lerd.yaml` still
      lists: `lerd install` and `lerd link` skip it and it stays gone; the
      site's card shows it "Not installed" with a + action that installs it
- [ ] A service container nothing installed owns shows in the Resources card's
      Orphaned list, and its trash button stops and removes it
- [ ] RustFS's console opened straight after the service starts loads, rather
      than answering "server context is not ready"
- [ ] Mailpit embedded in the dashboard on lerd.localhost answers its API with
      the browser's Origin and opens its live websocket, with no cors warning
      in its log
- [ ] `lerd service remove` on a stopped service, or on an external server,
      does not print "stopping lerd-<name>", since there is nothing to stop
- [ ] A mail caught while no dashboard is open is in the bell when one opens,
      still unread, and a restart of lerd-ui keeps it there
- [ ] `lerd db:use` onto an external server on 3306, for a site whose PHP runs
      on the host while lerd's MySQL is published elsewhere, keeps
      `DB_PORT=3306` rather than taking MySQL's published port
- [ ] A site on `DB_CONNECTION=mariadb` keeps that driver through the env
      runs `lerd service domain mysql` starts, setting and removing it
- [ ] `lerd service remove` and `lerd service stop` on a name lerd never
      installed fail with `unknown service`, and neither records the name
- [ ] `lerd service external <name> --engine redis` refuses a wrong password,
      adds the server once it answers `PING`, and `lerd service use <name>`
      writes its host, port and password into the site's env without starting
      lerd's redis
- [ ] The MCP `service` tool has no `external` action, and its `use`
      points a site at a server added with `lerd service external`
- [ ] MCP `db restore` answers, `db restore_status` says done, and killing the
      MCP server during a restore does not stop the load
- [ ] `lerd env` on a host-proxy site whose name contains `lerd-` keeps that
      domain in `APP_URL` while it moves service hosts to `127.0.0.1`
- [ ] `lerd service domain mailpit vmmail` serves its web UI on that domain
      and a WebSocket handshake to `/api/events` there answers 101
- [ ] `lerd service exec mysql -- <command>` prints the command's output and
      exits with its code, and a name lerd never installed is refused
- [ ] A server on this machine that only listens on `127.0.0.1` is added with
      a warning, and `lerd service use` refuses it for a site whose PHP runs in
      a container, naming the setting to change and leaving `.env` and
      `.lerd.yaml` alone. It is taken once the server listens on `0.0.0.0`
- [ ] `lerd db:use` refuses a MySQL server whose user is only granted for
      `localhost`, showing the server's own answer, and takes it once the user
      exists for `%`
- [ ] `lerd env`, or `lerd link` with its wizard, on a site whose `.env` names a database server that is up and
      not lerd's says nothing was copied, and the commands it prints put the
      site back on that server with its data
- [ ] The default services come from the store: `mysql.yaml` and `redis.yaml` are
      cached in `~/.local/share/lerd/service-presets/`

---

## Phase 6 — workers

- [ ] `lerd queue:start`, dispatch a job, it runs; `lerd queue:stop` stops it
- [ ] `lerd schedule:start` / `stop`
- [ ] `lerd worker list` shows the framework's workers from the store YAML
- [ ] `lerd worker start <name>` / `stop <name>` for a non-queue worker
- [ ] Horizon: `lerd horizon:start`, its dashboard route answers **200**,
      `lerd horizon:reload on` toggles watch mode, `lerd horizon:stop`
- [ ] Reverb: `lerd reverb:start`, a WebSocket client connects, `lerd reverb:stop`
- [ ] Kill a worker process by hand and confirm self-heal restarts it
- [ ] `lerd idle on`, `lerd idle timeout 1m`, wait, confirm workers suspend, then
      hit the site and confirm they resume, **https → 200**
- [ ] `lerd idle pin demo` keeps it awake; `lerd idle status` reports both states
- [ ] `lerd idle off` resumes everything

Idle-suspend can put services to sleep too (`idle_suspend.services`, off by
default). Run this on at least two distros, with one mysql site on **https**,
and `lerd idle timeout 1m` so each round takes a couple of minutes:

- [ ] `lerd idle services on`: once every site using a service has been idle a
      minute, `lerd idle status` lists it sleeping, `podman ps` shows only nginx,
      dns and php-fpm, and the dashboard shows the moon and "N/M suspended"
- [ ] A cold request to a sleeping site answers the app's own response in the
      wake time, **https → 200**, with no redirect: `curl -sk` without `-L`.
      Record the time; mysql lands around 1.3–1.6s, redis around 0.5s.
      An unregistered subdomain (`tenant.<site>.test`) wakes the site the same way
- [ ] A cold `curl -X POST -d a=1` reaches the app with its body and gets the
      app's own answer (a 405 or 419 is fine), not a 307 and not the waking page
- [ ] Fire a request the instant `lerd idle status` lists mysql, while its stop
      is still running: it still answers **200**, and the watcher log shows mysql
      waking straight away, not on the next tick
- [ ] `lerd stop && lerd start` while asleep leaves the services asleep and the
      next cold request still answers **200**
- [ ] `lerd install` while asleep keeps the sites on their waking vhost
      (`grep _lerd/wake` on the vhost) and the next cold request answers **200**
- [ ] A site's `php artisan` (or the framework console) wakes its database, and
      the next page load is warm with no redirect
- [ ] Opening a sleeping service's dashboard shows the waking page, then the
      dashboard; adminer wakes its databases with it, mailpit wakes spamassassin
- [ ] A dashboard left open keeps its service awake past the timeout, and the
      service sleeps once the overlay is closed
- [ ] A sleeping engine's Databases tab wakes it and lists the databases, with
      no "start the engine" hint and no connection error
- [ ] Automatic snapshots on (`lerd db snapshot:auto on --every 1m`) with mysql
      asleep since a change: restarting the watcher starts mysql once for every
      due database, dumps them, and stops it again (a few seconds); a second
      pass with nothing changed takes no snapshot
- [ ] `lerd service pin <svc>` keeps it awake; the pin button sits in the
      service's button group while services sleep
- [ ] `lerd service stop <svc>` on a sleeping service keeps it stopped
- [ ] A container site whose `.env` no longer names mailpit, with lerd env's
      record still listing it, pinned, does not keep mailpit awake, and its
      Overview drops mailpit; one reaching a service by its domain keeps it
- [ ] `lerd idle services off` wakes everything, puts the real vhosts back, and
      the sites answer **200**

The named start commands are generated from the framework definition now, so
what they accept has to come from the definition rather than from a fixed set:

- [ ] Each generated command's flags match its worker's `tune_command`
      placeholders, and each default is the value in the plain command
- [ ] A worker with a reload variant gets its reload toggle the same way
- [ ] A project cloned but not linked yet still gets its worker commands,
      resolved from the framework named in `.lerd.yaml`, and they answer with
      the link hint rather than an unknown command
- [ ] A worker declaring `requires_service` refuses to start without it, and its
      unit orders after that service rather than racing it at boot

A worker can also declare the dev server it starts and hold the port it needs:

- [ ] A worker declaring a `dev_server` starts it, the page it serves answers,
      and the host reaches it through the worker's proxy
- [ ] Its `dev_server_port` is held while the worker runs, carried into the
      container, and released when it stops
- [ ] Two sites running such a worker at once do not collide on a port
- [ ] A vite worker stays on plain HTTP even with a Valet or Herd certificate
      named after the project on disk, and assets and HMR load, **200**
- [ ] A Laravel starter kit on Vite+ (`vp dev`) starts its vite worker and the
      page loads `/@vite/client` through the site's own domain, **200**

A project's answers to those flags are committed rather than retyped:

- [ ] Passing a flag to a start command writes it under `worker_options` in
      `.lerd.yaml` instead of tuning a single run
- [ ] A value equal to the framework's default is not stored, so a later store
      change to that default still lands
- [ ] A value carrying whitespace is refused
- [ ] The dashboard's gear beside a worker offers one field per declared option,
      prefilled from the project and showing the definition's default, and
      saving restarts a running worker
- [ ] macOS: `lerd workers mode` shows and sets how workers are launched. On
      Linux the command is config only and reports nothing about what is running

The store's package layer sits under the definitions:

- [ ] `lerd framework list` prints every package the store publishes, what each
      declares, which file answers for the project you are in, and whether that
      project requires it, reading the cache without fetching
- [ ] A user overlay in `~/.config/lerd/frameworks` that only adds a worker
      keeps the project detected as its framework, and the worker is listed
- [ ] A package declaration wins a name collision with a version file, and a
      user overlay and the project's `.lerd.yaml` still sit above both
- [ ] With the network down, a version never fetched falls back to the newest
      cached file below it rather than losing the worker
- [ ] A worker started while its site sleeps under idle-suspend, one not on
      the suspended list, is put to sleep at the next sweep rather than left
      running with the site still reported idle
- [ ] Pausing a site idle-suspend has put to sleep, then `lerd idle off`,
      leaves its workers stopped; `lerd unpause` brings them back
- [ ] A worker started by hand on a paused site is stopped by the watcher
      within two minutes, and `lerd unpause` brings it back
- [ ] After a reboot, a PHP version only a paused site uses is stopped a
      minute after login; the default version stays up
- [ ] With services sleeping, `lerd idle pin <site>` shows on the open
      dashboard within seconds, its services naming the site that keeps them
      awake, and `lerd idle unpin` takes that away as quickly
- [ ] macOS: a started queue worker and a vite worker run under lerd-supervisor, not
      launchd: `launchctl list | grep -E 'queue|vite'` is empty and each has a unit
      in `~/.local/share/lerd/runner`. `kill -9` the worker's process and it comes
      back with a new pid and nothing left of its old process group
- [ ] macOS: `kill -9` lerd-supervisor while a queue worker runs; launchd brings
      it back and the worker keeps its pid, with one `queue:work` process
- [ ] macOS: closing a NativePHP window (an `on-failure` worker) leaves it closed,
      while a worker that crashes is started again
- [ ] macOS: upgrading from a release whose workers were launchd jobs moves them
      to lerd-supervisor on its first start: their plists are gone and they still run
- [ ] macOS: with a queue worker running, sleep the Mac for a few minutes and wake
      it; the lerd-supervisor log says it is holding workers, the queue comes back once
      its database answers, and its log shows no burst of connection failures
- [ ] macOS: with a vite and a queue worker running, `make install` restarts
      lerd-supervisor and lerd-watcher and both workers keep their pids; `lerd
      stop` then stops them
- [ ] macOS: `lerd service stop mysql`, sleep and wake the Mac; mysql stays
      stopped while the site's other services come back
- [ ] macOS: services are not launchd jobs: `launchctl list | grep -E
      'redis|mysql'` is empty and each has a file in `~/.local/share/lerd/containers`;
      `lerd service stop/start redis` and `lerd stop` / `lerd start` work, and an
      upgrade from a release with service plists removes them, containers kept running
- [ ] macOS native runtime: each PHP version runs under lerd-supervisor, not
      launchd (`launchctl list | grep native-php` is empty), sites answer, `kill -9`
      the pool's php-fpm and it comes back, and a php.ini edit reloads it
- [ ] macOS: lerd-supervisor is lerd's only launchd job and its one Login Item;
      ui, watcher, tray, dns, autostart, a Stripe listener and host nginx (native
      runtime) run under it, an upgrade moves their plists over, and logging out
      and back in brings everything up again
- [ ] `/api/stats` tags each row with what it is: the site's queue worker reads
      `"kind":"worker"` with the site's name as its `site` and `queue` as its
      `worker`, and `lerd-ui` reads
      `"kind":"lerd"`
- [ ] Starting or stopping a worker (`lerd worker start schedule`, the
      dashboard toggle) in a project whose `.lerd.yaml` is committed leaves it
      byte-identical and records the choice under `worker_overrides` in
      `.lerd.local.yaml`; `lerd start`
      brings back the committed list with those exceptions applied
- [ ] A worker started in a project with no `.lerd.yaml` yet writes the file
      with that worker in its `workers:` list
- [ ] Two host workers and a container worker running the same command in one
      directory, and a host worker whose command is wrapped in `sh -c`: stopping
      one leaves the others running in the container, and the stopped one leaves
      nothing behind there
- [ ] macOS: a custom worker whose command is `sh -c "FOO=bar php artisan
      queue:work"`: kill its host-side `podman exec` and one `queue:work` comes
      back in the container, not two; `lerd worker stop` leaves none
- [ ] Over MCP, `schedule_start` starts the same unit `lerd worker start
      schedule` writes, a timer or a service as the definition gives it, and
      `schedule_stop` stops it
- [ ] With redis stopped and `QUEUE_CONNECTION=redis # a comment` in `.env`,
      `lerd worker start queue` refuses and says to start redis
- [ ] With idle-suspend on, a file in `database/` ending in `-wal` written every
      15s does not keep the site awake, and saving a migration wakes it
- [ ] With the queue running, changing `CACHE_STORE` or `QUEUE_CONNECTION` in
      `.env` restarts it: a job dispatched to the new queue runs with no manual
      `queue:stop` / `queue:start`, and a job already running finishes first
- [ ] Opening sleeping Typesense Dashboard from the sidebar shows the waking
      page, then the dashboard already logged in, not its login form
- [ ] Linux: with `/run/current-system/sw/bin` present, as on NixOS, `lerd worker
      start vite` writes it into the unit's `PATH` after `/usr/bin:/bin`
- [ ] With idle-suspend on, the dashboard's Services and Workers cards add
      what the sleeping services and workers held to their suspended count,
      `about … freed` on Linux and `freed in the VM` for the services on macOS,
      and the figure goes once they wake
- [ ] Delete the site's folder and put it back at the same path while a process
      still runs in the old one, wait 30s, and a `.env` change still restarts the
      queue, with no watcher restart
- [ ] **Add worker** on the site page saves a project worker to `.lerd.yaml`
      and starts it beside the framework's, a name the site already has is
      refused, and its gear edits the command (restarting it) and removes it
- [ ] With idle-suspend on, the request that wakes an idle-suspended site is
      marked cold in Recent requests and the following request is warm

---

## Phase 7 — git worktrees

Both the wrapper and bare git, since the watcher pipeline has to handle both.

```bash
cd ~/Projects/demo
lerd worktree add -b feat-x
```

- [ ] The wrapper prompts for DB isolation and the frontend build
- [ ] The checkout lands inside the project at `~/Projects/demo/demo-feat-x`,
      and the parent's `git status` stays clean
- [ ] Dependencies install, env is seeded, a vhost appears
- [ ] `lerd sites` lists the worktree site
- [ ] **`curl -k https://feat-x.demo.test` (or the assigned domain) → 200**
- [ ] With isolated DB: the schema `demo_feat_x` exists, the worktree `.env`
      points at it, `db_isolated: true` is in its `.lerd.local.yaml`, the
      committed `.lerd.yaml` is untouched and `git status` in it is clean
- [ ] With shared DB: the worktree uses the parent's schema
- [ ] Per-worktree asset worker starts as its own unit and Vite picks a free port
- [ ] `lerd worktree wait ../demo-feat-x --timeout 10m` returns only once the
      pipeline has actually settled
- [ ] A worktree whose `package.json` declares no packages settles: the watcher
      does not reinstall it every minute and `lerd worktree wait` returns
- [ ] A worktree another tool made with plain `git worktree add` is finished by
      `lerd worktree setup` run inside it: it waits for the install, then runs
      the asset build, the database pick and migration and the framework's
      worktree commands, **200 on the new worktree**
- [ ] Now the bare-git path: `git worktree add ../demo-feat-y -b feat-y`, the
      watcher runs the same pipeline unprompted, **200 on the new site**
- [ ] Restart the daemon (`lerd stop && lerd start`) and confirm per-worktree
      units recover, **200 on both worktrees**
- [ ] `lerd worktree remove feat-y` stops the units before git tears the tree
      down, and no unit restart-loops afterwards (`journalctl --user -u 'lerd-*'`)
- [ ] Remove the isolated one with the drop-database option **off**, re-add the
      branch, and confirm the preserved schema is offered for reuse
- [ ] Remove it again with drop-database **on**, schema is gone
- [ ] `lerd db:isolate --source main` clones the parent's schema into
      `<parent_db>_<branch>`, repoints the worktree's env key and writes
      `db_isolated: true` to `.lerd.local.yaml`, **200**
- [ ] A bare `lerd db:isolate` takes its documented default and starts the
      schema **empty**, so a framework that keeps sessions or cache in the
      database answers 500 until something populates it. That is the contract,
      not a fault: the check is that the empty schema exists and `db:share`
      recovers, not that the site keeps serving
- [ ] `lerd db:isolate --source <branch>` clones from another isolated worktree
- [ ] `lerd db:share` drops the isolated schema and puts the worktree back on
      the parent's, **200**
- [ ] `lerd service port mysql <port>` rewrites the worktrees' env as well as the
      parent's, and a worktree sharing the parent's database stays on it, **200
      on both**
- [ ] Paths listed under `worktree_include` are copied into a fresh worktree,
      and one the worktree already carries is left as git checked it out
- [ ] A gitignored `mise.toml` listed under `worktree_include` reaches every new
      worktree, and the parent's `git status` stays clean
- [ ] On a SQLite project a new worktree gets its own copy of the database file,
      from the wrapper and from bare git alike, `lerd worktree add` skips the
      database prompt, and a write in the worktree leaves the parent's file
      alone, **200 on both**
- [ ] Over MCP, `worktree` `add` returns `ready: true` with assets built, the
      database wired and the definition's setup commands run, **200 on the new
      worktree**
- [ ] With the definition declaring `worktree.migrations`, an add with no
      database choice shares on an identical set, clones and migrates when the
      branch adds migrations, starts empty when it is behind, and prints its
      `Database:` reason, **200** each time
- [ ] **Parent site still → 200 after all worktree churn**
- [ ] Switching the main checkout to a branch whose composer.json requires a
      newer installed PHP moves the site onto it before composer install runs,
      prints `PHP switched to <version> for this branch`, **200**
- [ ] With nvm as the Node manager, a worktree's `npm ci` and `npm run build`
      run through the manager: `lerd worktree setup` reports no failure, the
      worktree's `node_modules` is freshly installed and its Vite manifest built
- [ ] `lerd worktree setup` on a plain git worktree returns only once the
      watcher's `npm ci` for it is done, also where `/home` is a symlink
- [ ] With `env_overrides` in `.lerd.yaml`, `lerd env` writes a `{{domain}}`
      value into the main checkout's `.env` resolved for the parent and leaves
      a value naming `{{branch}}` out, while a new worktree still gets both
      resolved for its own domain and keeps an `APP_URL` from the map through `lerd env`
      run inside it; `lerd unsecure` then moves a `{{scheme}}` value in the main
      checkout and the worktree's map-given `APP_URL` to `http` at once, with no wait
      for the watcher, and a connection key lerd writes for the
      database, set by the map, is skipped in the main checkout with a line naming it,
      and a URL the worktree's own `.env.lerd_override` pins survives `lerd secure`
      and `lerd unsecure`, and an empty `APP_KEY` the map declares leaves the main checkout's working key in place
- [ ] With a site at `<name>.test` and another at `admin.<name>.test`, removing a
      worktree of the first and then unlinking it leaves the second site's worktree
      vhost in place, still serving its own branch
- [ ] A worktree's `.lerd.local.yaml` that lerd emptied to `{}` is written back as
      plain YAML on the next change, not in braces
- [ ] A plain `git worktree add` is named by its branch in the watcher log from
      the first `Worktree added` line, never `detached-0000000`
- [ ] On a site whose database name is 13 characters or longer, `lerd db:isolate`
      in a worktree with a long branch creates a schema of at most 63 characters
- [ ] Two branches whose names are cut to the same slug, long ones that differ
      only at the end, each serve their own checkout on their own subdomain and
      isolated schema
- [ ] Removing the second of them over MCP with `keep_db: false` leaves the first
      one's checkout and schema
- [ ] Linux: `lerd db:isolate` then `lerd db:share` three times in a row on a
      worktree with Vite running, every command succeeds and Vite is still active

---

## Phase 8 — site lifecycle and sharing

- [ ] `lerd pause demo` swaps in the landing page and stops workers; the landing
      page itself answers **200**
- [ ] `lerd unpause demo` restores the vhost and restarts workers, **200**
      (Resume on the landing page does the same and reloads into the site)
- [ ] `lerd restart demo`, **200**
- [ ] `lerd domain add foo` on a linked site, **200 on foo.test**
- [ ] `lerd unlink` stops serving it (connection refused or 404, not a stale 200)
- [ ] `lerd park ~/Projects` picks up existing projects and a newly created one
- [ ] `lerd unpark ~/Projects` unlinks them
- [ ] `lerd unlink` a site inside a parked directory, then `lerd link` it again:
      it is back in `lerd sites` and the dashboard, **200**
- [ ] Groups: `lerd group add demo admin` serves the secondary at
      `admin.demo.test` → **200**; `lerd group db share` then `separate` both
      work; `lerd group list`; `lerd group remove` restores a standalone domain
- [ ] Workspaces: `lerd workspace add`, `assign`, `move`, `rename`, `list`, `rm`
      and the dashboard grouping reflects each one
- [ ] `lerd lan:share` prints a URL and QR; from a second machine or the host,
      **`curl http://<lan-ip>:<port>` → 200** with assets loading (URL rewriting)
- [ ] `lerd lan:unshare` releases the port
- [ ] On a LAN share of a secured Inertia site with Ziggy, clicking a link and
      posting a form both work over plain http: no `ERR_SSL_PROTOCOL_ERROR`, no
      419
- [ ] `lerd lan:expose` / `lan:status` / `lan:services on|off` / `lan:unexpose`
- [ ] `lerd remote-setup` pairs a device, and `lerd remote-control full-access
      on|off|status` gates host actions
- [ ] `lerd domain add` and `remove` on a site that already carries the TLD:
      the name is not doubled, and each domain serves **200**
- [ ] A domain declared in the project's `.lerd.yaml` is registered once, with
      the TLD applied once
- [ ] `lerd share:tool`, `share:domain` and `share:token` record the tunnel
      settings, and `lerd share` then uses them without asking again
- [ ] `lerd share` with one tunnel tool: the public URL answers **200**, then
      stop it. Cover a signup-free one (`--serveo` or `--pinggy`) at minimum
- [ ] `lerd stripe:config` stores the keys and `lerd stripe:listen` **starts**
      the listener (it once stopped one instead), then stops it
- [ ] `lerd stripe:listen --thin-events` on a running listener switches it to
      thin events only, adding `--thin-path` forwards both kinds on two routes,
      the same route for both is refused, and `--thin-events ""` puts it back
- [ ] `lerd nginx` opens the site's override, a location-scope block survives a
      `lerd restart`, and `lerd nginx reset` puts it back, **200** after each
- [ ] A broken directive saved through `lerd nginx edit` is rolled back and the
      error names the directive and line, not only an exit status
- [ ] A re-link re-detects the framework and keeps everything only the registry
      knew: approved host commands, the pinned dev-server and worker ports, the
      LAN and public share ports, the group, the idle bookkeeping, the per
      machine `APP_URL` override and the paused state
- [ ] `lerd import` pulls a project in from another local environment
- [ ] Custom container path: a non-PHP project with `Containerfile.lerd` plus
      `container: {port: N}` links, `lerd rebuild` works, **200**
- [ ] With a `build_context` in a directory of its own, an edit to a file the
      image copies reaches the page after `lerd link`, and an edit to a file
      `.containerignore` lists leaves the running container alone
- [ ] A failed build of a custom container leaves the previous image serving and
      shows as a failed build in `lerd sites`, until a build succeeds
- [ ] With `trust_ca: true` and a re-link a custom container on a Debian, an Alpine and a Fedora
      image reaches another secured site and a public one over HTTPS (skipped on a
      `.localhost` install, which has no HTTPS)
- [ ] `lerd unlink --delete-files` with no terminal and no `--yes` refuses, and
      the site stays linked with its folder on disk
- [ ] `lerd unlink --delete-files --yes` on a parked site deletes its folder and
      drops it from `lerd sites`
- [ ] `lerd unlink --delete-files --yes` on a site holding a parked directory
      refuses before unlinking, and the site still answers **200**
- [ ] `lerd unlink --delete-files --yes` on a site holding another linked site
      refuses, naming the inner site, and leaves both folders in place
- [ ] On a public `lerd share` of a site that keeps its files in RustFS, a
      bucket file linked from a page points at the tunnel and loads from it
- [ ] `lerd start` with nginx already running rewrites nginx.conf without
      replacing the file, and `nginx -s reload` in lerd-nginx still succeeds;
      on a Mac, by hand, a lerd-nginx that already lost nginx.conf (rename a
      copy over it) is restarted by the next `lerd link` and serves **200**
- [ ] A hand-written `.lerd.local.yaml` in a project inside a repository's
      subfolder, or in a worktree checkout, stays out of `git status` once linked
- [ ] A custom container whose app answers plain HTTP, linked with `ssl: true`
      under `container:`: `lerd link` shows `(app serves HTTPS)`, the site answers
      502 and `lerd site:doctor` names `container.ssl` rather than the app;
      without it the site answers **200** again
- [ ] `lerd init --fresh` on a custom container with its own `containerfile` and
      `build_context`, every answer left at its default, keeps both in
      `.lerd.yaml` and the site still serves
- [ ] With `lerd lan:expose` on, a dashboard claim issued on `127.0.0.1:7073`
      and redeemed on `lerd.localhost` redirects to the requested page on
      `http://lerd.localhost`
- [ ] Pausing a site from the dashboard closes the public share of its worktree,
      and resuming opens it again on the same port
- [ ] A domain holding a shell character, such as `x$y`, is refused by `lerd
      domain add` and by `lerd link` when `.lerd.yaml` declares it, and neither
      registers it
- [ ] A folder called `vm odd (copy)` links as `vm-odd-copy`, **200**
- [ ] A domain holding a shell command, left in `sites.yaml` by a lerd older than
      that refusal, is not run by a framework command naming `{{domain}}`
- [ ] `lerd nginx:ports 18080 18443` moves nginx at once, a secured site answers
      **200** on 18443 and its plain HTTP address redirects there, a port another
      program holds is refused with nothing changed, the site's `APP_URL` names
      the new port and its PHP container reaches the site there, the dashboard
      answers on `http://lerd.localhost:18080` and opens sites on 18443, and
      `lerd nginx:ports default` brings 80 and 443 and the old `APP_URL` back
- [ ] The dashboard refuses a LAN share of a branch that has no worktree, and
      records no port for it
- [ ] While exposed, nginx answers over IPv4 on both `127.0.0.1` and the LAN
      address, not only over IPv6
- [ ] `lerd start` starts its units one at a time: no more than two lerd units
      finish starting inside any 150 ms window in `journalctl --user`
- [ ] After the disk under podman's image store filled up and got its space back,
      `lerd rebuild` says a disk write had failed, retries once and builds the image
- [ ] Ctrl+C partway through `lerd park` on a new directory leaves it unparked
      and unlinks the sites it had linked; the watcher links nothing from it after
- [ ] `lerd composer` in a custom container with PHP reads the login in the global
      `auth.json`; `lerd link` and `lerd install` bring a missing Composer home
      mount back into the running container and leave its workers running, with
      autostart off too, and `lerd rebuild` drops it for an image without PHP and
      adds it again for one with it; a `COMPOSER_HOME` set in one shell only stays
      mounted, and a missing image built by `lerd install` or `lerd start` gets it
- [ ] `lerd rebuild` leaves a paused custom container off the boot target and
      `lerd unpause` puts it back; one whose Composer home was deleted comes up on
      `lerd restart`, and an image with a `USER` of its own gets no Composer home

---

## Phase 9 — a second framework

Framework-agnosticism is a design law, so one framework proves nothing. Scaffold
a second one from a different family:

```bash
lerd new shop --framework=symfony     # or wordpress / statamic / craft
cd shop && lerd setup --all --skip-open
```

- [ ] Detection picks the right framework definition
- [ ] A framework shipping one definition per major is matched on the right
      major's own rules: CodeIgniter 3 and 4 both link, each on the PHP range
      its definition declares, rather than one file claiming the name
- [ ] On a framework whose configuration is not a dotenv file (CakePHP,
      WordPress, Magento), the backup sits beside the file lerd edits and
      `lerd env:restore` puts the old values back into that file and keeps
      what changed since
- [ ] A Drupal scaffold offers the framework's own installer ticked in setup,
      it runs and installs the site, and the step is hidden once installed,
      **200**
- [ ] `lerd console` maps to that framework's console binary
- [ ] Its env wiring, workers, and doctor checks come from the store YAML
- [ ] **https → 200 on the second site.** A bare skeleton with no routes of its
      own answers 404 on `/` by design (Symfony serves its welcome page with
      that status), so either scaffold one route first or read the check as
      "the framework answered", not "200"
- [ ] `lerd framework list` shows both, `lerd framework prune` leaves both alone
- [ ] Both sites serve simultaneously, **200 on each**
- [ ] A package the project requires contributes its workers, commands, setup
      steps and doctor checks to whichever framework carries it, and a package
      scoped to one framework stays out of the other
- [ ] `lerd sail` maps a Sail-shaped project onto lerd's own containers
- [ ] `lerd wp` on WordPress and `lerd drush` on Drupal run the command rather
      than printing their own wrapper's source and exiting clean
- [ ] The dashboard's tinker shows a bare expression's value on WordPress and
      Drupal, and on WordPress a fatal comes back with its message instead of
      blank
- [ ] A Yii 3 app links on the Yii 3 definition, on the PHP its lock needs rather
      than the bottom of its `8.2 - 8.5` range, answers, and its tinker has
      `$container`
- [ ] A package that installs a binary globally puts it where the host can run
      it and reports which binaries it moved

NativePHP is supported end to end, and both halves need a look:

- [ ] A NativePHP desktop project links, `lerd setup --all` completes, and its
      workers and commands come from the package layer rather than the framework
- [ ] The mobile half builds and its commands are offered on Laravel only
- [ ] `lerd site:doctor` runs the package's own checks and names what is missing
- [ ] A framework definition's `nginx.fastcgi_params` reach PHP as server variables, `{{root}}` expanded to the site's path, and an entry carrying `$` is dropped with a warning instead of breaking nginx
- [ ] `laravel --version` answers with the pinned Laravel CLI, `laravel new`
      creates an app with lerd's PHP, and it never offers to update itself

---

## Phase 10 — surfaces

Dashboard (drive it in a browser, not with curl):

- [ ] `lerd dashboard` opens `http://127.0.0.1:7073`
- [ ] Sites, services, workers, worktrees all render with live status
- [ ] Creating a site, adding a worktree, and toggling HTTPS from the UI all work
      and the modal streams progress
- [ ] No empty cards or placeholder widgets anywhere
- [ ] A fresh install with no sites opens on the Get started with Lerd card in
      the first slot, the grid still six cards; its steps tick themselves off,
      the progress agrees across the browser and the app, and finishing or
      dismissing it gives the slot back to the Lerd card. An install already in
      use never sees it
- [ ] A site whose folder is not a git repository shows Initialize git where the
      worktree tabs would be, clicking it runs `git init` and the tabs appear;
      a site inside a bigger repository gets no button
- [ ] With the window unfocused but visible, the pings and pulses stop and CPU
      settles; focusing it brings them back
- [ ] Worker button labels stay on one line, the header's corner is rounded
      where it meets the content, and a rail launcher's hover is square
- [ ] The status sits in the header as a pill and turns red naming what is down
      when `lerd-nginx` stops, and a worktree tab with uncommitted work shows
      `*`, with the hover naming the counts
- [ ] The dashboard Sites card follows the Sites tab's sort, Services ranks by
      sites wired below any with an update, Workers puts the busiest group first
- [ ] `lerd dashboard` and the tray's Open Dashboard open one chromeless app
      window on Linux, and a second call focuses it rather than opening another
- [ ] With every preset installed, at a 560px high window the rail scrolls its
      launchers and settings stay on screen
- [ ] The System tab's LAN and remote-access toggles match the CLI state
- [ ] System > PHP carries Xdebug, its mode and the version's action menu on
      every version's row, not above the tabs; both dropdowns open in full
      over the list, and at phone width the buttons wrap under the version
- [ ] A command pinned to a site's control row runs from there, survives a
      reload, and unpins again
- [ ] The shell button opens the terminal the desktop is configured to use, not
      whatever happens to be on PATH, on both platforms
- [ ] Selecting a service that is not a database engine requests neither its
      databases nor its snapshots, and logs no 404
- [ ] The service Env tab matches the current card style and its copy button
      behaves like every other one
- [ ] At phone width the back bar names the site rather than the rest of the
      route
- [ ] After every UI action, **the affected site still → 200**

Themes:

- [ ] The System page's AI assistants switch registers lerd with every supported
      client the way `lerd mcp:enable-global` does, and switching it off
      removes it again
- [ ] With the keyboard alone: Skip to content is the first Tab stop, a dialog
      takes focus, keeps Tab inside, closes on Escape and hands focus back, and
      toggles announce their state
- [ ] The installed app window's title reads Lerd once, while a browser tab
      reads `Dashboard · Lerd`, and `Mailpit · Lerd` once Mailpit, or any
      other service dashboard, the docs or the profiler, is opened over it; a
      docs page reads `Site Management · Documentation · Lerd` and follows
      each page you move to
- [ ] Stopping a service logs one stop in the activity feed, and its Logs tab
      says it is not running instead of reconnecting, picking up once it starts
- [ ] Each of the twelve themes applies, and its accent reads correctly as link
      text on both the light and the dark tone
- [ ] The choice lives in the config, not in browser storage: it survives a hard
      reload, follows you to another browser, and reaches a second open
      dashboard the moment it changes
- [ ] The installed app's own chrome takes the theme too
- [ ] The Theme card's share line opens a prefilled post on X, Bluesky or
      Reddit, about the theme and carrying no list of local sites
- [ ] An install that never chose a theme gets a banner suggesting the
      desktop's; either button writes the answer to the config and it does not
      come back, and it stacks with the notifications banner rather than over it
- [ ] The Lerd card and System, Lerd show a dev or beta build as its tag with a
      badge, and a dev badge copies its commit on click
- [ ] On Omarchy the picker offers the desktop's theme by name and follows an
      `omarchy-theme-set` switch live; on KDE (bazzite) and GNOME (silverblue)
      the desktop entry follows the accent live, brown and Yaru tones included
- [ ] Every embedded dashboard (Mailpit, Meilisearch, pgAdmin, phpMyAdmin, Mongo
      Express, RabbitMQ, Kafbat, RedisInsight, the profiler) wears the theme's
      accent inside the frame and flips with the dashboard's mode

- [ ] Switching services from the rail in a dark theme shows no white flash and
      no light fringe on the frame's corner
- [ ] With the dashboard in another language than the browser, Adminer,
      phpMyAdmin and pgAdmin open in the dashboard's language
- [ ] On Omarchy a light desktop theme paints the dashboard's light mode in its
      tones, and a theme carrying a `lerd.yaml` overrides them
- [ ] On Plasma (bazzite) the rail and headers lift to the focused header
      colour while the window has focus and drop back when it loses it

TUI:

- [ ] `lerd tui` opens on the dashboard beside a sidebar: Dashboard, Databases,
      PHP & Node, Settings, then SITES and SERVICES with running/total counts,
      and dns, nginx and the watcher at its foot with their state
- [ ] Sites are grouped by workspace, and a folded workspace still shows a
      crashed worker as ✖ with its count
- [ ] Stopping the watcher puts "The watcher is stopped" under NEEDS ATTENTION;
      `tab` then `r` runs `lerd start` and the dashboard returns to "Everything
      is running"
- [ ] A crashed worker shows as a card and on its site row; `r` restarts it and
      `H` heals every crashed worker
- [ ] Opening a site shows its URL, PHP and Node versions and https/lan flags
      over the Overview, Logs, Env, Debug and Doctor tabs; `1`–`5` switch tabs
      and Logs tails live
- [ ] The Overview's reversible controls work: keep awake, the php-fpm and
      FrankenPHP runtime, Horizon reload, the Stripe listener, open in editor or
      folder, new worktree; suggested services are listed read-only
- [ ] Databases lists each engine's databases with the `_testing` twin folded
      into its row, creates and exports one; Services pins and adds presets; PHP
      & Node sets the defaults and toggles Xdebug; Settings flips what the CLI can
- [ ] `ctrl+p` lists pages, sites, worktrees, services, their actions and the
      settings; words match in any order (`logs demo`), `enter` runs the entry,
      and "Run a lerd command…" hands over to the `:` prompt
- [ ] Destructive actions are **absent** from the keys and from `ctrl+p`:
      nothing removes, drops, unlinks, restores, uninstalls, purges or resets
      (scope guard)
- [ ] Below 96 columns the sidebar folds away, and `tab` or `\` opens it over
      the main area while `tab` or `esc` closes it again; below 60×12 only
      "terminal too small" is drawn
- [ ] Colours come from the terminal's own palette: a light and a dark profile
      (and an Omarchy theme switch) each read cleanly, with no fixed background
- [ ] Dialogs and toasts draw over the dimmed screen; the debug window's Logs,
      Exceptions and Messages lenses fill from a request; a slow route shows its
      hottest SPX function in the timing panel
- [ ] Shell drop-in works, and a service with a web dashboard is marked and
      opens it

Tray:

- [ ] `lerd tray` appears in the system tray, menu actions work
- [ ] `lerd tray icon high-contrast` changes the running icon
- [ ] On macOS the default tray icon stays visible on a light and a dark menu bar,
      and switching to high-contrast and back applies without restarting the tray
- [ ] The tray can be turned off, and everything else keeps working with no
      tray unit running and nothing reporting it as broken
- [ ] With the tray off, `systemctl --user enable lerd-tray` then `lerd start`
      disarms the unit and says so

Other surfaces:

- [ ] `lerd logs -f` for the site, `nginx`, a service, and a PHP version
- [ ] Every worker toggle's second segment opens the Logs tab with that worker
      already selected, the address reads `sites/<domain>/logs/<source>` and
      survives a reload, and a site with no Logs tab keeps the plain toggle
- [ ] The app logs tab refreshes on its own while it is the selected source,
      keeps the reader's scroll position, and stops polling for a site the idle
      engine has suspended
- [ ] The tinker editor highlights PHP the way the editor does everywhere else
- [ ] `lerd dump on`, a `dump()` in a request shows in dashboard, TUI and
      `lerd dump tail`; `dump clear`; `dump off` restores containers
- [ ] A worker whose dump bridge never loaded costs the dump, not the request:
      the site answers **200** instead of a 500 from an invalid callback
- [ ] With spatie/ray required, `ray($x)` lands in the Dumps lens labelled ray,
      with no Ray app running
- [ ] A `Log::warning()` in a request shows in the App log lens with its level
      and channel, and `dumps_recent` over MCP returns it as kind `log`
- [ ] With sentry/sentry and no DSN, `report(new Exception)` shows in Exceptions
      at the throw line, and an Inspector-reported fault lands there too
- [ ] A Laravel notification on a non-mail channel shows in Messages and raises
      a desktop notification even with the dashboard focused, and a background
      dashboard tab does not silence it
- [ ] A test suite with an N+1 raises one grouped notification, and leaves the
      Debug buffer alone until Show test runs is ticked
- [ ] `lerd streaming enable`, mark a workspace private, `lerd streaming on`:
      its sites vanish from every card, widget, the palette and the TUI on every
      open dashboard, `off` brings them back, **200 on a hidden site throughout**
- [ ] On Omarchy with streaming enabled, a screen share turns it on and ending
      the share turns it off
- [ ] `lerd profile on`, load a page, `lerd profile open` shows a flame graph;
      `lerd profile run` on a CLI command; `profile clear`; `profile off`
- [ ] `lerd notify on|target|status|off`, a notification actually arrives
- [ ] `lerd shell` drops into the container with the lerd zsh + starship, and no
      host shell config is bind-mounted
- [ ] `lerd mcp:inject`, an assistant can call the MCP tools; `lerd mcp:eject`
- [ ] `lerd mcp:enable-global` / `mcp:disable-global`
- [ ] The MCP config lands for OpenCode as well as the other assistants
- [ ] Over MCP: a worker's tunable values come off its framework definition, an
      action that would download names the image and its size instead of
      fetching, and `project_new` scaffolds the major it was asked for
- [ ] `lerd man` browses docs in the terminal
- [ ] `lerd completion bash|zsh|fish` produces working completion
- [ ] `lerd path:disable` takes lerd's shims off PATH and `path:enable` puts
      them back, with `lerd shims` reporting the same state either way
- [ ] After an upgrade, a shim on PATH (`php`, `composer`, `node`, `npm`,
      `npx`, and the ones behind `mysql` and `psql`) runs the command it was
      given instead of reapplying the whole environment first, and the next
      command typed by hand does the reapply
- [ ] A build from a checkout reports its version with a single `v` in the
      banner and in the dashboard footer
- [ ] `lerd open demo` opens the browser
- [ ] Node: `node:install`, `node:use`, `isolate:node`, `lerd npm run build`
- [ ] `lerd link` and `isolate:node` fetch the site's Node for the PHP
      container, so `lerd composer exec -- node --version` matches the host's major,
      and while that build is missing `lerd php` says it runs the image's Node
- [ ] The Node version a project pins in `mise.toml`, `.mise.toml` or
      `.tool-versions` is the one `lerd which`, `lerd npm` and the link use,
      `.nvmrc` and `.node-version` still win over them, and a site pinning none
      keeps its version across the upgrade
- [ ] `lerd node:manage` installs the shims and a default, `node:manager` shows
      and switches the manager, `node:unmanage` and `node:uninstall` undo it
- [ ] `lerd node:manager mise` carries every installed major across and drops
      lerd's fnm, and `lerd status` and the dashboard stop listing fnm
      and offering it
- [ ] `lerd npx` and `lerd cpx` both run through the project's own versions
- [ ] `lerd pest:browser` runs headed, and the headless Playwright binary is
      shimmed so a plain run works too
- [ ] `lerd code` and `lerd test` reach the project's editor and test runner
- [ ] `lerd js:runtime bun`, `lerd php:bun install`, a bun build runs, **200**
- [ ] Runtime: `lerd runtime frankenphp` → **200**, `--worker` → **200**,
      `lerd octane:reload on`, then `lerd runtime fpm` → **200**

- [ ] Stopping a service logs one "stopped" in the activity feed, not two
- [ ] A stopped service's Logs tab says it is not running instead of retrying a
      stream; a stopped worker still shows its journal
- [ ] A site's suggested services sit faded with a dashed border and come back
      to full on hover, while their + and × stay fully visible
- [ ] With debug capture on, a PHP response carries `X-Lerd-Rid`, its captured
      events carry that id, and its row in Recent requests carries it with a
      clean path; with capture off the path stays clean (no `-|` glued on)
- [ ] With the profiler on, a request answers **200** and its SPX capture
      carries `lerd-rid:<id>`; a request whose SPX cookie names the wrong key,
      and one sending SPX cookies while the profiler is off, answer **200**, and
      the FPM log shows no segfault
- [ ] Restarting lerd-ui keeps a request's debug events (`dumps-buffer.json`,
      mode 600), and removing its route from history drops those events and its
      SPX capture
- [ ] A service stopped or started with `systemctl --user` outside lerd changes
      on the open dashboard within a few seconds, not after a minute
- [ ] Left open and idle for a minute, the dashboard does not refresh itself
      every second and `lerd-ui` stays near idle in `top`
- [ ] The app's dock or launcher badge shows the bell's unread count in full,
      past 9, and clears once they are read, also in a second open window; Mailpit
      opened inside the dashboard neither changes it nor raises popups of its own,
      and clicking a desktop notification marks it read in the bell
- [ ] On a FrankenPHP site, adding a domain, toggling a page plugin and changing
      its PHP version each keep it proxying to its own container, **200**
- [ ] With idle-suspend on, a pinned site's cup on the dashboard, the Sites list
      and a service's sites dropdown is green like the one on its page, gray once
      the site is paused, and hovering it shows the "Pinned, never
      idle-suspended" tooltip; with services sleeping too, a service's cup and
      moon show their tooltip the same way, the cup naming the sites keeping it
      awake
- [ ] The site wizard's Create a project step and `lerd new` on a terminal list
      the frameworks alphabetically by name, and both open on Laravel
- [ ] In `lerd tui` a service installed from a preset, phpMyAdmin or a second
      MySQL version, carries no `custom` tag while one added with
      `lerd service add` does
- [ ] The Resources card's memory bar is split by kind, services, sites and
      lerd, and under it the card lists those kinds with their count, memory
      and CPU instead of individual containers; clicking a kind opens the full
      list filtered to it, Show all opens every row heaviest first, the CPU
      column header there ranks by CPU, and a row opens its page and closes
      the list
- [ ] With no dashboard open for a few minutes, `/api/stats/history` still
      has a point for each of those minutes, the rows tagged as `/api/stats`
      tags them (every container on Linux, the host-side processes and the
      machine on macOS), `?range=7d` comes back as no more than 120 points, and lerd-ui
      idles no busier than it did before
- [ ] Show all draws a chart above its list for 15m, 1h, 24h or 7d, memory
      or CPU, stacked by the card's kinds and colours with the time lerd was
      stopped left as a gap; hovering shows each kind's total, clicking pins
      that moment so the list shows what ran then, × goes back to now, and the
      history is fetched only as the dialog opens or the range changes;
      switching the chart to CPU or Memory sorts the list by it, and a
      column header still sorts it by hand until the next switch
- [ ] `node` run from a dependency's folder under `node_modules` gets the
      site's Node, not one from the dependency's own `engines.node`
- [ ] System > PHP's header **Check for updates** reads every version past the
      cache on both runtimes; a native version shows **Update build** only once
      a newer build is published
- [ ] With DNS, nginx and the watcher running and a newer lerd release out,
      the dashboard's System health pill stays Healthy, not Attention
- [ ] With more than 50 notifications recorded, the bell lists them all, up to
      200, and its unread count goes past 50
- [ ] The dashboard Sites card shows the sidebar's workspace headers, order,
      nested group secondaries and collapse state, with empty workspaces left off
- [ ] Show all filtered to Sites groups its rows under each site with that
      site's memory and CPU total, sites ranked by the sorted column and the
      shared PHP runtimes in a Shared group last, each worker named by the
      worker under its site, with a note that a site's total leaves out its
      share of services; a pinned moment groups the same
      way, and All and the other filters stay one flat list
- [ ] On macOS, by hand, in the desktop app: the Profiler, full-screen Debug
      and Tinker and a maximised plugin page start below the title strip with
      their headers whole, and in a browser tab they still reach the top edge
- [ ] With PHP, Node.js and tool updates waiting, the dashboard's System health
      card counts each in its own section's header, not the card header, each
      pill opens that kind's **Update all** dialog, and the Node.js section
      shows even when no site runs on Node

---

## Phase 11 — diagnostics and housekeeping

- [ ] `lerd doctor` clean; `lerd doctor --json` well-formed with fix tiers
- [ ] Break something on purpose (stop `lerd-nginx`) and confirm doctor names
      it and hints `lerd start`. It offers no auto fix for this one on purpose:
      starting nginx means `lerd start`, which reconfigures the resolver under
      sudo, and the auto tier never does that. Run the hint, **https → 200
      afterwards**
- [ ] `lerd doctor --fix --dry-run` previews the fixes it does offer, and
      `--fix --yes` applies them, still confirming the ones classified heavy
- [ ] `lerd doctor` reports the machine only, and a site's findings come from
      `lerd site:doctor`
- [ ] Drop a site's database, then let `lerd site:doctor --fix` create it from
      the finding itself, **https → 200** afterwards
- [ ] The doctor reports whether containers can resolve an internet name, and
      says so honestly with the network down
- [ ] Put a host `php` ahead of lerd's shim in the shell rc: doctor names what
      leads, and stays quiet on a machine that chose its own with
      `lerd path:disable`
- [ ] Put an nvm or fnm `node` ahead of lerd's shim: doctor names it with the
      Node message
- [ ] A site pointed at a service's own domain is not reported as unwired, and
      the offered fix does not overwrite the hostname the browser and the app
      have to agree on
- [ ] A doctor fix clicked in the dashboard finds `lerd` under the daemon's own
      PATH and actually lands, rather than coming back as exit 127
- [ ] `lerd site:doctor --json` on both sites
- [ ] `lerd dns:repair` fixes a deliberately broken but enabled `.test` setup
- [ ] `lerd check` validates `.lerd.yaml`, and rejects a deliberately broken one
- [ ] `lerd cleanup --dry-run` then `lerd cleanup --yes` reclaims only what it
      listed, and no in-use image, database or volume is touched
- [ ] The interactive tier reaps a tagged image nothing holds, including the
      base a custom container's `Containerfile` pulled and then moved off, while
      the unattended tiers stay catalog-only
- [ ] Every installed quadlet's image counts as protected: a cleanup run while a
      site is stopped does not cost that site a rebuild
- [ ] What a run reports freed is measured against the image store on both
      sides and matches the `podman system df` Images delta, says image store
      rather than disk, and the preview says at least rather than about (on a
      compressed filesystem the disk gives back less, as the docs explain)
- [ ] The resources widget's disk figure is what lerd's images occupy whether or
      not any of it is reclaimable, and clicking it opens the breakdown heaviest
      first
- [ ] `lerd cleanup auto status|off|on`
- [ ] `lerd bug-report -o report.txt` anonymizes names by default and
      `--show-real-names` keeps them
- [ ] `lerd framework update` finishes in a couple of seconds rather than
      fourteen, and `--diff` shows the changes per definition before applying
- [ ] `sites.bkp` beside the registry holds the last ten versions, a save that
      changes nothing takes no slot, and `lerd sites:restore` lists them and
      puts one back with every site serving **200** afterwards
- [ ] `lerd tools:update` brings Composer, the Node manager and the Laravel CLI to the current pins
- [ ] `lerd env:check`, `lerd env:override`, `lerd env:restore` round trip,
      and the override file stays out of git without an edit to `.gitignore`;
      an `APP_URL` it pins keeps its value through `lerd unsecure` and `lerd secure`
- [ ] `lerd auth ssh` loads a key and `lerd composer` reaches a private repo
- [ ] With no `~/.config/composer` and a global `auth.json` in `~/.composer`,
      `lerd composer` reads it, the way composer itself would
- [ ] `lerd autostart on|status|off`, and with autostart **off** no worker is
      armed for boot
- [ ] `lerd stop` then `lerd start`: everything comes back, **200 on both sites**
- [ ] Reboot the guest: with autostart enabled everything comes back on login,
      **200 on both sites without any manual command**
- [ ] Linux, fedora guest: a boot where the NIC comes up late leaves the
      container network with no route out, and `lerd start` rebuilds it. Rig it
      with a oneshot system unit that adds a link-down `docker0` bridge at
      172.17.0.1/16 before NetworkManager, turn off the NIC connection's
      autoconnect, and bring it up from a system timer 90s after boot. After
      the reboot doctor fails `container network route` and `internet DNS from
      containers`; one `lerd start` prints "Rebuilt the container network" and
      doctor is clean, **composer resolves packagist inside the container**.
      Remove the rig and restore autoconnect afterwards
- [ ] `lerd quit` stops everything including `lerd-dns`, UI, watcher and tray


- [ ] With a site's stripe listener asleep under idle-suspend, `lerd cleanup`
      does not offer `docker.io/stripe/stripe-cli` for removal
- [ ] After the reboot a site's `env_provider` values are served again once
      `lerd start` has run, though tmpfs came back empty
- [ ] `lerd status` lists podman by name and version only, and its card under
      System > Tools shows the version with no pill, hint or update button
- [ ] The resources card's disk button and its broom reclaimable button open
      one Disk dialog with two tabs, lerd's images on the first and what a
      cleanup reclaims on the second with the Reclaim button, each button
      landing on its own tab, and after a reclaim the dialog stays open on
      what is left
- [ ] `lerd machine auto-stop on` is refused on Linux, saying there is no VM
      to stop, and leaves the setting off
- [ ] The MCP `runtime` tool's `updates` reports nginx, each PHP version
      and the host tools, and `update` with `target: tools` brings the tools
      to their pins
- [ ] The dashboard opened through a reverse proxy on a hostname of your own
      updates live once `ui.trusted_origins` lists its address, any other
      hostname stays refused, and `lerd doctor` names an entry it cannot use

---

## Phase 12 — upgrade and rollback (lane B)

Restore `n-minus-1-with-site`. This lane's whole point is that an existing
install with real sites survives the jump.

- [ ] `lerd --version` reports N-1 and the site answers **200 before upgrading**
- [ ] `lerd status` shows the update notice
- [ ] `lerd whatsnew` lists the changes between N-1 and the RC
- [ ] `lerd update` upgrades after confirmation, without needing a reinstall
- [ ] Config, sites, services and databases all survive untouched
- [ ] **https → 200 immediately after the upgrade, before any manual repair**
- [ ] Any migration the release needs runs automatically or is clearly announced
- [ ] Once the update lands it reports what changed, without being asked
- [ ] No step is drawn as failed for a built-in service that was simply not
      running
- [ ] `lerd doctor` clean post-upgrade
- [ ] `lerd update --rollback` reverts to N-1, **https → 200**
- [ ] `lerd update` again returns to the RC, **https → 200**
- [ ] `lerd update --beta` on a guest tracking pre-releases picks the RC
- [ ] An install already running a beta is offered the next beta rather than
      going quiet until the stable release overtakes it, and the stable release
      of that cycle outranks the betas it supersedes
- [ ] `lerd update:beta on` and `off` set `update.beta`, the bare command
      reports where the install sits and the command that changes it, and the
      dashboard's Beta updates card on the Lerd page agrees with it
- [ ] An N-1 install with no `node.manager` set stays on fnm after the upgrade,
      still offers it in the dashboard, and `lerd tools:update` still updates it
- [ ] A service installed on N-1 whose preset has since gained a dashboard shows
      it by the next watcher sweep, without a reinstall
- [ ] A build that is itself a beta follows the beta line whatever the flag says
- [ ] One `lerd update` writes each AI skill file once and bounces each daemon
      once, and with autostart off it leaves a stopped daemon stopped while
      still restarting one that was running
- [ ] On a packaged guest (apt/dnf/brew), `lerd update` **defers** to the package
      manager with the right command instead of self-replacing

Repeat the upgrade leg on the packaging lanes:

- [ ] dnf: `sudo dnf upgrade` on a COPR guest, **200 after**
- [ ] brew: `brew upgrade lerd` on `fedora43-2-clone`, **200 after**
- [ ] The upgrade prints no "port already in use" warning for ports lerd itself
      holds (on macOS, the launchd port-forward jobs on 80/443)
- [ ] The release `lerd update` moved to carries its update marker
- [ ] At a terminal the update shows the full-screen progress, asks nothing
      once it runs and ends on "Lerd is updated to" the new version
- [ ] `lerd update:beta` refuses a value other than `on` or `off` and leaves the
      setting as it was

---

## Phase 13 — uninstall

Run last on each guest, because it is destructive.

- [ ] `lerd uninstall` prompts, then stops every container and unit
- [ ] The sudoers rule and the mkcert CA are removed from the system
- [ ] `/etc/sysctl.d/99-lerd-ports.conf` is gone, and on a dracut host whose
      initramfs still carries it the run prints `sudo dracut -f`
- [ ] On Omarchy `lerd uninstall` takes Lerd Glance off the bar
- [ ] On a host without systemd-resolved (omarchy) no DNS step is drawn failed
- [ ] `~/.local/bin/lerd` is gone on a script install; on a packaged install the
      binary **stays** and the matching `apt remove` / `dnf remove` /
      `brew uninstall` command is printed
- [ ] No `lerd-*` units, containers, or networks remain (`podman ps -a`,
      `systemctl --user list-units 'lerd-*'`)
- [ ] `.test` no longer resolves, and the system resolver is back to its
      pre-lerd state (nothing broken, general DNS still works)
- [ ] Project directories, `.env` files and databases on disk are untouched
- [ ] Answering **keep my data** actually keeps it: the data directory still
      holds the databases and volumes it did before, and the run says so only
      when it is true
- [ ] A service that ignores SIGTERM is stopped properly rather than reported
      stopped early, and no unit is left `failed` behind the uninstall
- [ ] `lerd uninstall --force` skips prompts on a second guest
- [ ] Reinstall on top of the uninstalled machine and **https → 200** again on a
      re-linked existing project, with its data intact
- [ ] On macOS, by hand: after `lerd uninstall`, a reinstall prints no
      `lerd-supervisor` WARN, nginx, lerd-dns and under the native runtime the
      PHP pools the sites use come up, and no
      `~/.local/share/lerd/runner/*.disabled` marker is left behind
- [ ] On macOS, by hand: `lerd install` with no desktop app asks to install it,
      a yes installs the signed app and switches notifications to native, a no
      is not asked again, and the one-line installer's own question is not
      repeated by the `lerd install` it runs
- [ ] On macOS, by hand: `lerd uninstall` asks to remove the desktop app, quits
      it and deletes `Lerd.app`; its `~/Library/Application Support/Lerd` goes
      only with **remove my data**, and an app that will not quit is left in
      place with a note. No other `Lerd.app`, the launcher included, is touched
- [ ] On WSL, an uninstall that keeps data and the reinstall on top leave
      `lerd.exe` working from Windows again
- [ ] By hand on a release build: plain `lerd uninstall` in a terminal opens full
      screen, Enter through every page keeps the data and removes the images, the CA
      trust, the AI setup and the desktop app, the last page lists what
      goes and what stays, the password is asked once and the logo goes dark
- [ ] By hand on a guest that had no Podman: after `lerd install` added it, the
      uninstall offers mise and the system packages, both ticked, and removes
      them; with a container of your own Podman is not offered, and a mise that
      the shell activates or that holds more than Node is not ticked
- [ ] By hand on WSL with two distros: installing and uninstalling lerd in the one
      that did not set up Windows leaves `lerd.exe`, its commands, `.test` and the
      start at login as they were, and the uninstall says the Windows side was kept
- [ ] macOS, by hand: `lerd uninstall` offers the Podman VM and the Homebrew
      packages, the VM, Podman and container ticked only when this install put them there; with a
      container of your own in the VM the VM and Podman both stay and it says why
- [ ] By hand: after an uninstall that kept the data, `lerd install` in a terminal
      asks its questions again with the saved choices picked, Enter through them
      brings the same services back with their data, an unticked service stays away
      with its data left on disk, and new ports move the sites' URLs; stopping it
      halfway and running it again asks the same questions; on macOS the
      PHP, containers and memory pages show what was chosen before

---

---

## Phase 14 — PHP on the host (macOS only, by hand)

No guest in the matrix can reach this. The native runtime exists to remove a
boundary only macOS has, and on every other platform lerd reports the container
runtime whatever the config file says, deliberately, so a config arriving
through a synced home cannot point Linux vhosts at a listener that does not
exist. Run this on a Mac against a real site, or record the whole phase as
skipped rather than quietly passing it.

- [ ] A fresh `install.sh` asks the PHP runtime question after the DNS one;
      the default answer (Enter) ends the install on native (`lerd php:runtime`
      says so), answering no stays on containers, on an 8 GB Mac no also warns
      that the 2 GB VM will run short, an install piped with no terminal stays
      on containers, and a re-run does not ask
- [ ] `lerd php:runtime` reports the current runtime, and the dashboard's
      System, Runtime card agrees with it
- [ ] Switching to native rewrites each site's env for the addresses the new
      runtime can reach, regenerates the vhosts, drops the framework config
      caches and restarts the workers, and tears the old runtime down only once
      nginx is serving from the new one, **https → 200 across the switch**
- [ ] Sites reach their services over loopback and the published host ports,
      including a service the project never declared, and including a framework
      whose configuration is a PHP array with dotted keys
- [ ] `lerd db:use` onto an external server on 3306 writes `DB_PORT=3306`, not
      the port lerd's MySQL is published on
- [ ] A site and its worktree on `mariadb-10-11` with `DB_CONNECTION=mariadb`
      keep that service, driver and database name across a switch each way
- [ ] With a site pinned to 8.0 or 7.4, the switch refuses up front and names
      every site standing in the way
- [ ] A switch to native whose php-fpm cannot start (stop its launchd job from
      loading, for example) ends on container again, `lerd php:runtime` says
      container, and the error says it switched back
- [ ] `lerd php:ext` and `lerd php:pkg` refuse under this runtime, and
      `lerd shell` says there is no container to enter rather than starting one
- [ ] Xdebug, `dump()` and the profiler all still work, **200 with each**
- [ ] With nginx on the host, its `nginx.conf` says `worker_processes 4;`,
      `_native-upstreams.conf` says `keepalive 24;`, and right after a burst
      of requests to a site the Profiler view still loads, **200**
- [ ] With Xdebug on, switch native to container and back: the ini is rewritten
      each way, and `lerd php -v` inside the container shows no failed load of
      the native `xdebug.so`
- [ ] A site under Documents, Desktop or Downloads while Node is still on fnm
      gets a doctor finding explaining the repeated folder prompt and pointing
      at mise
- [ ] An untouched site's pool falls to zero workers
- [ ] `lerd status` lists the host builds and says whether each pool is
      accepting connections, hinting at `lerd start` when one is down, instead
      of failing every version with a rebuild hint that refuses here
- [ ] `lerd isolate` onto a version with a host build prints no note about an
      image, and the dashboard's PHP switch shows no warning; with no host build
      the note names the missing native build and how to fetch it, never
      `php:rebuild`
- [ ] `lerd doctor` walks the host builds: no build missing for a version that
      exists only as an image, no unbuildable for a prerelease, and a site
      pinning a version with no native build is still caught per site
- [ ] Version Info reports the builds that are serving rather than none
- [ ] Removing a version from the dashboard takes the launchd pool down and
      deletes the build, its extensions and the generated pool config, the
      version really leaves `lerd php:list`, and the confirmation names the
      binaries it deletes and the command that fetches them back
- [ ] The Debug lenses fill on the native runtime from the capture seams under
      the data directory
- [ ] The Resources card and the TUI give memory two bars, the native pools'
      and lerd's own against the Mac's first, then the containers' against the
      memory the Podman machine was given, and the VM bar fills as the
      containers use it
- [ ] With every service asleep the Resources card and the TUI still show the
      VM bar, empty, against the memory the machine was given
- [ ] A container's memory in the Resources card is what
      `podman stats --no-stream` reports for it in binary units, so podman's
      `915.5MB` reads 873 MB, and its limit matches the VM's `MemTotal`
- [ ] The Podman machine is a row in the Resources card whose memory matches
      `footprint -p <pid>` of the `com.apple.Virtualization.VirtualMachine`
      process holding the machine's disk, the host bar is lerd's processes plus
      that row, and the line under the bars matches the CPUs, memory and disk
      `podman machine inspect` reports
- [ ] The Podman machine's row has its own icon and opens System → Runtime,
      and a native PHP pool's row opens its version under System, as a
      `phpNN-fpm` row does
- [ ] A native build republished with the same PHP version is offered as an
      update by its date, and the action is always pressable
- [ ] `lerd install` on the native runtime starts no shared FPM container, and
      one left over from before stays down
- [ ] The update action downloads the published build and restarts the pool,
      and its modal says update rather than rebuild
- [ ] At phone width the detail panel loads the runtime itself, so no image
      actions are offered there
- [ ] A vendor binary that is a shell script, and a globally installed package
      CLI, both run on the host with the project's own `vendor/bin` ahead of
      lerd's shim dir
- [ ] A proxied worker keeps its port across a restart, and a container worker
      is started with its site name
- [ ] A command the store declares that calls `lerd` works from the dashboard,
      which launchd started with the system PATH and nothing else
- [ ] `lerd machine reclaim` caps the guest journal, vacuums what it grew past,
      trims the filesystem and reports the host disk returned, touching no
      container, image, volume or site data
- [ ] `lerd machine memory 2` on a Mac whose default is larger leaves the VM at
      2048 MB, in `podman machine inspect`, after its own start and after a
      later `lerd stop && lerd start`
- [ ] System → Runtime's VM memory slider restarts the VM at the picked size,
      half GB steps included, and says the VM only fits native PHP below the
      container size; picking Container on such a VM shows the runtime warning
- [ ] A first macOS install that picks native PHP creates the VM at 2048 MB
- [ ] A native `lerd pest` that passes, and one stopped with Ctrl+C, leave no
      Playwright server or Chromium behind, and one killed with `kill -9` is
      cleaned up by lerd-watcher within a minute
- [ ] Ctrl+Z on a native `lerd php` gives the prompt back with the run stopped,
      `fg` resumes it in the foreground, and Ctrl+C then ends it
- [ ] Closing an MCP session during a native `artisan` call ends the call and
      `lerd mcp` exits
- [ ] Switching back to the container runtime brings every site home,
      **https → 200**
- [ ] With the debug bridge on, `go run ./tools/bench` finishes all three runs
      on the native runtime with no 502 or 504, and TIME_WAIT to the native PHP
      pools (`netstat -an -p tcp | grep TIME_WAIT | grep -cE '\.94[0-9]{2} '`)
      stays in the hundreds during it; the bench's own client adds about 1.5k
      more on :80, from nginx closing a connection every 1000 requests
- [ ] `lerd php:runtime native` prints that nginx moved to the host, `lerd status`
      shows `nginx (host)`, every site including a paused one answers, and
      `lerd php:runtime container` brings the nginx container back the same way
- [ ] With a FrankenPHP site linked, nginx still moves to the host, the site's
      container publishes `127.0.0.1:<port>` (`podman port lerd-fp-<site> 8000`)
      and answers **https → 200**, also after its quadlet changed before the move,
      after pausing and resuming it on the host; once it has a worktree, `lerd install`
      keeps nginx in its container and `lerd status` names the site as the reason,
      and the worktree still answers after `lerd php:runtime native` and `lerd start`
- [ ] With nginx on the host, `lerd doctor` reports the container → host
      probe as skipped (nginx runs on the host), not as a failure
- [ ] With nginx on the host, `lerd lan:expose` and `lerd lan:unexpose` leave
      `lerd status` on `nginx (host)` with no `lerd-nginx` container restarting,
      and `http://lerd.localhost` opens the dashboard in both states
- [ ] A hand-edited `_default.conf` naming `/etc/nginx/certs` lets the host's
      nginx start after the move, and is back as written after
      `lerd php:runtime container`
- [ ] With a custom container site linked, `lerd php:runtime native`, `lerd status`
      and `lerd doctor` each say why nginx stays in its container, and the host
      nginx's log has no `worker_connections exceed open file resource limit`
- [ ] Under native PHP, a worktree's own queue or Horizon worker runs on the host
      (`ps` shows `php artisan queue:work` from the worktree) and its log has no
      `no container with name or ID "lerd-php…-fpm"`
- [ ] With nginx on the host, `lerd worktree add` on a FrankenPHP site is refused
      naming `lerd php:runtime container`
- [ ] With nginx on the host, after `lerd service port mailpit 18026 --container 8025`
      the mailpit domain still answers **200**
- [ ] With nginx on the host and `nginx.http_port: 8080`, `lerd lan:unexpose`
      leaves `lsof -nP -iTCP:8080 -sTCP:LISTEN` on 127.0.0.1 only, and
      `lerd lan:expose` puts it back on every interface
- [ ] A site on `mariadb-10-11` with a `DB_DATABASE` other than its own name keeps
      both `DB_PORT` and `DB_DATABASE` through `lerd php:runtime native` and back
- [ ] With `lerd machine memory` reporting kills since the VM booted, the `lerd tui`
      dashboard shows a Podman Machine card naming the killed processes and the
      `lerd machine memory <GB>` fix, `r` on it does nothing, and the card goes
      once the VM restarts
- [ ] With kills since the VM booted, dismissing the dashboard's memory banner
      keeps it gone after a reload, and it comes back on the next kill
- [ ] The Resources card's VM bar is split by the containers' kinds, the
      VM overhead kind row shows the machine's footprint less the containers in it so
      the kinds add up to the memory headline, and the host bar splits the
      same way as the kinds
- [ ] With no dashboard open for a few minutes, `/api/stats/history` has a row
      of kind `vm` for each of those minutes, its memory close to the machine's
      row on the Resources card, and after `podman machine stop` and `start`
      the row carries on under the new process within a minute or two
- [ ] With a second PHP version installed that no site uses and that is not
      the default, `lerd start` leaves its pool stopped and `lerd status`
      shows it as idle, not as a pool that is not running
- [ ] With every service paused and no FrankenPHP or custom container site,
      `lerd machine auto-stop on` stops the VM, `lerd start` leaves it stopped,
      `lerd status` and `lerd doctor` call it stopped by choice with no red
      row, and `lerd service start mysql` boots it with a notice; the toggle
      under System, Runtime does the same and is absent on container PHP
- [ ] With the VM stopped by choice, Add a service, Discover and the palette
      offer no presets but still the external server, site suggestions lose
      their add button, the PHP runtime switch is hidden, and
      `lerd service preset redis` and `lerd php:runtime container` are
      refused with a pointer to `lerd machine auto-stop off`
- [ ] With `nginx.http_port: 18080`, `nginx.https_port: 18443` and no
      `com.lerd.port-forward-*` job, `lerd php:runtime native` moves nginx to the
      host without a password, and a site answers **200** on 18443
- [ ] On the native runtime, `lerd php -r 'var_dump((bool) file_get_contents("https://www.ssl.com"));'`
      prints `bool(true)`: the site's root is in the macOS keychain but not in
      `/etc/ssl/cert.pem`

### Apple containers (Apple silicon only)

- [ ] On native PHP with `container` not installed, `lerd container:runtime apple`
      installs it with Homebrew, starts it, and every running service comes up
      on Apple (`container ls`) with the same data, **a site that uses MySQL,
      Postgres and Redis answers 200** and `lerd service list` agrees
- [ ] The Podman Machine is stopped after the switch, the dashboard's
      Resources card lists each service with its memory and no VM bar, and
      System, Runtime hides VM memory and auto-stop and greys out container PHP
- [ ] A service idle-suspend sleeps leaves `container ls`, and the next
      request wakes it, **200**; Adminer reaches `lerd-mysql` by name
- [ ] The MySQL and Postgres pages list their databases, every service's Logs
      tab streams, `lerd db:shell` and a snapshot work
- [ ] A FrankenPHP site moves with the switch, its image built by Apple's
      `container build`, **200**, `lerd artisan --version` runs in it and its
      queue worker runs inside the container
- [ ] A Stripe listener connects and forwards to its site on Apple
- [ ] Reclaim disk offers the Podman VM, removing it asks twice, and
      `lerd container:runtime podman` afterwards creates a fresh VM and the
      same site answers **200** on Podman
- [ ] A switch where a service never becomes ready ends with everything back
      on the previous runtime, nothing left running on the new one, ports
      unchanged
- [ ] A fresh `install.sh` on Apple silicon that picks native PHP asks about
      Apple containers, Enter keeps Podman, yes ends on Apple

## Phase 15 — plugins

Runs on its own guest state: it installs the build in `~/rc` when lerd is
missing (it comes after phase 13's uninstall in a full run) and links a site of
its own, `vmplugsite`, a plain PHP page, so it depends on no earlier phase. The
plugin under test is the boilerplate from `lerd plugin new vmplug`, which uses
every surface; the dashboard itself is signed off by hand, and these checks
prove what it draws through the API it reads.

- [ ] `lerd plugin new vmplug` writes a plugin that loads at once and
      `lerd plugin list` shows it
- [ ] Its CLI command, run inside the linked project, gets the site:
      `lerd vmplug:greet` greets `vmplugsite` via `cli`
- [ ] Its API endpoint answers through lerd-ui with the site it was given
- [ ] Its MCP tool is listed as `vmplug_greet` and answers through `lerd mcp`
- [ ] lerd's own `plugin` MCP tool returns the plugin guide, and `list` names a
      broken plugin's reason
- [ ] `lerd mcp:inject` writes `plugins.md` beside lerd's skill and the
      plugin's own skill, and `lerd mcp:eject` takes the plugin's skill away
      after the plugin is removed
- [ ] Its `site.linked` hook runs when a site is linked, and writes to the
      plugin's data folder
- [ ] `lerd plugin page vmplug on` puts its script into the site's HTML, the
      script answers 200 through nginx, and `off` takes it out again
- [ ] A page's call to the plugin's endpoint through nginx answers for the
      site, and the same call from another site's page is refused
- [ ] `lerd plugin card vmplug on` switches its Overview card on for the site,
      the dashboard's API reports it on, and the card's page serves 200
- [ ] The dashboard's plugin manager lists the plugin with what it adds and its
      icon
- [ ] Installing from a folder copies the plugin in, and a second install of
      the same name is refused
- [ ] Each of these is refused by name: a PHP script, a platform this is not,
      a `lerd` bound newer than this build, a missing requirement, and a
      service name lerd already has
- [ ] A broken manifest is listed with its reason, and the other plugins keep
      working
- [ ] An endpoint that fails is recorded as the plugin's last failure
- [ ] A service a plugin ships shows up in `lerd service preset`, installs,
      starts and answers, is listed as the plugin's, and removing the plugin
      stops and removes it while keeping its data
- [ ] With `LERD_PLUGIN_CATALOG` on a local index, `lerd plugin search` lists
      its plugin, `lerd plugin install` puts in the approved commit and nothing
      newer, and `lerd plugin update` moves to a newly approved one
- [ ] A catalog plugin whose `suggest_for` names a composer package the site
      requires is offered for the site by the dashboard, and is no longer
      offered once the project stops requiring it
- [ ] `lerd plugin remove` keeps the plugin's data folder
- [ ] `lerd plugin search` against plugins.lerd.sh answers without an error,
      and the site still answers **http → 200** at the end
- [ ] A plugin's schedule waits for an answer and runs nothing until
      `lerd plugin schedule <name> on`, then runs about once a minute with
      `LERD_SCHEDULE` set and its output in `schedule.log`; `off` stops it, and
      removing the plugin forgets the answer
- [ ] A plugin's `pty: true` endpoint opens as a websocket: keystrokes reach
      its shell in the site's folder, closing the terminal stops the shell, and
      a plain GET lists the site's terminals
- [ ] A plugin's share tool is listed in the share menu as `<plugin>:<name>`,
      stays listed but disabled with its install hint when its declared binary
      is missing, and becomes selectable once the binary is on the plugin's
      PATH; while the binary is missing, the dashboard and CLI reject starting
      the tunnel and `lerd share:tool` refuses to set it as the default. The tool
      starts from the dashboard with the site's proxy port, reports the URL it
      announced, stops together with what it started, and
      `lerd share:tool <plugin>:<name>` takes it as the default; started with
      `lerd share --tool` it shows as a CLI share within a few seconds,
      stopping it from the dashboard ends the share and what the plugin
      started, and ending it in the terminal clears it from the dashboard
      within a few seconds; its declared
      settings save from `lerd share:option` and the dashboard, a secret is
      never sent back, and the run file gets them as `LERD_OPTION_<KEY>`
- [ ] Each mail Mailpit catches is announced once: by lerd until a plugin
      providing `mail_notification` is allowed to notify, then by that plugin
      alone, which gets the mail's id in Mailpit
- [ ] `#sites/<domain>/plugin:<name>/<id>` opens the plugin's tab on that site, or
      on the worktree when the domain is a worktree's, and its page gets `<id>`
      as `lerd.context.open`
- [ ] On Linux, with lerd-ui started before the desktop session, clicking a native
      notification opens the desktop app, or the browser without it
- [ ] A plugin's declared process is asked about at install like a
      schedule, refuses to start until `lerd plugin process on <plugin>`, runs
      nothing until `lerd plugin process start <plugin> <process>`, then runs in the plugin's
      folder with `LERD_PROCESS` set as the unit `lerd-plugin-<plugin>-<process>`,
      shows as active in `lerd plugin process status`, `lerd status` and
      under Plugins on the dashboard's Workers card, is
      started again by lerd when it dies, starts and lists through the API with
      the plugin's token, and is stopped and its unit removed by `stop`, by
      `lerd plugin process off`, and by removing the plugin
- [ ] The MCP `plugin` tool's `failures` returns a plugin's latest failures,
      newest first, and refuses a name that is not a plugin's
- [ ] A plugin process declared with `site: true` refuses a start without a
      site, runs once per site started with `--site <site>` as the unit
      `lerd-plugin-<plugin>-<process>_<site>` with `LERD_SITE` set, shows as
      `<plugin>/<process>@<site>` in `lerd status` and beside the workers on the
      site's Workers card, whose switch stops and starts it, stops with its unit
      gone when the site is paused and
      comes back on unpause, sleeps with its idle site and wakes on the next
      request, is stopped when its site is unlinked while another site's keeps
      running, and is stopped by removing the plugin; with `lerd idle services
      on`, a process that belongs to no site sleeps once every site is idle and
      wakes on the next request to any of them, or when idle-suspend is turned off
- [ ] A plugin service whose preset declares `domain:` is served on that
      domain once installed, as a bundled preset's is
- [ ] A plugin's `services/<name>.svg` is served as that service's mark in
      `/api/services/icons`, with its colours and event handlers dropped
- [ ] A file in a plugin's data folder downloads from the dashboard through
      `lerd.download()` with the browser's save dialog, and a path outside the
      folder is refused
- [ ] A plugin exports a RustFS bucket into its data folder and imports it
      into a new bucket through lerd's API with its own token
- [ ] `lerd mcp:inject` puts lerd's skill in `.agents/skills/lerd/` for Codex,
      Gemini and Copilot, and strips the block an older lerd left in
      `AGENTS.md` while keeping the user's own text

## Phase 16 — two users on one machine (Linux)

Runs on its own guest state: it installs the build in `~/rc` when lerd is
missing, makes a second user `lerdvm2` with its own install of the same build,
and links one plain PHP site for each user, `vmmuself` and `vmmuother`. Who is
on screen is driven through logind's seat0: each user gets a console login on a
spare VT and `chvt` switches between them, so the guest needs a seat and
passwordless sudo, and is skipped with that reason when it has no seat0. The
second user is kept between runs, its stack is quit at the end, and multi-user
mode is turned off again for both users.

- [ ] While our lerd runs, the second user's `lerd install` names us as the
      user holding the ports and tells us to run `lerd quit`
- [ ] Its `lerd start` names us the same way, and its `lerd dashboard` refuses
      to open our dashboard and says whose it is
- [ ] After our `lerd quit`, its `lerd start` serves its site, and the
      dashboard on 7073 lists its site and none of ours
- [ ] With `lerd multi-user enable` on for both users, putting the second
      user's console on screen hands it ports 80, 443, 5300 and 7073, and its
      site answers within 90 seconds
- [ ] Switching back hands the ports back, even with our watcher killed while
      we were away, our site answers **http → 200**,
      our dashboard lists our site again, and the second user's `lerd start`
      is refused while we are on screen
- [ ] A stack stopped by hand with `lerd stop`, whether while away or before
      two switches away and back, stays down: `lerd-nginx`, `lerd-ui` and
      `lerd-dns` all stay inactive until `lerd start`

## Phase 17 — coming from another tool and going back

Runs on its own guest state: it uninstalls lerd keeping data, so every install
in it is a real one, and turns a copy of phase 2's demo into `herdshop`, a
Laravel project with the `.env` Herd would have left: MySQL on 127.0.0.1 as
root, its own Redis and mail settings, and keys lerd knows nothing about. The
plain uninstall is answered on a terminal. Other projects' env files are put
back at the end, and lerd is left installed.

- [ ] Linking and `lerd env` save the original beside it, byte for byte, as
      `.env.before_lerd`, and keep it out of git through `.git/info/exclude`
      without editing the project's `.gitignore`
- [ ] The database values now point at lerd, and the project's own keys are
      untouched
- [ ] The site answers **http → 200**
- [ ] `lerd env:restore` puts every old value back and keeps a key added since
- [ ] `lerd env:restore` recreates a deleted `.env` from the copy
- [ ] Plain `lerd uninstall` names the project, and answering no leaves its
      `.env` alone and prints where the copy is
- [ ] `--keep-data` asks nothing, leaves `.env` alone and prints where the copy
      is
- [ ] Plain `lerd uninstall` on the full screen, with the `.env` box ticked, puts
      every old value back and keeps a key added since
- [ ] macOS: install warns that `/etc/resolver/test` belongs to another tool,
      and after the uninstall that file holds what it held before

## Phase 18 — frameworks served by their own dev server

Runs on its own guest state: it needs only lerd and writes the definitions it
uses (`vmnest`, `vmdjango`, `vmaxum`, `vmrails`) as user definitions, so it
tests what any definition can declare rather than what the store ships. Each
app is a real scaffold. A guest with no `python3` venv skips Django, one with
no cargo and C compiler skips Rust, and one with no rails, bundler and C
compiler skips Rails. The lane needs at least one guest with all four.

- [ ] `lerd new --framework` scaffolds NestJS through its host create command,
      into the folder it was asked for, and names the missing binary without
      making a folder for a framework whose create or dev command the host
      cannot run, which the create list leaves out, unless the definition
      declares a runtime lerd can install with mise, which it then names
- [ ] A project is detected from its own manifest (`package.json`,
      `requirements.txt`, `Gemfile`, `Cargo.toml`) and offered the declared dev
      command and port, and a plain `lerd link` serves it from the definition with no proxy block in `.lerd.yaml`
- [ ] A composer project that also uses the package stays a PHP project
- [ ] A dev-server project under a parked folder is not registered
- [ ] NestJS answers with its own page: framework kept on the registry, redis
      and the URL wired, host worker running, a worker with no container
      refused, `lerd run` and doctor working
- [ ] The same for Django
- [ ] The same for Axum
- [ ] The same for Rails
- [ ] NestJS, Django and Rails serve a saved file without a restart
- [ ] With the catalog's `rust` plugin Axum serves a save, and a failed build
      leaves the last one serving
- [ ] A definition with a `build:` block serves a build page instead of a 502
      while its server is down: Compiling during the first build, Dev server
      stopped when it was stopped by hand, and Build failed, which is not
      rebuilt on every restart and clears on its own once the fix is saved.
      The compiler's output shows in the dashboard, never on the page, a
      route that crashes keeps its own 502, and a build step added to or
      dropped from the definition applies with no re-link
- [ ] A definition with `socket: inherit` hands its port to a project that
      uses listenfd and lets one without it bind its own, and under cargo
      watch a rebuild after a save refuses no request (needs `cargo-watch` on
      the guest, `cargo install --locked cargo-watch`)
- [ ] A compiled site woken from idle-suspend starts on what it built when no
      watched file changed, wakes onto the build page while it rebuilds when
      one did, and a server restarted by its own watcher keeps a moved port
- [ ] Build tools a definition suggests show in the site doctor as warnings:
      a missing one with its install hint and, when its installer is on the
      host, a fix that runs it, an installed but unused one with the snippet
      to add, never a failure, and nothing written to the project
- [ ] With another process on its port, unpause says so and starts the site on
      a free one, with the registry, nginx and the server agreeing
- [ ] `lerd restart` and a re-link keep the moved port
- [ ] The committed `.lerd.yaml` is never rewritten by a move
- [ ] The declared port comes back on a restart once it is free
- [ ] A dev server stopped a second after it starts stops within seconds, not
      systemd's default 90
- [ ] A sleeping site whose port was taken meanwhile wakes on another
- [ ] `lerd start` moves a site whose port is taken
- [ ] A port edited in `.lerd.yaml` reaches nginx and the server on `lerd link`
- [ ] A command that names its port is never moved, and doctor names the port
- [ ] A worktree of a dev-server site answers **200** on its own server
- [ ] Starting a vite worker in that worktree keeps its vhost a proxy and the
  worktree keeps serving its own code
- [ ] The first site answers **200** after all of it
- [ ] A project linked without the runtime its framework declares says so on
      link, on its page and in doctor, and comes up by itself once the
      dashboard installs the runtime through mise; doctor turns an installed
      but unused tool on in the user-wide file, never the project's
- [ ] System > Runtimes lists that runtime as not installed before the
      install, and with the version mise installed after it; a runtime mise
      has a newer release of shows Update, which fetches it; its sites button
      lists the linked site that runs on it, and a site whose `.lerd.yaml`
      command calls the runtime's program, remove is refused while that site
      is linked and takes the runtime off the machine once it is unlinked
- [ ] A runtime page installs a second release line beside the default, a
      site pins it from its dropdown into its .tool-versions and back,
      `lerd runtime:use --site` pins it by the site's name, and the radio
      makes it mise's global default
- [ ] A site's runtime dropdown sits in front of Node's and lists the
      default version once, plus the version a pin names when it equals the
      default
- [ ] A host-served site whose `.env` reaches MySQL on loopback, at the port
      lerd publishes, shows up in `lerd db:snapshot:auto status` once opted in
- [ ] The MCP `logs` tool lists `build` for a compiled site and its fetch
      returns the compiler's error from a failed build
- [ ] `lerd install` while a dev server sleeps keeps its waking vhost
      (`grep _lerd/wake` on the vhost) instead of proxying to the stopped port,
      also when it runs the moment the server stops: `sites.yaml` lists the site's
      `idle_suspended_workers` by then
- [ ] The MCP `runtime` tool's `lang_list` shows a declared runtime as not
      installed, `lang_install` installs it through mise, and `lang_list` then
      shows it installed
- [ ] A worktree dev server stopped by hand stays down through a commit in the
      worktree and a watcher restart
- [ ] `lerd worker stop app` and `lerd worker start app` inside a host-proxy
      worktree stop and start that worktree's dev server
- [ ] A worktree added while the watcher is down gets its dev server after the
      watcher comes back
- [ ] A worktree removed with `git worktree remove` and added again at the same
      path while the watcher is down gets its dev server after the watcher comes
      back
- [ ] A site unlinked and linked again gets its worktrees' dev servers back
      after a watcher restart

## Phase 19 — instances

Runs on demo as phase 5 leaves it, on FPM and MySQL. It adds the instances
`eu` and `us`, checks each one, and removes them again, so demo ends as it
began.

- [ ] `lerd instance add` writes `instances:` into `.lerd.yaml`, and
      `lerd instance list` names both
- [ ] Each instance domain answers **200**
- [ ] A request on an instance domain sees its own `LERD_INSTANCE`, its own
      `env_overrides` and its own database
- [ ] Each instance's requests carry a Redis and cache prefix of its own,
      named for the instance
- [ ] The bare domain still serves the app, as the main, with no instance
- [ ] Each instance's database is created on the site's database service,
      and an instance whose `db.database` names another's is refused
- [ ] On https, the site's certificate covers a domain under an instance
- [ ] The console without `-i` runs as the main, with no instance
- [ ] `lerd artisan -i eu migrate` migrates the eu database
- [ ] The framework's test command is refused with `-i`
- [ ] `lerd worker start queue` starts the main's queue and leaves the
      instances' stopped; `-i eu` starts eu's own copy
- [ ] `lerd worker stop queue -i eu` leaves the us queue and the main's running
- [ ] `lerd worker stop queue` stops the main's queue and every instance's
- [ ] `lerd instance add` migrates the new instance's database and starts no
      worker
- [ ] With two instances on Redis, every job dispatched from one runs on that
      instance's own worker
- [ ] The dashboard API and MCP's site list report the instances
- [ ] The dashboard's queue toggle with eu picked starts eu's queue and leaves
      us's and the main's stopped
- [ ] After that start, `.lerd.local.yaml` holds `queue: true` under
      `instances.eu.worker_overrides`, and `lerd start` runs eu's queue and
      leaves us's stopped
- [ ] Manage Domains adds an instance and removes it again, as `lerd instance`
      does
- [ ] On a guest with lerd DNS, `lerd dns:disable` with the TLD rewrite
      declined, then `lerd dns:enable`, rewrite each instance's `APP_URL`
- [ ] A worktree answers **200** at `<branch>.eu.<site>`, as the instance,
      on the worktree
- [ ] With that worktree on its own database, `lerd instance add eu-<branch>`
      is refused, since its database is the worktree's copy of eu's
- [ ] `lerd worker start queue` in a worktree runs its own queue and one per
      instance there, and a job dispatched by a request to
      `<branch>.eu.<site>` runs on it, as eu on that branch
- [ ] A worktree on its own database gets back a copy of an instance's
      database that was dropped and left out of the registry, on the
      watcher's next pass
- [ ] A `lerd instance add` whose migration fails warns, keeps the instance
      served, and `lerd setup` then migrates it
- [ ] `lerd worktree remove` stops the worktree's instance queues and removes
      their units
- [ ] `lerd instance remove` stops serving the instance, and without a
      terminal keeps its database
- [ ] On macOS's native PHP runtime, an instance's values are a file only you
      can read under lerd's run directory, and a request on its domain runs as it
- [ ] On the native runtime, the console without `-i` runs as the main, and
      `lerd artisan -i eu` runs as eu
- [ ] On the native runtime, an instance's queue worker runs as that instance
- [ ] On the native runtime, an `env_provider` is still refused
- [ ] From another address without full access, the dashboard's instance add
      and remove answer **403** and leave `.lerd.yaml` as it was
- [ ] The site answers **200** after all of it
- [ ] `LERD_INSTANCE=eu php` runs as eu
- [ ] The doctor with eu picked checks eu, and refuses an instance the site
      lacks
- [ ] `lerd instance add --db clone-main` gives the instance a copy of the
      main's database
- [ ] `lerd lan:share -i eu` serves eu on a port of its own, and removing an
      instance closes the port it was shared on
- [ ] A plugin called with an instance reaches that instance's database, the
      app's own without one, and one the site does not declare is refused
- [ ] `lerd shell -i eu` runs everything typed in it as eu
- [ ] With Vite running, an instance added on a domain of its own gets its
      assets from it, and so does `<branch>.eu` from the worktree's Vite
- [ ] `lerd site:doctor -i eu` checks eu, and refuses an instance the site lacks
- [ ] MCP's `instance_add` and `instance_remove` do what `lerd instance` does
- [ ] A worktree on an instance's name is listed and answers on
      `<branch>-wt.<host>`, the instance keeps its own address, and the worktree's
      isolated database is not the instance's
- [ ] `lerd instance add` refuses a name whose address a worktree answers on
- [ ] An instance that arrives in a pulled `.lerd.yaml` takes the address a
      worktree had: the worktree moves with its env URL, and moves back once the
      instance is removed
- [ ] On a new app on SQLite, `lerd instance add eu` needs nothing set: eu gets
      a database file of its own beside the main's
- [ ] `lerd instance add` refuses an app whose database is set in a PHP file,
      such as `wp-config.php`, and names the file
- [ ] On CodeIgniter, whose setting names hold dots, an instance reads its own
      database name
- [ ] `lerd instance add` on an app whose database lerd cannot find, such as
      CodeIgniter 3, warns that the instance may use the main's
- [ ] `lerd instance remove eu` undone within two seconds, by putting
      `.lerd.yaml` back, has eu served again, and one added and undone as fast
      is no longer served
- [ ] With the main's and an instance's queue running, `/api/stats` and
      `/api/stats/history` tag the instance's worker with its instance, and
      Show all names it apart from the main's, live and at a pinned moment
      under the Sites filter, after an upgrade from a version whose history
      had no instance as well
- [ ] PHP in the container resolves `eu.<site>`, `<branch>.<site>` and
      `<branch>.eu.<site>` by name

## Phase 20 — projects

Builds a monorepo of its own, `vmproj`, with a host-proxy entry app `edge`, a
host-proxy app `web` and a PHP app `server` with the instance `eu`, links it
from its root and removes it again. Then starts a second project, `vmmono`,
from a site at its root with `lerd project add`.

- [ ] `lerd link` at the root links every app as `vmproj-<app>`, and the entry
      answers on `vmproj.<tld>`
- [ ] `web` answers on `web.vmproj.<tld>`, and `server`'s instance on
      `eu.server.vmproj.<tld>`, as `eu`
- [ ] Each app's `.lerd.yaml` carries its domain in the project
- [ ] `lerd link` inside an app keeps its name and domain
- [ ] `lerd group remove` in an app refuses and names the project
- [ ] `lerd pause` at the root pauses every app, and `lerd unpause` brings
      them back
- [ ] An app taken out of `apps:` goes back to a domain of its own on the next
      `lerd link`
- [ ] `lerd unlink` at the root unlinks every app and leaves each app's domain
      in its `.lerd.yaml`
- [ ] The watcher applies an edit to the root's `apps:` with no `lerd link`:
      an app taken out goes back to a domain of its own, and put back it
      returns under the project
- [ ] A value the root declares for `edge`, naming `web` and an instance of
      `server`, reaches `edge`'s `.env` and its running dev server
- [ ] On https, securing `web` rewrites `edge`'s value and restarts its dev
      server
- [ ] `lerd sites` lists the apps under a row naming the project
- [ ] A value the root declares for `server`, naming `edge`, reaches
      `server`'s instance `eu` over the instance's own URL
- [ ] With an instance `web` declared on `edge`, `lerd link` at the root
      refuses the app `web`, naming the instance, and links no app
- [ ] The dashboard's project dialog names the entry and the full path of the
      root `.lerd.yaml`; a value saved there is written to the root and reaches
      `edge`'s `.env`, and Make entry, once confirmed, moves the entry to
      `web`, which then answers on `vmproj.<tld>` with `edge` on
      `edge.vmproj.<tld>`
- [ ] Linking the project's root from the dashboard links every app, the
      entry on the project's domain
- [ ] In a second repository, `vmmono`, whose root is a PHP site linked on
      its own, `lerd project add api apps/api` starts project `vmmono` with
      the site as its entry on `vmmono.<tld>`, keeping its name, and `api` on
      `api.vmmono.<tld>`
- [ ] `apps/web`, linked on its own first as `web`, is taken over by
      `lerd project add web apps/web` and answers on `web.vmmono.<tld>` as
      site `web`
- [ ] `lerd project values web API_URL={{api.url}}` writes the value into
      `web`'s entry in the root `.lerd.yaml`, `lerd project values web`
      lists it, and `lerd project values web API_URL=` drops it again
- [ ] `lerd project add --yes orders apps/orders`, without a terminal, adds a
      NestJS app with a dev server, which answers on `orders.vmmono.<tld>`
- [ ] `lerd project remove api` gives `vmmono-api` a domain of its own,
      `api.<tld>`
- [ ] `lerd link` at a root with no framework and no index, over an app lerd
      knows, names the app and points to `lerd project add`, and links
      nothing there; the dashboard's link wizard names the same app before it
      links the root, and opens it to link as the main app
- [ ] `lerd setup --all` at `vmmono`'s root, after `lerd unlink` there, links
      the project again, the root on `vmmono.<tld>` and `web` on
      `web.vmmono.<tld>`, as `lerd link` there does
- [ ] `lerd project entry edge --yes` at `vmproj`'s root moves the entry back
      to `edge` on `vmproj.<tld>`, with `web` on `web.vmproj.<tld>`
- [ ] With `vmmono`'s root linked as a plain site by `lerd link vmmono`, a root `.lerd.yaml`
      written by hand and `lerd link` there unlink the root's site and link
      `edge` as the entry on `vmmono.<tld>`, with no refusal
- [ ] `lerd project list` at `vmproj`'s root lists `edge` first as the entry,
      then `server` and `web`, each with its path and domain

## Sign-off

One row per lane per guest. A lane passes only when its final 200 check passed
after the last destructive step in it.

| Lane | Guest | Version tested | Final HTTP code | Result | Notes |
|---|---|---|---|---|---|
| A — full pass | ubuntu26.04 | | | | |
| B — upgrade/rollback | ubuntu26.04 | | | | |
| C — DNS variants | omarchy | | | | |
| D — dnf | fedora COPR | | | | |
| D — brew | fedora43-2-clone | | | | |
| E — Silverblue | silverblue | | | | |
| E — Bazzite | bazzite | | | | |
| Native runtime | a Mac (phase 14) | | | | |

## What this matrix cannot reach

Three surfaces have no guest here and are signed off by hand on real hardware,
or knowingly skipped and recorded as skipped rather than quietly passed: the Mac
(`lerd machine`, the macOS app, and all of phase 14, which is the release's
headline and reaches no guest at all), `lerd wsl:setup` on Windows, and any tray
or spawned-terminal behaviour on a desktop other than omarchy's, which is the
only guest with a graphical session.

Anything that failed gets an issue before the tag goes out. A release ships only
when lane A is green and every mandatory lane for that release type is green.

Shut the guests down afterwards (`sync` over SSH, then `virsh destroy` on the
ones that ignore ACPI) and restore `clean-no-lerd` so the next release starts
from the same baseline.

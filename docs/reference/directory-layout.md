---
title: "Directory layout: where Lerd stores its files"
description: "Where does Lerd store its files? Find your nginx configs, certificates, logs and database data under ~/.config/lerd and ~/.local/share/lerd."
---

# Directory Layout

```
~/.config/lerd/
├── config.yaml
└── themes/                          # dashboard themes (see features/dashboard-themes.md)

~/.config/containers/systemd/        # Podman Quadlet units (auto-loaded)
~/.config/systemd/user/
└── lerd-watcher.service

~/.local/share/lerd/
├── bin/                             # shims and the tools lerd downloads
├── nginx/
│   ├── nginx.conf
│   ├── conf.d/                      # one .conf per site (auto-generated)
│   ├── custom.d/                    # user overrides, preserved across updates
│   └── logs/
├── certs/
│   ├── ca/
│   └── sites/                       # per-domain .crt + .key
├── data/                            # Podman volume bind-mounts
│   ├── mysql/
│   ├── redis/
│   ├── postgres/
│   ├── meilisearch/
│   └── rustfs/
├── dnsmasq/
│   └── lerd.conf
├── vapid-private.key                # Web Push signing key (mode 0600, see features/notifications.md)
├── vapid-public.key                 # Web Push public key, served to browsers
├── push-subscriptions.json          # Browser push subscriptions + per-category prefs (mode 0600)
├── nginx-trust-token                # Per-install secret for lerd.localhost → lerd-ui proxy
├── debug-events.db                  # Debug window buffer (mode 0600, see features/dumps.md)
├── sites.yaml
└── sites.bkp/                      # last 10 versions of sites.yaml (lerd sites:restore)
```

All directories follow the [XDG Base Directory Specification](https://specifications.freedesktop.org/basedir-spec/latest/). Lerd never writes to system directories except during `lerd install` (DNS setup) which requires `sudo`.

BINARY      = lerd
# Tags carry a leading v, the version string does not: the release workflow
# injects ${GITHUB_REF_NAME#v}, so stripping it here keeps a local build's
# `lerd --version` and its upgrade banner identical to a released one.
VERSION    ?= $(patsubst v%,%,$(shell git describe --tags --always --dirty 2>/dev/null || echo "0.1.0"))
COMMIT     ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
DATE       ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
BUILD_DIR   = ./build
INSTALL_DIR = $(HOME)/.local/bin
# Mirrors config.RunDir(): $XDG_DATA_HOME (default ~/.local/share) + /lerd/run.
LERD_RUN_DIR = $(if $(XDG_DATA_HOME),$(XDG_DATA_HOME),$(HOME)/.local/share)/lerd/run
UI_DIR      = internal/ui/web

# JS runtime for the web UI build. Prefer npm (when lerd manages Node), fall
# back to bun so lerd can be built on a host where Node is unmanaged. Checks
# ~/.bun/bin too since the bun installer may leave it off a non-login PATH.
# Both run the same package.json scripts; only the install verb differs
# (npm ci vs bun install).
JS_PM := $(shell command -v npm 2>/dev/null || command -v bun 2>/dev/null || echo $(HOME)/.bun/bin/bun)
ifeq ($(notdir $(JS_PM)),bun)
JS_INSTALL = install
else
JS_INSTALL = ci
endif

PKG        = github.com/geodro/lerd/internal/version
LDFLAGS    = -s -w \
             -X $(PKG).Version=$(VERSION) \
             -X $(PKG).Commit=$(COMMIT) \
             -X $(PKG).Date=$(DATE)

.PHONY: build build-windows build-tray build-ui install-ui-deps test-ui install install-installer licenses test dupes clean release release-snapshot release-windows

UI_INSTALL_STAMP = $(UI_DIR)/node_modules/.package-lock.json

install-ui-deps: $(UI_INSTALL_STAMP)

$(UI_INSTALL_STAMP): $(UI_DIR)/package-lock.json $(UI_DIR)/package.json
	cd $(UI_DIR) && $(JS_PM) $(JS_INSTALL)
	@touch $@

build-ui: $(UI_INSTALL_STAMP)
	cd $(UI_DIR) && $(JS_PM) run build

test-ui: $(UI_INSTALL_STAMP)
	cd $(UI_DIR) && $(JS_PM) run test

build: build-ui build-windows
	CGO_ENABLED=0 go build -tags nogui -ldflags="$(LDFLAGS)" -o $(BUILD_DIR)/$(BINARY) ./cmd/lerd

# lerd.exe, the Windows side of a WSL install, built for this machine's arch.
build-windows:
	GOOS=windows CGO_ENABLED=0 go build -ldflags="-s -w" -o $(BUILD_DIR)/lerd.exe ./cmd/lerd-windows

build-tray:
	CGO_ENABLED=1 go build -ldflags="$(LDFLAGS)" -o $(BUILD_DIR)/lerd-tray ./cmd/lerd-tray

install: build build-tray
	install -Dm755 $(BUILD_DIR)/$(BINARY) $(INSTALL_DIR)/$(BINARY)
	install -Dm755 $(BUILD_DIR)/lerd-tray $(INSTALL_DIR)/lerd-tray
	@# On WSL, wsl:setup copies lerd.exe out from beside lerd, as install.sh places it.
	@if grep -qi microsoft /proc/sys/kernel/osrelease 2>/dev/null; then install -Dm755 $(BUILD_DIR)/lerd.exe $(INSTALL_DIR)/lerd.exe && echo "Installed $(INSTALL_DIR)/lerd.exe"; fi
	@echo "Installed $(INSTALL_DIR)/$(BINARY) and $(INSTALL_DIR)/lerd-tray"
	@# The watcher tears the whole environment down when it reads a SIGTERM as a
	@# logout. Restarting it here is not one, so mark it the way lerd's own
	@# restart paths do, or `make install` stops every container and the VM.
	@# The other restarts take lerd's systemd-ops lock and leave its gap. lerd-ui and
	@# lerd-watcher don't: their restart waits for them to report ready, and they may
	@# need that lock on the way up, as the Go gate already allows for.
	@mkdir -p $(LERD_RUN_DIR) && touch $(LERD_RUN_DIR)/watcher-managed-stop $(LERD_RUN_DIR)/supervisor-restart
	@if [ "$$(uname)" = "Darwin" ]; then \
		launchctl kickstart -k gui/$$(id -u)/com.lerd.lerd-ui 2>/dev/null && echo "Restarted lerd-ui" || true; \
		launchctl kickstart -k gui/$$(id -u)/com.lerd.lerd-watcher 2>/dev/null && echo "Restarted lerd-watcher" || true; \
		launchctl kickstart -k gui/$$(id -u)/com.lerd.lerd-supervisor 2>/dev/null && echo "Restarted lerd-supervisor" || true; \
		launchctl kickstart -k gui/$$(id -u)/com.lerd.lerd-dns 2>/dev/null && echo "Restarted lerd-dns" || true; \
		launchctl kickstart -k gui/$$(id -u)/com.lerd.lerd-tray 2>/dev/null || true; \
	else \
		paced() { if command -v flock >/dev/null 2>&1; then flock "$(LERD_RUN_DIR)/systemd-ops.lock" sh -c '"$$@"; r=$$?; sleep 0.15; exit $$r' sh "$$@"; else "$$@"; fi; }; \
		paced systemctl --user daemon-reload 2>/dev/null || true; \
		systemctl --user is-active --quiet lerd-ui 2>/dev/null && systemctl --user restart lerd-ui && echo "Restarted lerd-ui" || true; \
		systemctl --user is-active --quiet lerd-watcher 2>/dev/null && systemctl --user restart lerd-watcher && echo "Restarted lerd-watcher" || true; \
		systemctl --user is-active --quiet lerd-dns 2>/dev/null && paced systemctl --user restart lerd-dns && echo "Restarted lerd-dns" || true; \
		systemctl --user is-active --quiet lerd-tray 2>/dev/null && paced systemctl --user restart lerd-tray || true; \
	fi

# Install the installer script as 'lerd-installer' so users can run
# lerd-installer --update  or  lerd-installer --uninstall
install-installer:
	install -Dm755 install.sh $(INSTALL_DIR)/lerd-installer
	@echo "Installed $(INSTALL_DIR)/lerd-installer"

# Regenerates the third-party notices embedded in the binary. Needs the UI
# dependencies installed, since the npm tree is half of what gets disclosed.
licenses: $(UI_INSTALL_STAMP)
	go run ./tools/licensegen

test:
	go test ./...

test-installer:
	bats tests/installer/installer.bats

test-all: test test-ui test-installer

# Copy-paste report like PhpStorm's Duplicated Code, opened in the browser.
# Pinned so the scan is reproducible; tests are left out because table-driven
# setup repeats on purpose.
dupes:
	npx --yes jscpd@5.3.3 internal cmd \
		--format go,typescript,javascript,markup \
		--formats-exts markup:svelte \
		--ignore '**/*_test.go,**/*.test.ts,**/node_modules/**,**/dist/**,**/demo/**,**/paraglide/**' \
		--min-tokens 70 --reporters html,json,console --silent \
		--output $(BUILD_DIR)/dupes
	xdg-open $(BUILD_DIR)/dupes/jscpd-report.html >/dev/null 2>&1 || true

clean:
	rm -rf $(BUILD_DIR)
	rm -rf $(UI_DIR)/dist

# lerd.exe for both arches, unsigned, in dist-windows/ where GoReleaser reads it.
release-windows:
	.github/scripts/build-windows.sh $(VERSION)

# Requires goreleaser: https://goreleaser.com/install/
release: release-windows
	goreleaser release --clean

release-snapshot: release-windows
	goreleaser release --snapshot --clean

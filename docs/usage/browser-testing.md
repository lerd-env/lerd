---
title: "Laravel Dusk and Pest browser testing"
description: "Run Laravel Dusk or Pest browser tests against local .test sites. Dusk uses Chromium in a container, so you don't install Chrome or ChromeDriver."
---

# Browser Testing

Lerd ships a **Selenium** service preset that runs Chromium inside a container on the same Podman network as nginx and PHP-FPM. This lets browser testing frameworks like [Laravel Dusk](https://laravel.com/docs/dusk) drive a real browser against your `.test` sites without installing Chrome or ChromeDriver on your host machine.

---

## Quick start (Laravel Dusk)

### 1. Install the Selenium preset

```bash
lerd service preset selenium
lerd service start selenium
```

This starts a `selenium/standalone-chromium` container with:
- **WebDriver** on port 4444
- **noVNC dashboard** on port 7900: open `http://localhost:7900` to watch tests run in the browser

The container automatically resolves `.test` domains to the nginx container so Chromium can load your sites over HTTP and HTTPS.

### 2. Install Dusk

```bash
lerd composer require --dev laravel/dusk
lerd artisan dusk:install
```

### 3. Run `lerd env`

```bash
lerd env
```

When `lerd env` detects `laravel/dusk` in `composer.json` and the Selenium preset is installed, it automatically:

- Adds `DUSK_DRIVER_URL=http://lerd-selenium:4444` to `.env`
- Patches `tests/DuskTestCase.php` to skip starting a local ChromeDriver when `DUSK_DRIVER_URL` is set
- Adds `--ignore-certificate-errors` to Chrome options so Chromium accepts lerd's mkcert certificates

These changes are compatible with Sail and other environments; when `DUSK_DRIVER_URL` is not set, the default local ChromeDriver behaviour kicks in as usual.

### 4. Run tests

```bash
lerd artisan dusk
lerd artisan dusk --filter=homepage
```

---

## Watching tests

Open the noVNC dashboard at `http://localhost:7900` to see the Chromium browser in real time. This is useful for debugging failing tests or understanding what the browser sees.

---

## How it works

The Selenium container joins the `lerd` Podman network and mounts a hosts file that maps all `.test` domains to the nginx container's internal IP. When Dusk tells Chromium to visit `https://myapp.test`, the browser resolves the domain inside the container, connects to nginx over the Podman network, and nginx proxies to PHP-FPM as usual.

```
Dusk (PHP-FPM) → WebDriver API → Selenium container → Chromium
                                                        ↓
                                            https://myapp.test
                                                        ↓
                                                lerd-nginx → PHP-FPM
```

---

## Managing the service

The Selenium preset is a regular lerd custom service:

```bash
lerd service start selenium
lerd service stop selenium
lerd service restart selenium
lerd service remove selenium    # uninstall
```

---

## Pest Browser Testing (Playwright)

Pest v4's native [browser testing](https://pestphp.com/docs/browser-testing) (`pestphp/pest-plugin-browser`) does **not** use Selenium or WebDriver. It drives [Playwright](https://playwright.dev) locally, in the same place the test process runs, and Playwright always launches its own browser there, so the Selenium preset above does not apply.

In lerd your tests run inside the PHP-FPM container, so the browser has to live there too. Two facts make that tricky: Playwright's own Chromium is a glibc binary that cannot run on the container's musl libc, and Pest exposes no hook to point Playwright at a remote browser. lerd solves both by baking Alpine's musl-native Chromium into the FPM image and transparently shimming Playwright's browser to it. Xvfb is baked in alongside it so headed runs have a display to draw on.

On macOS with the [native PHP runtime](../features/native-runtime.md) none of this applies: Pest runs on your Mac, so Playwright launches its own browser there and trusts lerd's certificates through the keychain. Install the browser with `lerd npx playwright install chromium`; the `lerd pest:browser` commands refuse under that runtime.

### 1. Install the Pest browser plugin

```bash
lerd composer require --dev pestphp/pest-plugin-browser
lerd npm install playwright
```

### 2. Run the lerd setup

```bash
lerd pest:browser install
```

This adds `chromium`, `xvfb` and `xvfb-run` to your declared package set (the same mechanism as `lerd php:pkg`, so it applies to every PHP image and the container is not split off onto its own image), rebuilds the current version, downloads the Playwright browser registry into a persistent volume, and shims Playwright's glibc browser to the musl Chromium with `--no-sandbox`. Chromium does not read the container's system trust store, so lerd's certificate authority is also imported into Chromium's own certificate database in the image; without it every asset a secured site serves, such as the Vite dev server's scripts, fails to load while text-only assertions still pass. It is safe to re-run, and you should re-run it after bumping the Playwright version in your project.

The registry download is driven by your project's own Playwright (it decides which components and revisions are needed), but lerd fetches and unpacks the archives itself with `curl` and `unzip` inside the container. Playwright's Node extractor deadlocks partway through writing into the bind-mounted cache on some hosts, which used to leave the install hanging silently with no output. A stalled download now aborts with an error instead, and interrupting the command cleans up the in-container downloader and its install lock so a retry starts clean.

Components that Playwright mirrors are retried against that mirror when the primary download server does not answer, so networks that block the CDN still work. Each site's browsers are registered against its own Playwright package the way Playwright itself does it, which keeps a second site's install from garbage-collecting them.

Check the setup at any time with `lerd pest:browser doctor`, which also confirms Chromium trusts lerd's certificate authority (re-run `lerd pest:browser install` to rebuild an image from before this check), and tear it back down with `lerd pest:browser remove` (un-bakes the browser packages and rebuilds; the cache volume is left intact):

```bash
lerd pest:browser doctor
lerd pest:browser remove
```

### 3. Run tests

Browser tests run through your normal test command inside the FPM container:

```bash
lerd test
lerd pest
```

Pest serves your app itself and drives the in-container Chromium headlessly. Because the browser is the system musl build, only **Chromium** is supported (Alpine does not ship musl Firefox or WebKit builds). This requires a current PHP version; the legacy 7.4/8.0 tier ships an older Node and is not supported for browser testing.

### Headed runs

Headed mode works too, with no extra setup:

```bash
lerd pest --headed
```

A container has no display, and Playwright reacts to that by refusing to launch and telling you to start an XServer. lerd's shim gives a headed launch a virtual one through `xvfb-run`, so the browser really does run with a window, chrome UI and all the behaviour that differs from headless.

There is nothing to watch, though: the window lives on a virtual screen inside the container. Use screenshots to see what the browser saw, or the Selenium preset above with its noVNC dashboard when you need to watch a session live.

### Tenant subdomains

Tests can visit a site's wildcard subdomains (`acme.myapp.test`) with no setup. The container's DNS answers those names for PHP but not for Chromium, so lerd's shim maps every linked site's subdomains to `127.0.0.1`, where Pest serves the app, and leaves domains lerd already routes to nginx alone. If `lerd pest:browser doctor` reports the shim out of date, run `lerd pest:browser install` again. The native PHP runtime needs none of this, since its browser resolves through your Mac.

---

## Other frameworks

The Selenium preset works with any browser testing framework that supports remote WebDriver:

- **Symfony Panther**: set `PANTHER_EXTERNAL_BASE_URI` and `PANTHER_CHROME_DRIVER_BINARY` or use the remote WebDriver directly
- **Pest with the Dusk plugin**: the Dusk-based Pest plugin uses Selenium, so the Dusk setup above applies (this is different from Pest's native Playwright browser testing covered earlier)
- **PHPUnit + php-webdriver**: connect to `http://lerd-selenium:4444` with `RemoteWebDriver::create()`

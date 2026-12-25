# gdl Browser Extension (Chromium & Firefox MV3)

Single-codebase WebExtension built with [WXT](https://wxt.dev), React 19, TypeScript, and Tailwind CSS v4.

## Features

- **Cross-browser MV3**: Builds both Chromium (`chrome-mv3` — Chrome, Brave, Edge, Vivaldi, Opera) and Firefox (`firefox-mv3`) from one codebase.
- **Fail-open smart interception**: Verifies `gdl` daemon reachability before canceling browser downloads; skips small files below threshold, `blob:`/`data:` URLs, excluded domains, and ignored extensions; always captures `.torrent` files.
- **Auth-preserving handoff**: Forwards cookies, `Referer`, and `User-Agent` into `aria2.addUri` options for authenticated downloads.
- **Native `gdl` categories**: Auto-routes intercepted files to matching `gdl` categories and exposes live categories in the popup, prompt dialog, and right-click context menu.
- **Instant & Prompt modes**: Silent handoff with toast/badge, or interactive confirm dialog to override filename, category, folder, or split (`-x`) — or fall back to browser download.
- **Batch link grabber**: Right-click any page (or click the Layers icon in the popup) to filter and queue multiple links/media/magnets at once.
- **Multi-server profiles**: Switch between local `127.0.0.1:6800` and remote NAS/seedbox `gdl` daemons (supports `--rpc-secret` and Basic Auth).

## Build

```bash
bun install
bun run build          # Chromium MV3 -> .output/chrome-mv3
bun run build:firefox  # Firefox MV3  -> .output/firefox-mv3
bun run zip:all        # Distributable .zip archives for both browsers
```

Or from the repo root:

```bash
make build-ext
```

## Load Unpacked

- **Chromium (Chrome / Brave / Edge)**: Open `chrome://extensions` → enable **Developer mode** → **Load unpacked** → select `extension/.output/chrome-mv3`.
- **Firefox**: Open `about:debugging#/runtime/this-firefox` → **Load Temporary Add-on…** → select `extension/.output/firefox-mv3/manifest.json`.

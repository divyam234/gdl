# gdl — JDownloader Parity Roadmap & Progress Tracker

Living tracker for replacing JDownloader 2 with `gdl` (everything except CAPTCHA solving), keeping `gdl` fast, lean, `CGO_ENABLED=0`, and fully tested at every milestone.

Legend: `[x]` Done & tested · `[/]` In progress · `[ ]` Pending

---

## Phase 1 — Post-Download Auto-Extraction (`extract/`)
- [x] Pure-Go archive extractor package (`extract/`, powered by `github.com/mholt/archives` + `github.com/yeka/zip` fallback for encrypted ZIPs):
  - [x] `.zip` (standard + AES-256/ZipCrypto encrypted/password-protected)
  - [x] `.tar`, `.tar.gz`/`.tgz`, `.tar.bz2`/`.tbz2`, `.tar.xz`/`.txz`, `.tar.zst`/`.tzst`, `.tar.lz4`/`.tlz4`, `.tar.br`/`.tbr`
  - [x] `.7z` (pure-Go, password-aware) & `.rar` (pure-Go, password-aware + multi-part `.part1.rar` / `.r00` support)
  - [x] Single-file decompression (`.gz`, `.bz2`, `.xz`, `.zst`, `.lz4`, `.br`)
  - [x] Split-file joining (`.001`, `.002`, ...) with automatic chained archive extraction
  - [x] Zip-slip / path-traversal protection (`SafeJoin`) & symlink skipping on all formats
  - [x] Saved password list auto-try + per-task password override
  - [x] Options: auto-extract on complete, extract into subfolder, delete archive files after verified extraction, overwrite policy
- [x] Daemon & RPC integration (`rpc/extract.go`, `rpc/server.go`):
  - [x] `gdl.getExtractConfig`, `gdl.setExtractConfig`, `gdl.extractTask`
  - [x] Automatic hook on download completion + WebSocket events (`gdl.onExtractStart`, `gdl.onExtractComplete`, `gdl.onExtractError`)
  - [x] SQLite persistence of extractor settings & password list
- [x] Web UI integration (`ui/`):
  - [x] Settings → **Archive Extractor** panel (toggle, subfolder, delete-after-extract, overwrite, password list)
  - [x] Manual "Extract" action on completed archive tasks
- [x] Tests: `go test -race ./extract ./rpc`, `go test -race .`, `bun run build`, `make build`

---

## Phase 2 — Media Playlists, Channels & Subtitles (`media/`, `rpc/`, `ui/`, `extension/`)
- [x] Playlist & channel inspection (`--flat-playlist` via `yt-dlp`) returning selectable item list with titles, durations, thumbnails
- [x] Batch-queue selected playlist items as a grouped download package
- [x] Subtitle track discovery & sidecar `.srt` / `.vtt` download + optional thumbnail download
- [x] Web UI playlist/subtitle picker UI
- [x] Tests: `go test -race ./media ./rpc` + `(cd ui && bun run build)`

---

## Phase 3 — Packages, LinkGrabber Staging, Packagizer & Containers (`linkgrabber/`, `packagizer/`)
- [x] **Packages**: `packageId` / `packageName` grouping in `Manager` + SQLite migration v6 + batch package RPC controls (`gdl.pausePackage`, `gdl.resumePackage`, `gdl.removePackage`)
- [x] **LinkGrabber staging area**:
  - [x] `gdl.grabLinks`, `gdl.listGrabbed`, `gdl.updateGrabbed`, `gdl.removeGrabbed`, `gdl.confirmGrabbed`, `gdl.clearGrabbed`
  - [x] Pre-queue online/offline check + `HEAD` size/filename probe + deduplication + regex/size/extension filter
  - [x] Link-protector / pastebin / redirect-chain unwrapper
  - [x] Web UI **LinkGrabber** tab (`/linkgrabber`)
- [x] **Packagizer rules**: Regex rules on URL / source URL / filename → auto-set dir, package name, category, split, filename rewrite (with `$1` capture groups) + Web UI settings panel
- [x] **Link containers & Click'n'Load**:
  - [x] `.dlc`, `.ccf`, `.rsdf` container import (`gdl.importContainer`)
  - [x] Click'n'Load HTTP endpoint (`/jdcheck.js`, `/flash/add`, `/flash/addcrypted2` AES-128-CBC + JS key extraction)
- [x] Tests: unit & race tests for packages, LinkGrabber, Packagizer, containers, SQLite migration v6, and UI build

---

## Phase 4 — Filehoster Plugins, Debrid & Account Manager (`hoster/`)
- [x] Pluggable pure-Go hoster resolver registry (`hoster.Service.Resolve`, `gdl.listHosters`, `gdl.resolveHoster`)
- [x] Built-in hosters:
  - [x] Mega.nz (public files + pure-Go AES-128-CBC attribute decryption & AES-128-CTR stream decryption)
  - [x] MediaFire, Gofile, Pixeldrain, Buzzheavier, 1Fichier
  - [x] Google Drive (large-file virus-scan `confirm=t` bypass)
  - [x] Dropbox (`dl=1`), GitHub Releases (asset enumeration)
- [x] **Debrid / Multi-Hoster APIs**: Real-Debrid, AllDebrid, TorBox, Premiumize (link unrestrict + account verification/quota)
- [x] **Account Manager**: Per-host credentials / API keys / cookies stored in SQLite (masked over RPC), account verification & quota status (`gdl.listAccounts`, `gdl.saveAccount`, `gdl.deleteAccount`, `gdl.verifyAccount`), Web UI **Accounts & Debrid** settings tab
- [x] Tests: httptest-backed resolver, Mega decryption, Debrid API, Account Manager & RPC tests + UI build

---

## Phase 5 — Bandwidth Scheduler, Event Hooks & Proxy Pools (`scheduler/`, `events/`, `proxy/`)
- [x] **Bandwidth & Queue Scheduler**: Time-of-day / day-of-week speed limits (including overnight windows) and scheduled pause/resume windows (SQLite persisted + Web UI schedule editor)
- [x] **Event Hooks & Webhooks**: Configurable shell commands & HTTP webhooks on `onTaskComplete`, `onPackageComplete`, `onExtractComplete`, `onError`, and `onQueueEmpty` (with live test trigger)
- [x] **Proxy Pools & Rotation**: Named HTTP/HTTPS/SOCKS5 proxies with per-domain routing, round-robin rotation, credential masking, and automatic failover
- [x] Tests: scheduler window/priority tests, event hook webhook/command tests, proxy routing/failover tests, RPC tests & UI build

---

## Phase 6 — OS Clipboard Monitor & Remote Access
- [x] Opt-in desktop clipboard observer (`clipboard/`, `--watch-clipboard`) feeding matched URLs into LinkGrabber (zero-CGO: `wl-paste`/`xclip`/`xsel`/`pbpaste`/PowerShell) + `--cnl-listen` Click'n'Load v2 CLI listener
- [x] Remote access documentation (`docs/REMOTE_ACCESS.md`: Tailscale/WireGuard, Caddy & Nginx reverse proxy with WebSockets, desktop convenience flags, multi-profile RPC)
- [x] End-to-end verification & full regression suite (`go test -tags sqlite -race ./...`, `(cd ui && bun run build)`, `make build`)

---

## Verification Log
- **2026-12-25 — Phase 1 (Post-Download Auto-Extraction)**
  - `go test -race -v ./extract` — **8/8 PASS** (zip + delete-after-extract, AES-256 encrypted zip + password list auto-try, Zip-Slip rejection, `.tar.gz`/`.tar.xz`/`.tar.zst`, single-file `.gz`/`.zst` decompression, `.001` split-file chained zip extraction, options round-trip, format/secondary-part detection)
  - `go test -race -v ./rpc` — **20/20 PASS** (including `TestExtractRPC_ConfigRoundTrip` and `TestExtractRPC_AutoAndManualExtract`)
  - `go test -race .` — **PASS**
  - `(cd ui && bun run build)` — **PASS** (`vite build`, exit 0)
  - `make build` (`CGO_ENABLED=0 -tags sqlite`) — **PASS** (`bin/gdl`, exit 0)
- **2026-12-25 — Phase 2 (Media Playlists, Channels & Subtitles)**
  - `go test -race -v ./media ./rpc` — **9/9 media PASS**, **21/21 rpc PASS** (subtitle track extraction preferring `.srt > .vtt > .ttml > .srv3`, `--flat-playlist` JSON parsing + YouTube URL normalization, sidecar subtitle & thumbnail downloads, `gdl.inspectPlaylist`, `gdl.addPlaylist`, `gdl.addMedia` sidecars)
  - `(cd ui && bun run build)` — **PASS** (`vite build`, exit 0)
- **2026-12-25 — Phase 3 (Packages, LinkGrabber, Packagizer & Containers)**
  - `go test -tags sqlite -race -v ./packagizer ./linkgrabber ./store ./rpc` — **PASS** (2/2 packagizer, 2/2 linkgrabber, 7/7 store including migration v6, 22/22 rpc including `TestLinkGrabberAndPackagizerRPC` & Click'n'Load `addcrypted2`)
  - `(cd ui && bun run build)` — **PASS** (`vite build`, exit 0)
- **2026-12-25 — Phase 4 (Filehoster Plugins, Debrid & Account Manager)**
  - `go test -race -v ./hoster ./rpc` — **PASS** (3/3 hoster: Mega key/attr/CTR decrypt, GDrive/Dropbox/GitHub/Pixeldrain, Real-Debrid/AllDebrid/TorBox/Premiumize & AccountManager; 23/23 rpc including `TestHosterAndAccountRPC`)
  - `(cd ui && bun run build)` — **PASS** (`vite build`, exit 0)
- **2026-12-25 — Phase 5 (Bandwidth Scheduler, Event Hooks & Proxy Pools)**
  - `go test -race -v ./scheduler ./events ./proxy ./rpc` — **PASS** (scheduler overnight/day/priority windows, events HTTP webhook + shell command + `TestHook`, proxy domain routing + round-robin + failover + password masking, 24/24 rpc including `TestAutomationRPC`)
  - `(cd ui && bun run build)` — **PASS** (`vite build`, exit 0)
- **2026-12-25 — Phase 6 (OS Clipboard Monitor, Click'n'Load CLI, Remote Access & Final Verification)**
  - `go test -tags sqlite -race ./...` — **ALL PACKAGES PASS** (`gdl`, `bt`, `checksum`, `clipboard`, `cmd/gdl`, `compat`, `engine`, `events`, `extract`, `hoster`, `linkgrabber`, `media`, `packagizer`, `protocol`, `proxy`, `ratelimit`, `rpc`, `scheduler`, `state`, `store`)
  - `(cd ui && bun run build)` — **PASS** (`vite build`, exit 0)
  - `make build` (`CGO_ENABLED=0 -tags sqlite`) — **PASS** (`bin/gdl` built & verified with `--watch-clipboard` and `--cnl-listen`)
- **2026-12-25 — End-to-End Wiring, Web UI Package Groups & Browser Extension Parity**
  - Auto-wired hoster/Debrid resolution (`hoster.Service.ShouldAutoResolve`) + post-download Mega.nz AES-128-CTR decryption (`hoster.DecryptMegaFile`) into `gdl.addUri`, `gdl.confirmGrabbed`, and `onExtractTaskEvent` (runs before auto-extract).
  - Multi-part archive wait-for-all-parts synchronization in `rpc/extract.go` (waits until all sibling tasks in `PackageID` complete, deduplicated).
  - Closed Proxy Pool (`Select` in `gdl.addUri` & `gdl.confirmGrabbed`; `ReportSuccess`/`ReportFailure` on download complete/error) & Packagizer (`Apply` in `gdl.addUri`) feedback loops.
  - Web UI collapsible Package Groups (`PackageGroupList.tsx`, `ActivePage.tsx`, `WaitingPage.tsx`, `HistoryPage.tsx`) with combined progress, aggregate speed/ETA, and batch Pause/Resume/Remove controls.
  - Browser Extension parity (`grabLinks`, `listGrabbed`, `inspectPlaylist`, `addPlaylist` RPCs; "Send to gdl LinkGrabber" context menu; popup quick Grab button & playlist inspector/queue).
  - `go test -tags sqlite -race ./...` — **ALL PACKAGES PASS** (including 4 new end-to-end tests in `rpc/pipeline_test.go`)
  - `(cd ui && bun run build)` — **PASS** (`vite build`, exit 0)
  - `(cd extension && bun run typecheck && bun run zip:all)` — **PASS** (Chrome MV3 & Firefox MV3 bundles built & zipped)
  - `make build` (`CGO_ENABLED=0 -tags sqlite`) — **PASS** (`bin/gdl`, exit 0)

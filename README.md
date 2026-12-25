# gdl

Fast, lightweight download engine, Go library (`github.com/divyam234/gdl`), and embedded Web UI for HTTP/HTTPS, BitTorrent/Magnet, FTP, SFTP, and Metalink — with drop-in `aria2c` compatibility.

<p align="center">
  <img src="docs/screenshots/active-dark.png" alt="gdl Web UI — Active Transfers" width="100%" />
</p>

## Highlights

- **High-throughput segmented HTTP/FTP engine**: Work-stealing dynamic tail-splitting, single-RTT GET probing, adaptive EWMA mirror hedging, `fallocate` + coalesced `pwrite64` I/O, and hardware-accelerated checksum verification.
- **Pure-Go, zero-dependency BitTorrent & Magnet engine**: Full BEP 3/5/6/9/10/11/14/15/19/23 support (HTTP/HTTPS & UDP trackers, DHT, PEX, LPD, `ut_metadata`, WebSeeds, selective file download, fast-resume, seeding ratio/time limits, O(1) sampled rarest-first scheduling, adaptive pipelining up to 384 blocks/peer, and lock-free parallel `pwrite64` I/O).
- **Embedded Web UI & JSON-RPC 2.0**: Single static binary serving a real-time dashboard (live throughput sparklines, work-stealing segment heatmaps, torrent peer/tracker/piece-map/file-selection views, adaptive mirror diagnostics, categories, parameter editing, 4 dark/light themes, collapsible sidebar, and mobile overlay navigation).
- **SQLite persistence (opt-out)**: Daemon state, queue history, settings, and download categories persist in SQLite by default (`-tags sqlite`), with `--no-persist` / `--in-memory` to run purely in memory and zero SQLite dependency for Go library consumers.
- **Drop-in `aria2c` compatibility**: Supports `aria2c` CLI flags (including BitTorrent flags, `--select-file`, `--seed-ratio`, `--seed-time`, `--bt-max-peers`, `--listen-port`, `--enable-dht`), `aria2.conf`, `-i` batch files, `-P` parameterized URIs, `.gdl` / `.aria2` resume control files, lifecycle hooks, exit codes, and JSON-RPC 2.0 (`aria2.addTorrent`, `aria2.getPeers`, etc.) over HTTP & WebSocket.
- **Cross-browser MV3 extension (Chromium & Firefox)**: Fail-open download interception, full cookie/CHIPS/`Authorization` header forwarding, native `gdl` category routing, batch link grabber, multi-server profiles, and a live queue popup pre-configured for `127.0.0.1:6800`.
- **YouTube & 1,800+ media sites (`yt-dlp` + pure-Go remuxer)**: Inspect formats via `yt-dlp`, download video/audio tracks directly through `gdl`'s multi-connection engine, and remux MP4, fMP4, and WebM in pure Go with zero `ffmpeg` dependency — presented as a single unified download entry with one-click SHA-256-verified `yt-dlp` installation.

## Web UI Showcase

| Download Detail & Segment Map | Engine Telemetry & Diagnostics |
| :---: | :---: |
| ![Download Detail](docs/screenshots/detail-dark.png) | ![Engine Telemetry](docs/screenshots/telemetry-dark.png) |

## Benchmarks (`make bench-large`, 1.24 GiB – 6.20 GiB)

Head-to-head on live multi-gigabyte Linux ISOs (`-x16 -s16 -k1M --file-allocation=falloc`, resolved to identical mirrors, alternating rounds, SHA-256 verified):

> **Test Environment:** 12-core ARM64 (Neoverse-N1), 24 GiB RAM, ext4, Linux 7.3.9 (NixOS), 2.5 Gbps network, Go 1.27.4 (`linux/arm64`) vs. `aria2c 1.37.0`.

| Benchmark | `aria2c 1.37.0` | `gdl` | Speedup | Peak RSS (`aria2c` / `gdl`) | CPU Time (`aria2c` / `gdl`) |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 1. Arch Linux ISO 1.24 GiB (`archlinux-x86_64.iso`) | 10.97s (115.9 MiB/s) | **5.40s (235.4 MiB/s)** | **2.03x faster** | 36.5 MiB / **29.2 MiB** | 6.41s (58%) / **4.97s (92%)** (**22% less**) |
| 2. Fedora 41 Workstation ISO 2.29 GiB | 23.77s (98.6 MiB/s) | **14.39s (163.0 MiB/s)** | **1.65x faster** | 36.7 MiB / **31.0 MiB** | 15.17s (64%) / **13.18s (92%)** (**13% less**) |
| 3. Ubuntu 24.04.5 Server ISO 3.80 GiB | 35.24s (110.4 MiB/s) | **19.03s (204.5 MiB/s)** | **1.85x faster** | 36.8 MiB / **32.0 MiB** | 18.91s (54%) / **17.00s (89%)** (**10% less**) |
| 4. Ubuntu 24.04.4 Desktop ISO 6.20 GiB | 74.46s (85.2 MiB/s) | **28.28s (224.4 MiB/s)** | **2.63x faster** | 42.3 MiB / **32.0 MiB** | 41.92s (56%) / **25.24s (89%)** (**40% less**) |
| 5. Resume 50% of 1.24 GiB (Arch ISO, `-c -x16 -s16`) | 6.38s (99.6 MiB/s) | **2.89s (219.6 MiB/s)** | **2.21x faster** | 38.8 MiB / **32.3 MiB** | 3.57s (56%) / **2.72s (94%)** (**24% less**) |

> Higher instantaneous CPU% on `gdl` reflects finishing the same transfer in roughly half the wall-clock time; **total CPU time** and **Peak RSS** are strictly lower on all 5/5 benchmarks (up to **40% less CPU** on the 6.20 GiB ISO).

### BitTorrent & Magnet Benchmarks (Real-World 4.08 GB Swarm)

Head-to-head against `aria2c 1.37.0` (`--seed-time=0 --file-allocation=falloc`, Linux/arm64, official Ubuntu 24.04.5 Server ISO 4.08 GB / 3.80 GiB, SHA-256 verified):

| Benchmark | `aria2c 1.37.0` | `gdl` | Speedup | Peak RSS (`aria2c` / `gdl`) |
| :--- | :--- | :--- | :--- | :--- |
| 1. Ubuntu 24.04.5 Server ISO 4.08 GB (`.torrent`, live WAN swarm) | 84.70s (45.9 MiB/s) | **58.62s (66.4 MiB/s)** | **1.44x faster** | 37.0 MiB / **35.8 MiB** |
| 2. Ubuntu 24.04.5 Server ISO 4.08 GB (`magnet:` + BEP 9 metadata, live WAN swarm) | 53.59s (72.6 MiB/s) | **47.53s (81.9 MiB/s)** | **1.13x faster** | 39.2 MiB / **35.6 MiB** |

## Quick Start

### Build

```bash
make build-ui   # Build the embedded React Web UI
make build      # Build static bin/gdl with SQLite persistence
make build-ext  # Build Chromium + Firefox MV3 browser extensions
make zip-ext    # Package extension .zip archives into extension/.output/
```

### CLI

```bash
# Multi-connection segmented download with resume and SHA-256 verification
gdl -x16 -s16 -k1M -c --checksum=sha-256=<hex> -d ./downloads -o file.iso https://example.com/file.iso

# Adaptive multi-mirror download
gdl -x8 -s16 --uri-selector=adaptive https://mirror1.example.com/a.tar.gz https://mirror2.example.com/a.tar.gz

# Batch input file (-i) with 16 concurrent downloads
gdl -j16 -i urls.txt

# BitTorrent (.torrent file or magnet: URI) with selective file download
gdl -d ./downloads --seed-ratio=0.0 --seed-time=0 ubuntu-24.04.5-live-server-amd64.iso.torrent
gdl -d ./downloads --select-file=1,3-5 "magnet:?xt=urn:btih:..."
```

### Daemon & Web UI

```bash
# Local Web UI + JSON-RPC 2.0 on http://127.0.0.1:6800 (SQLite persistence enabled)
gdl --enable-rpc --rpc-listen-port=6800

# Listen on all interfaces with an RPC secret
gdl --enable-rpc --rpc-listen-all=true --rpc-listen-port=6800 --rpc-secret=mysecret

# Run strictly in-memory without touching SQLite
gdl --enable-rpc --no-persist --rpc-listen-port=6800
```

### Browser Extension (Chromium & Firefox)

Pre-built extension bundles (`gdl-extension-*-chrome.zip` and `gdl-extension-*-firefox.zip`) are attached to every GitHub Release, or you can build them locally with `make build-ext`.

1. **Start the `gdl` RPC daemon** (the extension connects to `http://127.0.0.1:6800/jsonrpc` automatically):
   ```bash
   gdl --enable-rpc --rpc-listen-port=6800
   ```
2. **Load the extension**:
   - **Chromium (Chrome, Brave, Edge, Vivaldi, Opera)**: Unzip `gdl-extension-*-chrome.zip` (or use `extension/.output/chrome-mv3`), open `chrome://extensions`, enable **Developer mode**, click **Load unpacked**, and select the folder.
   - **Firefox**: Unzip `gdl-extension-*-firefox.zip` (or use `extension/.output/firefox-mv3`), open `about:debugging#/runtime/this-firefox`, click **Load Temporary Add-on…**, and select `manifest.json`.
3. **Optional settings**: Click the extension icon → gear button to configure `--rpc-secret`, Basic Auth, remote NAS/seedbox profiles, capture mode (**Instant** vs. **Prompt**), minimum file size threshold, or domain/extension filters. On Chromium, enable **Allow in Incognito** in `chrome://extensions` if you want private-window cookies forwarded.

### Media Downloads (YouTube & 1,800+ Sites)

`gdl` integrates with `yt-dlp` as a lightweight link/format extractor while handling all actual transfers and container remuxing itself:

1. **Enable & install `yt-dlp`**: Open the Web UI → **Settings → Media Extractor**, toggle it on, and either click **Install / Update yt-dlp** (downloads the official standalone binary for Linux, macOS, or Windows with SHA-256 verification) or point it to an existing `yt-dlp` on your `PATH`.
2. **Download from anywhere**:
   - **Web UI**: Paste any YouTube or supported media URL into **Add Download** to inspect available video+audio and audio-only formats and pick a quality.
   - **YouTube**: The browser extension injects a native-styled **gdl** download button and quality menu directly into YouTube's video action bar.
   - **Other supported sites**: Opening the extension popup on any site supported by your installed `yt-dlp` automatically shows a **Grab Media** banner.
3. **Single-entry pure-Go remuxing**: Adaptive streams (e.g. 1080p/1440p/4K video + audio) download concurrently through `gdl`, merge into a single `.mp4` or `.webm` file using the built-in pure-Go remuxer (MP4, fMP4, WebM — no `ffmpeg` required), and appear as one unified entry in Active and History.

> **Tip for YouTube**: Having a JavaScript runtime (`deno`, `node`, `bun`, or `quickjs`) on your `PATH` is recommended so `yt-dlp` can solve YouTube's JS challenges for all HD/4K formats; `gdl` detects and passes it to `yt-dlp` automatically.

## Go Library

```bash
go get github.com/divyam234/gdl
```

### One-Liner Download

```go
res, err := gdl.Download(ctx, "https://example.com/archive.tar.zst", "/tmp/archive.tar.zst",
	gdl.WithConnections(16),
	gdl.WithContinue(true),
	gdl.WithChecksum("sha-256=..."),
	gdl.WithProgressFunc(func(p gdl.Progress) {
		fmt.Printf("%.1f MiB/s\n", p.Speed/(1<<20))
	}),
)
```

### Managed Queue & Streaming

```go
cfg := gdl.DefaultConfig()
cfg.MaxConcurrent = 8
cfg.GlobalRateLimit = 50 << 20 // 50 MiB/s
cfg.Hooks = gdl.Hooks{
	OnComplete: func(gid string, res *gdl.Result) {
		fmt.Printf("[%s] saved %s\n", gid, res.OutPath)
	},
}

client, err := gdl.NewClient(cfg)
if err != nil {
	panic(err)
}
mgr := gdl.NewManager(client)
defer mgr.Shutdown()

task, _ := mgr.AddURL("https://example.com/big.bin",
	gdl.WithMirrors("https://mirror.example.com/big.bin"),
	gdl.WithDir("./out"),
	gdl.WithConnections(16),
)
res, err := task.Wait(ctx)

// Or stream directly without writing to disk
stream, err := client.OpenStream(ctx, "https://example.com/data.json")
defer stream.Close()
```

### Embeddable JSON-RPC 2.0 Server

```go
rpcServer := rpc.NewServer(mgr, rpc.Options{
	Secret:         "mysecret",
	AllowOriginAll: true,
})
http.Handle("/jsonrpc", rpcServer)
```

## Development & Testing

```bash
make test         # Go unit & race tests (default + -tags sqlite)
make test-e2e     # Playwright desktop + mobile E2E suite via flake.nix
make bench-large  # Multi-gigabyte live ISO benchmark suite
```

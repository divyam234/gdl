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

## Web UI Showcase

| Download Detail & Segment Map | Engine Telemetry & Diagnostics |
| :---: | :---: |
| ![Download Detail](docs/screenshots/detail-dark.png) | ![Engine Telemetry](docs/screenshots/telemetry-dark.png) |

## Benchmarks (`make bench-large`, 1.24 GiB – 6.20 GiB)

Head-to-head on live multi-gigabyte Linux ISOs (`-x16 -s16 -k1M --file-allocation=falloc`, Linux/arm64, resolved to identical mirrors, alternating rounds, SHA-256 verified):

| Benchmark | `aria2c 1.37.0` | `gdl` | Speedup | Peak RSS (`aria2c` / `gdl`) | CPU Time (`aria2c` / `gdl`) |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 1. Arch Linux ISO 1.24 GiB (`archlinux-x86_64.iso`) | 13.34s (95.3 MiB/s) | **7.26s (175.0 MiB/s)** | **1.84x faster** | 38.5 MiB / **15.0 MiB** | 7.37s (55%) / **6.40s (88%)** (**13% less**) |
| 2. Fedora 41 Workstation ISO 2.29 GiB | 24.82s (94.5 MiB/s) | **14.79s (158.5 MiB/s)** | **1.68x faster** | 36.8 MiB / **28.7 MiB** | 15.86s (64%) / **13.42s (91%)** (**15% less**) |
| 3. Ubuntu 24.04.5 Server ISO 3.80 GiB | 52.84s (73.6 MiB/s) | **28.56s (136.2 MiB/s)** | **1.85x faster** | 38.0 MiB / **15.8 MiB** | 28.92s (55%) / **22.19s (78%)** (**23% less**) |
| 4. Ubuntu 24.04.4 Desktop ISO 6.20 GiB | 97.53s (65.1 MiB/s) | **34.29s (185.1 MiB/s)** | **2.84x faster** | 38.7 MiB / **15.4 MiB** | 47.39s (49%) / **28.90s (84%)** (**39% less**) |
| 5. Resume 50% of 1.24 GiB (Arch ISO, `-c -x16 -s16`) | 6.45s (98.6 MiB/s) | **3.21s (197.8 MiB/s)** | **2.01x faster** | 38.8 MiB / **15.0 MiB** | 3.67s (57%) / **3.00s (94%)** (**18% less**) |

> Higher instantaneous CPU% on `gdl` reflects finishing the same transfer in roughly half the wall-clock time; **total CPU time** and **Peak RSS** are strictly lower on all 5/5 benchmarks (up to **39% less CPU** on the 6.20 GiB ISO).

### BitTorrent & Magnet Benchmarks (Real-World 4.08 GB Swarm & Local Swarm)

Head-to-head against `aria2c 1.37.0` (`--seed-time=0`, Linux/arm64, official Ubuntu 24.04.5 Server ISO 4.08 GB / 3.80 GiB, SHA-256 verified):

| Benchmark | `aria2c 1.37.0` | `gdl` | Speedup | Peak RSS (`aria2c` / `gdl`) |
| :--- | :--- | :--- | :--- | :--- |
| 1. Ubuntu 24.04.5 Server ISO 4.08 GB (`.torrent`, live WAN swarm) | 37.97s (102.5 MiB/s) | **23.50s (165.9 MiB/s)** | **1.62x faster** | 39.5 MiB / 80.3 MiB |
| 2. Ubuntu 24.04.5 Server ISO 4.08 GB (`magnet:` + BEP 9 metadata, live WAN swarm) | 48.84s (79.7 MiB/s) | **32.02s (121.6 MiB/s)** | **1.53x faster** | 41.3 MiB / 83.8 MiB |
| 3. Local 4-seeder 128 MiB swarm (3-run avg) | 4.67s (27.4 MiB/s) | **0.79s (162.5 MiB/s)** | **5.9x faster** | — |

## Quick Start

### Build

```bash
make build-ui   # Build the embedded React Web UI
make build      # Build static bin/gdl with SQLite persistence
```

### CLI

```bash
# Multi-connection segmented download with resume and SHA-256 verification
./bin/gdl -x16 -s16 -k1M -c --checksum=sha-256=<hex> -d ./downloads -o file.iso https://example.com/file.iso

# Adaptive multi-mirror download
./bin/gdl -x8 -s16 --uri-selector=adaptive https://mirror1.example.com/a.tar.gz https://mirror2.example.com/a.tar.gz

# Batch input file (-i) with 16 concurrent downloads
./bin/gdl -j16 -i urls.txt

# BitTorrent (.torrent file or magnet: URI) with selective file download
./bin/gdl -d ./downloads --seed-ratio=0.0 --seed-time=0 ubuntu-24.04.5-live-server-amd64.iso.torrent
./bin/gdl -d ./downloads --select-file=1,3-5 "magnet:?xt=urn:btih:..."
```

### Daemon & Web UI

```bash
# Local Web UI + JSON-RPC 2.0 on http://127.0.0.1:6800 (SQLite persistence enabled)
./bin/gdl --enable-rpc --rpc-listen-port=6800

# Listen on all interfaces with an RPC secret
./bin/gdl --enable-rpc --rpc-listen-all=true --rpc-listen-port=6800 --rpc-secret=mysecret

# Run strictly in-memory without touching SQLite
./bin/gdl --enable-rpc --no-persist --rpc-listen-port=6800
```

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

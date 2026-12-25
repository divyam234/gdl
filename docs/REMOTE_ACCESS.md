# Remote Access & Headless Deployment Guide

`gdl` serves both its embedded Web UI and aria2c-compatible JSON-RPC 2.0 API (HTTP + WebSocket) from a single binary on port `6800` by default.

## 1. Recommended: Private Tailscale / WireGuard Mesh

Bind `gdl` to your Tailscale IP (or `0.0.0.0` behind Tailscale ACLs) with an RPC secret:

```bash
gdl --enable-rpc \
  --rpc-listen-all=true \
  --rpc-listen-port=6800 \
  --rpc-secret="your-long-random-token" \
  --dir=/srv/downloads
```

Then open `http://<tailscale-hostname>:6800` from any phone, laptop, or browser extension and enter `your-long-random-token` in **Settings → RPC & Auth**.

## 2. Reverse Proxy with HTTPS & WebSockets (Caddy)

Caddy automatically provisions TLS certificates and proxies both HTTP and WebSocket upgrades on `/jsonrpc`:

```caddyfile
dl.example.com {
    reverse_proxy 127.0.0.1:6800
}
```

Start `gdl` bound strictly to localhost:

```bash
gdl --enable-rpc \
  --rpc-listen-port=6800 \
  --rpc-secret="your-long-random-token" \
  --rpc-allow-origin-all=false
```

## 3. Reverse Proxy with Nginx

```nginx
server {
    listen 443 ssl http2;
    server_name dl.example.com;

    location / {
        proxy_pass http://127.0.0.1:6800;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

## 4. Desktop Convenience Flags

- **Clipboard Observer (`--watch-clipboard`)**: Polls the OS clipboard (`wl-paste`, `xclip`, `xsel`, `pbpaste`, or PowerShell) and feeds copied HTTP/HTTPS/magnet links directly into the LinkGrabber staging queue.
- **Click'n'Load Listener (`--cnl-listen=127.0.0.1:9666`)**: Exposes the JDownloader-compatible Click'n'Load HTTP endpoint (`/jdcheck.js`, `/flash/add`, `/flash/addcrypted2`) on port `9666` so "Click'n'Load" buttons in your browser send encrypted link packages straight into `gdl`'s LinkGrabber.

```bash
gdl --enable-rpc --watch-clipboard --cnl-listen=127.0.0.1:9666
```

## 5. Multi-Profile & Browser Extension

- The Web UI stores its active RPC endpoint and secret in `localStorage` under **Settings → RPC & Auth**, so you can point a single browser at a local daemon (`http://127.0.0.1:6800/jsonrpc`) or a remote seedbox (`https://dl.example.com/jsonrpc`).
- The companion browser extension (`extension/`) automatically sends intercepted downloads and media URLs to whichever RPC endpoint and secret you configure in its popup.

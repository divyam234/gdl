import { spawn } from "node:child_process";
import { mkdirSync } from "node:fs";
import path from "node:path";
import { chromium } from "@playwright/test";

const REPO_ROOT = path.resolve(import.meta.dir, "../..");
const OUT_DIR = path.join(REPO_ROOT, "docs/screenshots");
const PORT = 16889;
const BASE_URL = `http://127.0.0.1:${PORT}`;

mkdirSync(OUT_DIR, { recursive: true });

const CATEGORIES = [
  { name: "ISOs", dir: "/downloads/isos", color: "#60A5FA" },
  { name: "Models", dir: "/downloads/models", color: "#A78BFA" },
  { name: "Archives", dir: "/downloads/archives", color: "#34D399" },
  { name: "Media", dir: "/downloads/media", color: "#F59E0B" },
];

const ACTIVE_TASKS = [
  {
    gid: "gdl0000000000001",
    status: "active",
    totalLength: String(3_800_000_000),
    completedLength: String(2_622_000_000),
    uploadLength: "0",
    downloadSpeed: String(118_400_000),
    uploadSpeed: "0",
    connections: "16",
    dir: "/downloads/isos",
    category: "ISOs",
    files: [
      {
        index: "1",
        path: "/downloads/isos/ubuntu-24.04.5-live-server-amd64.iso",
        length: String(3_800_000_000),
        completedLength: String(2_622_000_000),
        selected: "true",
        uris: [
          {
            uri: "https://releases.ubuntu.com/24.04/ubuntu-24.04.5-live-server-amd64.iso",
            status: "used",
          },
          {
            uri: "https://mirror.hetzner.com/ubuntu/releases/24.04/ubuntu-24.04.5-live-server-amd64.iso",
            status: "used",
          },
          {
            uri: "https://mirrors.edge.kernel.org/ubuntu-releases/24.04/ubuntu-24.04.5-live-server-amd64.iso",
            status: "waiting",
          },
        ],
      },
    ],
  },
  {
    gid: "gdl0000000000002",
    status: "active",
    totalLength: String(19_850_000_000),
    completedLength: String(8_337_000_000),
    uploadLength: "0",
    downloadSpeed: String(74_200_000),
    uploadSpeed: "0",
    connections: "12",
    dir: "/downloads/models",
    category: "Models",
    files: [
      {
        index: "1",
        path: "/downloads/models/qwen2.5-coder-32b-instruct-q4_k_m.gguf",
        length: String(19_850_000_000),
        completedLength: String(8_337_000_000),
        selected: "true",
        uris: [
          {
            uri: "https://huggingface.co/Qwen/Qwen2.5-Coder-32B-Instruct-GGUF/resolve/main/qwen2.5-coder-32b-instruct-q4_k_m.gguf",
            status: "used",
          },
        ],
      },
    ],
  },
  {
    gid: "gdl0000000000003",
    status: "active",
    totalLength: String(147_850_000),
    completedLength: String(131_586_500),
    uploadLength: "0",
    downloadSpeed: String(36_100_000),
    uploadSpeed: "0",
    connections: "8",
    dir: "/downloads/archives",
    category: "Archives",
    files: [
      {
        index: "1",
        path: "/downloads/archives/linux-6.12.1.tar.xz",
        length: String(147_850_000),
        completedLength: String(131_586_500),
        selected: "true",
        uris: [
          {
            uri: "https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-6.12.1.tar.xz",
            status: "used",
          },
        ],
      },
    ],
  },
];

const WAITING_TASKS = [
  {
    gid: "gdl0000000000004",
    status: "paused",
    totalLength: String(2_459_000_000),
    completedLength: String(1_045_000_000),
    uploadLength: "0",
    downloadSpeed: "0",
    uploadSpeed: "0",
    connections: "0",
    dir: "/downloads/isos",
    category: "ISOs",
    files: [
      {
        index: "1",
        path: "/downloads/isos/Fedora-Workstation-Live-x86_64-41-1.4.iso",
        length: String(2_459_000_000),
        completedLength: String(1_045_000_000),
        selected: "true",
        uris: [
          {
            uri: "https://download.fedoraproject.org/pub/fedora/linux/releases/41/Workstation/x86_64/iso/Fedora-Workstation-Live-x86_64-41-1.4.iso",
            status: "waiting",
          },
        ],
      },
    ],
  },
];

const STOPPED_TASKS = [
  {
    gid: "gdl0000000000005",
    status: "complete",
    totalLength: String(1_331_000_000),
    completedLength: String(1_331_000_000),
    uploadLength: "0",
    downloadSpeed: "0",
    uploadSpeed: "0",
    connections: "0",
    dir: "/downloads/isos",
    category: "ISOs",
    files: [
      {
        index: "1",
        path: "/downloads/isos/archlinux-2025.02.01-x86_64.iso",
        length: String(1_331_000_000),
        completedLength: String(1_331_000_000),
        selected: "true",
        uris: [
          {
            uri: "https://geo.mirror.pkgbuild.com/iso/latest/archlinux-x86_64.iso",
            status: "used",
          },
        ],
      },
    ],
  },
  {
    gid: "gdl0000000000006",
    status: "complete",
    totalLength: String(74_450_000),
    completedLength: String(74_450_000),
    uploadLength: "0",
    downloadSpeed: "0",
    uploadSpeed: "0",
    connections: "0",
    dir: "/downloads/archives",
    category: "Archives",
    files: [
      {
        index: "1",
        path: "/downloads/archives/go1.24.0.linux-arm64.tar.gz",
        length: String(74_450_000),
        completedLength: String(74_450_000),
        selected: "true",
        uris: [
          {
            uri: "https://dl.google.com/go/go1.24.0.linux-arm64.tar.gz",
            status: "used",
          },
        ],
      },
    ],
  },
];

// Build a realistic 64-block work-stealing segment map
const SEGMENTS = Array.from({ length: 64 }, (_, i) => {
  let status: "completed" | "active" | "pending" = "pending";
  if (i < 38 || (i >= 44 && i <= 49) || (i >= 54 && i <= 56)) {
    status = "completed";
  } else if (
    i === 38 ||
    i === 39 ||
    i === 40 ||
    i === 41 ||
    i === 50 ||
    i === 51 ||
    i === 57 ||
    i === 60
  ) {
    status = "active";
  }
  const blockSize = Math.floor(3_800_000_000 / 64);
  return {
    index: i,
    start: i * blockSize,
    end: (i + 1) * blockSize - 1,
    status,
  };
});

const TASK_DETAIL = {
  gid: "gdl0000000000001",
  status: "active",
  uris: [
    "https://releases.ubuntu.com/24.04/ubuntu-24.04.5-live-server-amd64.iso",
    "https://mirror.hetzner.com/ubuntu/releases/24.04/ubuntu-24.04.5-live-server-amd64.iso",
    "https://mirrors.edge.kernel.org/ubuntu-releases/24.04/ubuntu-24.04.5-live-server-amd64.iso",
  ],
  dir: "/downloads/isos",
  out: "ubuntu-24.04.5-live-server-amd64.iso",
  outPath: "/downloads/isos/ubuntu-24.04.5-live-server-amd64.iso",
  totalLength: 3_800_000_000,
  completedLength: 2_622_000_000,
  downloadSpeed: 118_400_000,
  connections: 16,
  split: 16,
  maxConnPerServer: 16,
  category: "ISOs",
  minSplitSize: 1_048_576,
  checksum: "sha-256=e240e4b801f7bb68c20d1356b60968ad0c33a41d00d828e74ceb3364a0317be9",
  resumed: true,
  segments: SEGMENTS,
  mirrors: [
    {
      URI: "https://releases.ubuntu.com/24.04/ubuntu-24.04.5-live-server-amd64.iso",
      ActiveConns: 9,
      EWMA: 68_200_000,
      BytesDone: 1_510_000_000,
      Failures: 0,
      Cooldown: false,
    },
    {
      URI: "https://mirror.hetzner.com/ubuntu/releases/24.04/ubuntu-24.04.5-live-server-amd64.iso",
      ActiveConns: 7,
      EWMA: 50_200_000,
      BytesDone: 1_112_000_000,
      Failures: 0,
      Cooldown: false,
    },
    {
      URI: "https://mirrors.edge.kernel.org/ubuntu-releases/24.04/ubuntu-24.04.5-live-server-amd64.iso",
      ActiveConns: 0,
      EWMA: 6_400_000,
      BytesDone: 48_000_000,
      Failures: 1,
      Cooldown: true,
    },
  ],
};

let tick = 0;
function getTelemetry() {
  tick++;
  const wave = Math.sin(tick * 0.6) * 14_000_000 + Math.cos(tick * 0.25) * 8_000_000;
  return {
    downloadSpeed: Math.round(228_700_000 + wave),
    numActive: ACTIVE_TASKS.length,
    numWaiting: WAITING_TASKS.length,
    numStopped: STOPPED_TASKS.length,
    memAllocBytes: 6_920_000,
    memSysBytes: 21_400_000,
    rssBytes: 15_100_000,
    goroutines: 42,
    gomaxprocs: 2,
    numCPU: 8,
    uptimeSec: 14_820 + tick,
    hostConnections: {
      "releases.ubuntu.com": 9,
      "mirror.hetzner.com": 7,
      "huggingface.co": 12,
      "cdn.kernel.org": 8,
    },
    totalConns: 36,
    persistenceMode: "sqlite",
  };
}

function handleRpc(method: string, params: unknown[]) {
  switch (method) {
    case "aria2.tellActive":
      return ACTIVE_TASKS;
    case "aria2.tellWaiting":
      return WAITING_TASKS;
    case "aria2.tellStopped":
      return STOPPED_TASKS;
    case "aria2.getGlobalStat":
      return {
        downloadSpeed: String(getTelemetry().downloadSpeed),
        uploadSpeed: "0",
        numActive: String(ACTIVE_TASKS.length),
        numWaiting: String(WAITING_TASKS.length),
        numStopped: String(STOPPED_TASKS.length),
        numStoppedTotal: String(STOPPED_TASKS.length),
      };
    case "gdl.getTelemetry":
      return getTelemetry();
    case "gdl.tellTaskDetail":
      return TASK_DETAIL;
    case "gdl.listCategories":
      return CATEGORIES;
    case "aria2.getVersion":
      return {
        version: "0.9.0",
        enabledFeatures: [
          "HTTPS",
          "HTTP/2",
          "Metalink",
          "Multi-Mirror",
          "Work-Stealing",
          "SQLite Persistence",
          "JSON-RPC 2.0",
        ],
      };
    case "aria2.getGlobalOption":
      return {
        dir: "/downloads",
        "max-concurrent-downloads": "5",
        "max-connection-per-server": "16",
        split: "16",
        "min-split-size": "1M",
        "file-allocation": "falloc",
        continue: "true",
      };
    case "aria2.getOption":
      return {
        dir: "/downloads/isos",
        out: "ubuntu-24.04.5-live-server-amd64.iso",
        split: "16",
        "max-connection-per-server": "16",
        "min-split-size": "1M",
        category: "ISOs",
      };
    default:
      return "OK";
  }
}

async function waitForServer(url: string) {
  for (let i = 0; i < 40; i++) {
    try {
      const res = await fetch(url);
      if (res.ok) return;
    } catch {
      // retry
    }
    await new Promise((r) => setTimeout(r, 150));
  }
  throw new Error(`Timed out waiting for ${url}`);
}

const server = spawn(
  path.join(REPO_ROOT, "bin/gdl"),
  ["--enable-rpc", "--no-persist", `--rpc-listen-port=${PORT}`, "-q"],
  { stdio: "ignore" },
);

try {
  await waitForServer(BASE_URL);

  const browser = await chromium.launch({
    executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH || undefined,
  });
  const context = await browser.newContext({
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 2,
  });
  const page = await context.newPage();

  await page.route("**/jsonrpc", async (route) => {
    const body = route.request().postDataJSON() as {
      id: string;
      method: string;
      params?: unknown[];
    };
    const result = handleRpc(body.method, body.params ?? []);
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ jsonrpc: "2.0", id: body.id, result }),
    });
  });

  // 1. Active Transfers (Dark — Obsidian & Glacial Sky)
  await page.goto(BASE_URL, { waitUntil: "networkidle" });
  // Let sparkline accumulate a nice wave of samples
  await page.waitForTimeout(4500);
  await page.screenshot({
    path: path.join(OUT_DIR, "active-dark.png"),
    fullPage: false,
  });

  // 2. Download Detail View (Work-Stealing Segment Map + Adaptive Mirrors)
  await page.goto(`${BASE_URL}/downloads/gdl0000000000001`, {
    waitUntil: "networkidle",
  });
  await page.waitForTimeout(800);
  await page.screenshot({
    path: path.join(OUT_DIR, "detail-dark.png"),
    fullPage: false,
  });

  // 3. Engine Telemetry & Diagnostics
  await page.goto(`${BASE_URL}/telemetry`, { waitUntil: "networkidle" });
  await page.waitForTimeout(2500);
  await page.screenshot({
    path: path.join(OUT_DIR, "telemetry-dark.png"),
    fullPage: false,
  });

  // 4. Settings & Themes (Light mode)
  await page.goto(`${BASE_URL}/settings/appearance`, {
    waitUntil: "networkidle",
  });
  await page.getByRole("button", { name: "Light", exact: true }).click();
  await page.waitForTimeout(500);
  await page.screenshot({
    path: path.join(OUT_DIR, "settings-light.png"),
    fullPage: false,
  });

  await browser.close();
  console.log("Captured 4 screenshots into docs/screenshots/");
} finally {
  server.kill("SIGTERM");
}

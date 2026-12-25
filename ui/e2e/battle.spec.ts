import crypto from "node:crypto";
import http from "node:http";
import type { AddressInfo } from "node:net";
import { expect, test } from "@playwright/test";

let fileServer: http.Server;
let fileBaseUrl: string;
let sampleSha256: string;

const SAMPLE_SIZE = 2 * 1024 * 1024; // 2 MiB deterministic fixture
const SAMPLE_BUF = Buffer.alloc(SAMPLE_SIZE, 0x47); // 'G'

test.beforeAll(async () => {
  sampleSha256 = crypto.createHash("sha256").update(SAMPLE_BUF).digest("hex");

  fileServer = http.createServer((req, res) => {
    const url = req.url ?? "/";

    if (url === "/forbidden.tar.zst") {
      res.writeHead(403, { "Content-Type": "text/plain" });
      res.end("Forbidden");
      return;
    }

    if (
      url === "/sample-2mb.bin" ||
      url === "/mirror-a/pkg.bin" ||
      url === "/mirror-b/pkg.bin"
    ) {
      const range = req.headers.range;
      if (range && range.startsWith("bytes=")) {
        const [startStr, endStr] = range.slice(6).split("-");
        const start = Number(startStr) || 0;
        const end = endStr ? Math.min(Number(endStr), SAMPLE_SIZE - 1) : SAMPLE_SIZE - 1;
        const slice = SAMPLE_BUF.subarray(start, end + 1);
        res.writeHead(206, {
          "Content-Type": "application/octet-stream",
          "Accept-Ranges": "bytes",
          "Content-Range": `bytes ${start}-${end}/${SAMPLE_SIZE}`,
          "Content-Length": String(slice.length),
        });
        res.end(slice);
        return;
      }

      res.writeHead(200, {
        "Content-Type": "application/octet-stream",
        "Accept-Ranges": "bytes",
        "Content-Length": String(SAMPLE_SIZE),
      });
      if (req.method === "HEAD") {
        res.end();
      } else {
        res.end(SAMPLE_BUF);
      }
      return;
    }

    res.writeHead(404);
    res.end("Not found");
  });

  await new Promise<void>((resolve) => {
    fileServer.listen(0, "127.0.0.1", () => resolve());
  });
  const addr = fileServer.address() as AddressInfo;
  fileBaseUrl = `http://127.0.0.1:${addr.port}`;
});

test.afterAll(async () => {
  await new Promise<void>((resolve) => fileServer.close(() => resolve()));
});

test("full end-to-end download lifecycle across all 6 screens", async ({
  page,
  isMobile,
}) => {
  test.skip(isMobile, "Full desktop workflow battle-test");

  // 1. Start on Active screen & open Add Download Composer (Screen 3)
  await page.goto("/");
  await expect(page.getByText("Aggregate Throughput")).toBeVisible();

  const newBtn = page.locator("aside").getByRole("button", { name: /New Download/i });
  await newBtn.click();
  const dialog = page.getByRole("dialog", { name: "Add Download" });
  await expect(dialog).toBeVisible();

  // Verify 3 composer modes exist: URLs, Mirrors, Torrent / File
  await dialog.getByRole("tab", { name: "Torrent / File" }).click();
  await expect(dialog.getByText(/Drop a \.torrent, \.metalink/i)).toBeVisible();

  // Switch to Mirrors mode and submit a multi-mirror download with -x 24 and SHA-256
  await dialog.getByRole("tab", { name: "Mirrors" }).click();
  await dialog
    .locator("#gdl-uris")
    .fill(`${fileBaseUrl}/mirror-a/pkg.bin\n${fileBaseUrl}/mirror-b/pkg.bin`);
  await dialog.locator("#gdl-max-conn").fill("24");
  await dialog.locator("#gdl-split").fill("24");
  await dialog.locator("#gdl-checksum").fill(`sha-256=${sampleSha256}`);
  await dialog.getByRole("button", { name: "Start Download" }).click();
  await expect(dialog).toBeHidden();

  // Also queue an intentional HTTP 403 job so History has both Completed & Error entries
  await newBtn.click();
  await expect(dialog).toBeVisible();
  await dialog.getByRole("tab", { name: "URLs" }).click();
  await dialog.locator("#gdl-uris").fill(`${fileBaseUrl}/forbidden.tar.zst`);
  await dialog.getByRole("button", { name: "Start Download" }).click();
  await expect(dialog).toBeHidden();

  // 2. Navigate to History & Checksum Ledger (Screen 4) and verify both jobs arrive
  await page.getByRole("navigation", { name: "Main navigation" }).getByRole("link", { name: "History" }).click();
  await expect(page).toHaveURL(/\/history$/);

  await expect(page.getByText("pkg.bin").first()).toBeVisible({ timeout: 15_000 });
  await expect(page.getByText("forbidden.tar.zst").first()).toBeVisible({ timeout: 15_000 });
  await expect(page.getByText(/Session total:/i)).toBeVisible();

  // Test filter pills: Completed vs Errors
  await page.getByRole("tab", { name: /^Completed \(/i }).click();
  await expect(page.getByText("pkg.bin").first()).toBeVisible();
  await expect(page.getByText("forbidden.tar.zst")).toHaveCount(0);

  await page.getByRole("tab", { name: /^Errors \/ Removed \(/i }).click();
  await expect(page.getByText("forbidden.tar.zst").first()).toBeVisible();

  await page.getByRole("tab", { name: /^All \(/i }).click();

  // 3. Open dedicated Download Detail route (/downloads/$gid) on pkg.bin and test all 4 tabs + reload + Back
  await page.getByText("pkg.bin").first().click();
  await expect(page).toHaveURL(/\/downloads\/[a-f0-9]+$/);

  // Tab 1: Segments & Mirrors
  await expect(page.getByText(/Work-Stealing Segment Map/i)).toBeVisible();
  await expect(page.getByText(/Adaptive Mirrors/i)).toBeVisible();

  // Tab 2: Files & Checksum
  await page.getByRole("tab", { name: "Files & Checksum" }).click();
  await expect(page.getByText(/\.gdl Bitfield State/i)).toBeVisible();

  // Tab 3: HTTP & Headers
  await page.getByRole("tab", { name: "HTTP & Headers" }).click();
  await expect(page.getByText(/mirror-a\/pkg\.bin/i)).toBeVisible();
  await expect(page.getByText(/mirror-b\/pkg\.bin/i)).toBeVisible();

  // Tab 4: Options
  await page.getByRole("tab", { name: "Options" }).click();
  await expect(page.getByText(/Per-Transfer Options/i)).toBeVisible();

  // Verify direct deep-link / page reload works on /downloads/$gid
  await page.reload();
  await expect(page).toHaveURL(/\/downloads\/[a-f0-9]+$/);
  await expect(page.getByText(/Work-Stealing Segment Map/i)).toBeVisible();

  // Navigate back to History via Back button
  await page.getByRole("button", { name: "Back" }).click();
  await expect(page).toHaveURL(/\/history$/);

  // 4. Navigate to Telemetry (Screen 5)
  await page.getByRole("navigation", { name: "Main navigation" }).getByRole("link", { name: "Telemetry" }).click();
  await expect(page).toHaveURL(/\/telemetry$/);
  await expect(page.getByText("Live Throughput")).toBeVisible();
  await expect(page.getByText("Process RSS")).toBeVisible();
  await expect(page.getByText("Open TCP Sockets")).toBeVisible();
  await expect(page.getByText("Go Runtime")).toBeVisible();
  await expect(page.getByText("Live Engine Events")).toBeVisible();

  // 5. Navigate to Settings (Screen 6) — test routed categories, deep-link reload, live global option apply, and aria2.conf export
  await page.getByRole("navigation", { name: "Main navigation" }).getByRole("link", { name: "Settings" }).click();
  await expect(page).toHaveURL(/\/settings\/appearance$/);

  const settingsNav = page.getByRole("navigation", { name: "Settings categories" });
  const settingsCategories = [
    ["Engine & Conns", "engine"],
    ["Bandwidth & Queue", "bandwidth"],
    ["Network, TLS & Proxy", "network"],
    ["RPC & Auth", "rpc"],
    ["Lifecycle Hooks", "hooks"],
    ["Resume & Disk", "disk"],
  ] as const;

  for (const [cat, slug] of settingsCategories) {
    await settingsNav.getByRole("link", { name: cat }).click();
    await expect(page).toHaveURL(new RegExp(`/settings/${slug}$`));
    await expect(page.getByRole("heading", { name: new RegExp(cat.split("&")[0]!.trim(), "i") })).toBeVisible();
  }

  // Update -x to 24 in Engine & Conns, verify deep-link reload, and verify persistence + aria2.conf export
  await settingsNav.getByRole("link", { name: "Engine & Conns" }).click();
  await expect(page).toHaveURL(/\/settings\/engine$/);
  await page.reload();
  await expect(page).toHaveURL(/\/settings\/engine$/);
  const maxConnInput = page.locator("#opt-max-connection-per-server");
  await maxConnInput.fill("24");
  await page.getByRole("button", { name: "Apply Live" }).click();
  await expect(page.getByText(/Global engine options updated/i)).toBeVisible();

  const [download] = await Promise.all([
    page.waitForEvent("download"),
    page.getByRole("button", { name: "Export aria2.conf" }).click(),
  ]);
  expect(download.suggestedFilename()).toBe("aria2.conf");
  const stream = await download.createReadStream();
  let confText = "";
  for await (const chunk of stream) {
    confText += chunk.toString("utf-8");
  }
  expect(confText).toContain("max-connection-per-server=24");

  // Clean up history
  await page.getByRole("navigation", { name: "Main navigation" }).getByRole("link", { name: "History" }).click();
  await page.getByRole("button", { name: "Purge History" }).click();
  await expect(page.getByText("No history entries")).toBeVisible();
});

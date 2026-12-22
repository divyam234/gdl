import { expect, type Page, test } from "@playwright/test";

function collectRuntimeErrors(page: Page) {
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(`pageerror: ${error.message}`));
  page.on("console", (message) => {
    if (message.type() === "error") {
      errors.push(`console: ${message.text()}`);
    }
  });
  return errors;
}

const routes = [
  ["/", /Aggregate Throughput/i],
  ["/waiting", /Waiting & Paused/i],
  ["/history", /History & Checksum Ledger/i],
  ["/telemetry", /Engine Telemetry & Diagnostics/i],
  ["/settings", /Settings & Profiles/i],
] as const;

for (const [path, heading] of routes) {
  test(`${path} renders cleanly with zero runtime errors or horizontal overflow`, async ({
    page,
  }) => {
    const errors = collectRuntimeErrors(page);
    await page.goto(path);
    await expect(page.getByText(heading).first()).toBeVisible();
    await page.waitForTimeout(300);

    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    );
    expect(overflow).toBeLessThanOrEqual(1);
    expect(errors).toEqual([]);
  });
}

test("navigation reaches every screen", async ({ page, isMobile }) => {
  await page.goto("/");

  const navTargets = [
    ["Waiting", /\/waiting$/],
    ["History", /\/history$/],
    ["Telemetry", /\/telemetry$/],
    ["Settings", /\/settings\/appearance$/],
    ["Active", /\/$/],
  ] as const;

  for (const [label, urlPattern] of navTargets) {
    if (isMobile) {
      await page.getByRole("button", { name: "Open navigation" }).click();
    }
    const nav = page.getByRole("navigation", { name: "Main navigation" });
    await nav.getByRole("link", { name: label }).click();
    await expect(page).toHaveURL(urlPattern);
  }
});

test("desktop sidebar collapses and expands smoothly with persistence", async ({
  page,
  isMobile,
}) => {
  test.skip(isMobile, "desktop collapsible sidebar");
  await page.goto("/");

  const collapseBtn = page.getByRole("button", { name: "Collapse sidebar" });
  await expect(collapseBtn).toBeVisible();
  await collapseBtn.click();

  const expandBtn = page.getByRole("button", { name: "Expand sidebar" });
  await expect(expandBtn).toBeVisible();

  await page.reload();
  await expect(page.getByRole("button", { name: "Expand sidebar" })).toBeVisible();

  await page.getByRole("button", { name: "Expand sidebar" }).click();
  await expect(page.getByRole("button", { name: "Collapse sidebar" })).toBeVisible();
});

test("keyboard shortcuts open Add Download modal and focus search", async ({
  page,
  isMobile,
}) => {
  test.skip(isMobile, "keyboard shortcuts are desktop-focused");
  await page.goto("/");

  await page.keyboard.press("n");
  await expect(page.getByRole("dialog", { name: "Add Download" })).toBeVisible();

  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog", { name: "Add Download" })).toBeHidden();

  await page.keyboard.press("/");
  await expect(page.getByPlaceholder(/Filter downloads/i)).toBeFocused();
});

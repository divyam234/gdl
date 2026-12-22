import { expect, test } from "@playwright/test";

const EXPECTED_TOKENS = [
  {
    id: "obsidian",
    name: "Obsidian & Glacial Sky",
    darkBg: "#0b0d11",
    darkAccent: "#60a5fa",
    lightBg: "#f4f6f9",
    lightAccent: "#2563eb",
  },
  {
    id: "pine",
    name: "Midnight Pine & Brushed Copper",
    darkBg: "#0a0f0d",
    darkAccent: "#4ade80",
    lightBg: "#f3f7f4",
    lightAccent: "#0f6a4a",
  },
  {
    id: "graphite",
    name: "Graphite & Signal Iris",
    darkBg: "#0c0c0f",
    darkAccent: "#8b8df8",
    lightBg: "#f6f6f9",
    lightAccent: "#4f46e5",
  },
  {
    id: "abyssal",
    name: "Abyssal Slate & Sea Teal",
    darkBg: "#071117",
    darkAccent: "#2dd4bf",
    lightBg: "#f2f6f8",
    lightAccent: "#0f766e",
  },
] as const;

test("defaults to Obsidian & Glacial Sky (Dark) and switches all 4 palettes x dark/light with persistence", async ({
  page,
}) => {
  await page.goto("/settings");
  const main = page.locator("main");

  // Default check
  const defaultAttrs = await page.evaluate(() => ({
    palette: document.documentElement.getAttribute("data-palette"),
    theme: document.documentElement.getAttribute("data-theme"),
    bg: getComputedStyle(document.documentElement).getPropertyValue("--background").trim().toLowerCase(),
    accent: getComputedStyle(document.documentElement).getPropertyValue("--accent").trim().toLowerCase(),
  }));
  expect(defaultAttrs).toEqual({
    palette: "obsidian",
    theme: "dark",
    bg: "#0b0d11",
    accent: "#60a5fa",
  });

  // Cycle all 4 palettes in dark mode, then light mode
  for (const p of EXPECTED_TOKENS) {
    await main.getByRole("button", { name: new RegExp(p.name, "i") }).click();
    await main.getByRole("button", { name: /^Dark$/i }).click();

    const darkTokens = await page.evaluate(() => ({
      palette: document.documentElement.getAttribute("data-palette"),
      theme: document.documentElement.getAttribute("data-theme"),
      bg: getComputedStyle(document.documentElement).getPropertyValue("--background").trim().toLowerCase(),
      accent: getComputedStyle(document.documentElement).getPropertyValue("--accent").trim().toLowerCase(),
    }));
    expect(darkTokens).toEqual({
      palette: p.id,
      theme: "dark",
      bg: p.darkBg,
      accent: p.darkAccent,
    });

    await main.getByRole("button", { name: /^Light$/i }).click();
    const lightTokens = await page.evaluate(() => ({
      palette: document.documentElement.getAttribute("data-palette"),
      theme: document.documentElement.getAttribute("data-theme"),
      bg: getComputedStyle(document.documentElement).getPropertyValue("--background").trim().toLowerCase(),
      accent: getComputedStyle(document.documentElement).getPropertyValue("--accent").trim().toLowerCase(),
    }));
    expect(lightTokens).toEqual({
      palette: p.id,
      theme: "light",
      bg: p.lightBg,
      accent: p.lightAccent,
    });
  }

  // Persistence check across full reload (last selected was abyssal + light)
  await page.reload();
  const persisted = await page.evaluate(() => ({
    palette: document.documentElement.getAttribute("data-palette"),
    theme: document.documentElement.getAttribute("data-theme"),
  }));
  expect(persisted).toEqual({ palette: "abyssal", theme: "light" });

  // Reset back to Obsidian Dark
  await main.getByRole("button", { name: /Obsidian & Glacial Sky/i }).click();
  await main.getByRole("button", { name: /^Dark$/i }).click();
});

import { getExtension } from "./format";
import type { GdlCategory, InterceptionSettings } from "./types";

export interface CaptureCandidate {
  url: string;
  filename?: string;
  mime?: string;
  fileSize?: number; // bytes, -1 or undefined if unknown
}

export interface CaptureDecision {
  shouldCapture: boolean;
  reason: string;
}

function normalizeList(items: string[]): Set<string> {
  return new Set(
    items
      .map((s) => s.trim().toLowerCase().replace(/^\./, ""))
      .filter(Boolean),
  );
}

export function evaluateCapture(
  candidate: CaptureCandidate,
  rules: InterceptionSettings,
  now = Date.now(),
): CaptureDecision {
  if (!rules.enabled) {
    return { shouldCapture: false, reason: "capture-disabled" };
  }
  if (rules.pausedUntil && rules.pausedUntil > now) {
    return { shouldCapture: false, reason: "capture-paused" };
  }

  let parsed: URL;
  try {
    parsed = new URL(candidate.url);
  } catch {
    return { shouldCapture: false, reason: "invalid-url" };
  }

  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    return { shouldCapture: false, reason: "unsupported-scheme" };
  }

  const host = parsed.hostname.toLowerCase();
  const excludedDomains = normalizeList(rules.excludedDomains);
  for (const domain of excludedDomains) {
    if (host === domain || host.endsWith(`.${domain}`)) {
      return { shouldCapture: false, reason: "excluded-domain" };
    }
  }

  const ext = getExtension(candidate.filename || candidate.url);
  const isTorrent =
    ext === "torrent" ||
    candidate.mime?.toLowerCase() === "application/x-bittorrent";

  if (isTorrent && rules.alwaysCaptureTorrents) {
    return { shouldCapture: true, reason: "torrent" };
  }

  const excludedExts = normalizeList(rules.excludedExtensions);
  if (ext && excludedExts.has(ext)) {
    return { shouldCapture: false, reason: "excluded-extension" };
  }

  const includedExts = normalizeList(rules.includedExtensions);
  if (includedExts.size > 0 && ext && includedExts.has(ext)) {
    return { shouldCapture: true, reason: "included-extension" };
  }

  const minBytes = Math.max(0, rules.minFileSizeMB) * 1024 * 1024;
  if (
    minBytes > 0 &&
    typeof candidate.fileSize === "number" &&
    candidate.fileSize >= 0 &&
    candidate.fileSize < minBytes
  ) {
    return { shouldCapture: false, reason: "below-min-size" };
  }

  return { shouldCapture: true, reason: "matched" };
}

export function matchCategoryForFile(
  filenameOrUrl: string,
  categories: GdlCategory[],
): string | undefined {
  const ext = getExtension(filenameOrUrl);
  if (!ext) return undefined;
  for (const cat of categories) {
    if (!cat.extensions?.length) continue;
    const normalized = cat.extensions.map((e) => e.trim().toLowerCase().replace(/^\./, ""));
    if (normalized.includes(ext)) {
      return cat.name;
    }
  }
  return undefined;
}

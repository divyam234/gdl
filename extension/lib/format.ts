import type { Aria2TaskStatus } from "./types";

export function formatBytes(bytes: number, decimals = 1): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const k = 1024;
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), units.length - 1);
  const val = bytes / Math.pow(k, i);
  return `${val.toFixed(i === 0 ? 0 : decimals)} ${units[i]}`;
}

export function formatSpeed(bytesPerSec: number): string {
  if (!Number.isFinite(bytesPerSec) || bytesPerSec <= 0) return "0 B/s";
  return `${formatBytes(bytesPerSec, bytesPerSec >= 1024 * 1024 ? 1 : 0)}/s`;
}

export function formatEta(remainingBytes: number, speedBytesPerSec: number): string {
  if (!Number.isFinite(remainingBytes) || remainingBytes <= 0) return "0s";
  if (!Number.isFinite(speedBytesPerSec) || speedBytesPerSec <= 0) return "—";
  const sec = Math.ceil(remainingBytes / speedBytesPerSec);
  if (sec < 60) return `${sec}s`;
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  if (m < 60) return `${m}m ${s.toString().padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  const remM = m % 60;
  return `${h}h ${remM}m`;
}

export function extractFilename(pathOrUrl: string | undefined, fallback = "download"): string {
  if (!pathOrUrl) return fallback;
  if (pathOrUrl.startsWith("magnet:?")) {
    try {
      const params = new URLSearchParams(pathOrUrl.slice(8));
      const dn = params.get("dn");
      if (dn) return dn;
    } catch {
      // fall through
    }
    return "Magnet transfer";
  }
  const cleaned = pathOrUrl.split("?")[0]?.split("#")[0] ?? "";
  const parts = cleaned.split(/[\\/]/).filter(Boolean);
  const last = parts[parts.length - 1];
  if (!last) return fallback;
  try {
    return decodeURIComponent(last);
  } catch {
    return last;
  }
}

export function extractHost(rawUrl: string | undefined): string {
  if (!rawUrl) return "—";
  if (rawUrl.startsWith("magnet:?")) return "magnet";
  try {
    return new URL(rawUrl).host || rawUrl;
  } catch {
    return rawUrl;
  }
}

export function getTaskDisplayName(task: Aria2TaskStatus): string {
  if (task.bittorrent?.info?.name) return task.bittorrent.info.name;
  const firstFile = task.files?.[0];
  if (firstFile?.path) return extractFilename(firstFile.path);
  const firstUri = firstFile?.uris?.[0]?.uri;
  if (firstUri) return extractFilename(firstUri);
  return `Task ${task.gid.slice(0, 8)}`;
}

export function getExtension(filenameOrUrl: string): string {
  const name = extractFilename(filenameOrUrl, "");
  const dot = name.lastIndexOf(".");
  if (dot <= 0 || dot === name.length - 1) return "";
  return name.slice(dot + 1).toLowerCase();
}

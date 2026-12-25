export interface CapturedAuthHeaders {
  cookie?: string;
  authorization?: string;
  origin?: string;
  referer?: string;
  userAgent?: string;
}

export interface SimpleCookie {
  name: string;
  value: string;
}

/**
 * Merges a raw Cookie header string (e.g. captured from webRequest) with
 * cookies returned by browser.cookies.getAll (including CHIPS partitioned cookies).
 * Earlier entries take precedence on duplicate cookie names.
 */
export function mergeCookieHeader(
  wireCookie: string | undefined,
  cookieLists: SimpleCookie[][],
): string | undefined {
  const seen = new Map<string, string>();

  if (wireCookie) {
    for (const part of wireCookie.split(";")) {
      const idx = part.indexOf("=");
      if (idx <= 0) continue;
      const name = part.slice(0, idx).trim();
      const val = part.slice(idx + 1).trim();
      if (name && !seen.has(name)) {
        seen.set(name, val);
      }
    }
  }

  for (const list of cookieLists) {
    for (const c of list) {
      if (c.name && !seen.has(c.name)) {
        seen.set(c.name, c.value);
      }
    }
  }

  if (seen.size === 0) return undefined;
  return Array.from(seen.entries())
    .map(([k, v]) => `${k}=${v}`)
    .join("; ");
}

/**
 * Builds the aria2.addUri `header` array from captured/resolved auth headers.
 */
export function buildAria2HeaderList(params: {
  cookie?: string;
  authorization?: string;
  origin?: string;
  existing?: string | string[];
}): string[] {
  const out: string[] = [];
  if (typeof params.existing === "string" && params.existing.trim()) {
    out.push(...params.existing.split("\n").map((s) => s.trim()).filter(Boolean));
  } else if (Array.isArray(params.existing)) {
    out.push(...params.existing.filter(Boolean));
  }

  const hasHeader = (name: string) =>
    out.some((line) => line.toLowerCase().startsWith(`${name.toLowerCase()}:`));

  if (params.cookie && !hasHeader("cookie")) {
    out.push(`Cookie: ${params.cookie}`);
  }
  if (params.authorization && !hasHeader("authorization")) {
    out.push(`Authorization: ${params.authorization}`);
  }
  if (params.origin && !hasHeader("origin")) {
    out.push(`Origin: ${params.origin}`);
  }
  return out;
}

/**
 * Extracts scheme + origin for CHIPS partitionKey.topLevelSite lookup.
 */
export function getTopLevelSite(rawUrl: string | undefined): string | undefined {
  if (!rawUrl) return undefined;
  try {
    const u = new URL(rawUrl);
    if (u.protocol !== "http:" && u.protocol !== "https:") return undefined;
    return `${u.protocol}//${u.hostname}`;
  } catch {
    return undefined;
  }
}

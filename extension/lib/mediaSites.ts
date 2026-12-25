export interface SupportedMediaSite {
  name: string;
  label: string;
}

export interface ExtractorIndex {
  /** Exact domain extractors like "bbc.co.uk" or "archive.org" -> display name. */
  exactDomains: Map<string, string>;
  /** Normalized alphanumeric site tokens (e.g. "youtube", "vimeo", "googledrive") -> display name. */
  siteTokens: Map<string, string>;
}

/**
 * Extractors that are generic fallbacks or too broad to match an arbitrary webpage
 * purely by domain token.
 */
const IGNORED_EXTRACTOR_TOKENS = new Set([
  "generic",
  "html5",
  "m3u8",
  "mpd",
  "rtmp",
  "mms",
  "http",
  "https",
  "ftp",
  "sftp",
  "google",
]);

/**
 * Shortener / alternate domains whose hostname does not share a token with their
 * yt-dlp extractor name. Only matched when the target extractor exists in the live index.
 */
const SHORT_DOMAIN_ALIASES: Record<string, string> = {
  "youtu.be": "youtube",
  "x.com": "twitter",
  "fb.watch": "facebook",
  "redd.it": "reddit",
  "v.redd.it": "reddit",
  "b23.tv": "bilibili",
  "dai.ly": "dailymotion",
  "pin.it": "pinterest",
  "nico.ms": "niconico",
  "wi.st": "wistia",
  "t.co": "twitter",
};

const TWO_PART_TLDS = new Set([
  "co.uk",
  "org.uk",
  "ac.uk",
  "gov.uk",
  "co.jp",
  "ne.jp",
  "or.jp",
  "com.au",
  "net.au",
  "org.au",
  "com.br",
  "com.cn",
  "com.tw",
  "com.hk",
  "co.kr",
  "co.in",
  "co.nz",
  "co.za",
  "com.mx",
  "com.ar",
  "com.tr",
  "com.ua",
]);

function normalizeToken(s: string): string {
  return s.toLowerCase().replace(/[^a-z0-9]/g, "");
}

function formatDisplayName(raw: string): string {
  const base = raw.split(":")[0].trim();
  if (!base) return raw;
  // Preserve mixed-case names like "YouTube" or "SoundCloud"; capitalize plain lowercase names.
  if (base === base.toLowerCase() && !base.includes(".")) {
    return base.charAt(0).toUpperCase() + base.slice(1);
  }
  return base;
}

/**
 * Builds an in-memory lookup index from the raw list returned by `gdl.listMediaExtractors`
 * (which comes directly from `yt-dlp --list-extractors`).
 */
export function buildExtractorIndex(extractors: string[]): ExtractorIndex {
  const exactDomains = new Map<string, string>();
  const siteTokens = new Map<string, string>();

  for (const raw of extractors) {
    const trimmed = raw.trim();
    if (!trimmed || /\(CURRENTLY BROKEN\)/i.test(trimmed)) {
      continue;
    }

    const primary = trimmed.split(":")[0].trim();
    if (!primary) continue;

    const lower = primary.toLowerCase();
    const display = formatDisplayName(primary);

    if (lower.includes(".")) {
      if (!exactDomains.has(lower)) {
        exactDomains.set(lower, display);
      }
      // Also index the non-TLD stem for domain-style extractors like "archive.org" -> "archiveorg"
      const fullToken = normalizeToken(lower);
      if (fullToken.length >= 3 && !IGNORED_EXTRACTOR_TOKENS.has(fullToken) && !siteTokens.has(fullToken)) {
        siteTokens.set(fullToken, display);
      }
      continue;
    }

    const token = normalizeToken(lower);
    if (token.length < 3 || IGNORED_EXTRACTOR_TOKENS.has(token)) {
      continue;
    }
    if (!siteTokens.has(token)) {
      siteTokens.set(token, display);
    }
  }

  return { exactDomains, siteTokens };
}

function extractDomainParts(hostname: string): {
  host: string;
  sld: string;
  subdomains: string[];
} {
  const host = hostname.toLowerCase().replace(/^(www|m|mobile)\./, "");
  const parts = host.split(".").filter(Boolean);
  if (parts.length < 2) {
    return { host, sld: host, subdomains: [] };
  }
  const lastTwo = `${parts[parts.length - 2]}.${parts[parts.length - 1]}`;
  const tldParts = TWO_PART_TLDS.has(lastTwo) && parts.length >= 3 ? 2 : 1;
  const sldIndex = parts.length - tldParts - 1;
  const sld = parts[sldIndex] ?? host;
  const subdomains = parts.slice(0, sldIndex);
  return { host, sld, subdomains };
}

function isIpOrLocalhost(hostname: string): boolean {
  if (hostname === "localhost" || hostname.endsWith(".localhost") || hostname.endsWith(".local")) {
    return true;
  }
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(hostname) || hostname.includes(":")) {
    return true;
  }
  return false;
}

/**
 * Matches a tab URL dynamically against the installed yt-dlp extractor index.
 * Returns null if the URL is not HTTP(S), is local, or does not match any extractor.
 */
export function matchUrlAgainstExtractors(
  rawUrl: string,
  index: ExtractorIndex | null | undefined,
): SupportedMediaSite | null {
  if (!rawUrl) return null;
  let parsed: URL;
  try {
    parsed = new URL(rawUrl);
  } catch {
    return null;
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    return null;
  }
  if (isIpOrLocalhost(parsed.hostname.toLowerCase())) {
    return null;
  }

  // Direct HLS / DASH streaming manifests.
  if (/\.(m3u8|mpd)$/i.test(parsed.pathname)) {
    return { name: "Stream", label: "Media stream detected" };
  }

  if (!index || (index.exactDomains.size === 0 && index.siteTokens.size === 0)) {
    return null;
  }

  const { host, sld, subdomains } = extractDomainParts(parsed.hostname);

  // 1. Check exact domain extractors (e.g. bbc.co.uk, archive.org, ok.ru) including subdomains.
  for (const [domain, display] of index.exactDomains) {
    if (host === domain || host.endsWith("." + domain)) {
      return { name: display, label: `${display} media detected` };
    }
  }

  // 2. Check shortener / alias domains, gated on the target extractor existing in yt-dlp.
  const aliasTarget = SHORT_DOMAIN_ALIASES[host];
  if (aliasTarget) {
    const display = index.siteTokens.get(aliasTarget) ?? index.exactDomains.get(aliasTarget);
    if (display) {
      return { name: display, label: `${display} media detected` };
    }
  }

  // 3. Check combined subdomain + SLD tokens (e.g. drive.google.com -> "googledrive", "drivegoogle").
  const sldToken = normalizeToken(sld);
  if (subdomains.length > 0 && sldToken) {
    const subToken = normalizeToken(subdomains[subdomains.length - 1]);
    for (const combined of [`${sldToken}${subToken}`, `${subToken}${sldToken}`]) {
      const display = index.siteTokens.get(combined);
      if (display) {
        return { name: display, label: `${display} media detected` };
      }
    }
  }

  // 4. Check exact host token without dots (e.g. "archiveorg", "vkcom") and registrable SLD token.
  const fullHostToken = normalizeToken(host);
  const byFullHost = index.siteTokens.get(fullHostToken);
  if (byFullHost) {
    return { name: byFullHost, label: `${byFullHost} media detected` };
  }

  if (sldToken && !IGNORED_EXTRACTOR_TOKENS.has(sldToken)) {
    const bySld = index.siteTokens.get(sldToken);
    if (bySld) {
      return { name: bySld, label: `${bySld} media detected` };
    }
  }

  return null;
}

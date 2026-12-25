import { extractFilename } from "../lib/format";
import {
  buildAria2HeaderList,
  getTopLevelSite,
  mergeCookieHeader,
  type CapturedAuthHeaders,
} from "../lib/headers";
import { gdlRpc } from "../lib/rpc";
import { evaluateCapture, matchCategoryForFile } from "../lib/rules";
import {
  getActiveProfile,
  getSettings,
  isCaptureActive,
  updateSettings,
} from "../lib/storage";
import type {
  ExtractedLink,
  GdlCategory,
  PendingCapture,
  QueueSnapshot,
  RuntimeMessage,
  ServerProfile,
} from "../lib/types";

const ALARM_BADGE = "gdl_badge_refresh";
const ALARM_RESUME_CAPTURE = "gdl_resume_capture";
const PENDING_PREFIX = "gdl_pending_";
const BATCH_PREFIX = "gdl_batch_";

// Short-lived in-memory caches (safe if worker restarts).
const bypassUrls = new Map<string, number>();
const headerMetaCache = new Map<
  string,
  { filename?: string; mime?: string; fileSize?: number; referer?: string; ts: number }
>();
const requestAuthCache = new Map<string, CapturedAuthHeaders & { ts: number }>();
const handledDownloadIds = new Set<number>();

function pruneCaches(): void {
  const now = Date.now();
  for (const [url, exp] of bypassUrls) {
    if (exp <= now) bypassUrls.delete(url);
  }
  for (const [url, meta] of headerMetaCache) {
    if (now - meta.ts > 60_000) headerMetaCache.delete(url);
  }
  for (const [url, auth] of requestAuthCache) {
    if (now - auth.ts > 60_000) requestAuthCache.delete(url);
  }
}

function parseContentDispositionFilename(headerVal: string | undefined): string | undefined {
  if (!headerVal) return undefined;
  const utf8Match = /filename\*\s*=\s*(?:UTF-8''|utf-8'')([^;]+)/i.exec(headerVal);
  if (utf8Match?.[1]) {
    try {
      return decodeURIComponent(utf8Match[1].trim().replace(/^"|"$/g, ""));
    } catch {
      return utf8Match[1].trim().replace(/^"|"$/g, "");
    }
  }
  const plainMatch = /filename\s*=\s*"([^"]+)"|filename\s*=\s*([^;]+)/i.exec(headerVal);
  const raw = plainMatch?.[1] ?? plainMatch?.[2];
  return raw ? raw.trim() : undefined;
}

async function buildCookieHeader(
  url: string,
  cookieStoreId?: string,
  referer?: string,
  wireCookie?: string,
): Promise<string | undefined> {
  const lists: Array<Array<{ name: string; value: string }>> = [];
  const baseQuery: { url: string; storeId?: string } = { url };
  if (cookieStoreId) baseQuery.storeId = cookieStoreId;

  try {
    const standard = await browser.cookies.getAll(baseQuery);
    if (standard.length) lists.push(standard);
  } catch {
    // ignore
  }

  // CHIPS partitioned third-party cookies (supported in modern Chromium & Firefox).
  const topSites = new Set<string>();
  const refSite = getTopLevelSite(referer);
  const urlSite = getTopLevelSite(url);
  if (refSite) topSites.add(refSite);
  if (urlSite) topSites.add(urlSite);

  for (const topLevelSite of topSites) {
    try {
      const partitioned = await (
        browser.cookies.getAll as (q: Record<string, unknown>) => Promise<Array<{ name: string; value: string }>>
      )({
        ...baseQuery,
        partitionKey: { topLevelSite },
      });
      if (partitioned.length) lists.push(partitioned);
    } catch {
      // Older browser versions without partitionKey support.
    }
  }

  return mergeCookieHeader(wireCookie, lists);
}

async function fetchCategoriesSafe(profile: ServerProfile): Promise<GdlCategory[]> {
  try {
    return await gdlRpc.listCategories(profile);
  } catch {
    return [];
  }
}

async function sendToGdl(params: {
  url: string;
  filename?: string;
  referer?: string;
  category?: string;
  dir?: string;
  split?: number;
  cookieStoreId?: string;
  authHeaders?: CapturedAuthHeaders;
  extraOptions?: Record<string, string>;
}): Promise<string> {
  const settings = await getSettings();
  const profile = getActiveProfile(settings);
  const options: Record<string, string | string[]> = { ...(params.extraOptions ?? {}) };

  const cachedAuth = requestAuthCache.get(params.url);
  const auth: CapturedAuthHeaders = {
    cookie: params.authHeaders?.cookie ?? cachedAuth?.cookie,
    authorization: params.authHeaders?.authorization ?? cachedAuth?.authorization,
    origin: params.authHeaders?.origin ?? cachedAuth?.origin,
    referer: params.referer ?? params.authHeaders?.referer ?? cachedAuth?.referer,
    userAgent: params.authHeaders?.userAgent ?? cachedAuth?.userAgent,
  };

  if (params.filename) options["out"] = params.filename;
  if (params.dir) options["dir"] = params.dir;
  if (params.category) options["category"] = params.category;
  if (params.split && params.split > 0) {
    options["split"] = String(params.split);
    options["max-connection-per-server"] = String(params.split);
  } else if (settings.defaultSplit > 0 && !options["split"]) {
    options["split"] = String(settings.defaultSplit);
    options["max-connection-per-server"] = String(settings.defaultSplit);
  }
  if (auth.referer) options["referer"] = auth.referer;
  const ua = auth.userAgent || (typeof navigator !== "undefined" ? navigator.userAgent : "");
  if (ua) options["user-agent"] = ua;

  if (settings.interception.forwardCookies && /^https?:\/\//i.test(params.url)) {
    const cookieHeader = await buildCookieHeader(
      params.url,
      params.cookieStoreId,
      auth.referer,
      auth.cookie,
    );
    const headers = buildAria2HeaderList({
      cookie: cookieHeader,
      authorization: auth.authorization,
      origin: auth.origin,
      existing: options["header"],
    });
    if (headers.length > 0) {
      options["header"] = headers;
    }
  }

  const gid = await gdlRpc.addUri(profile, [params.url], options);
  void refreshBadge();
  return gid;
}

async function notify(title: string, message: string): Promise<void> {
  const settings = await getSettings();
  if (!settings.showNotifications) return;
  try {
    await browser.notifications.create({
      type: "basic",
      iconUrl: browser.runtime.getURL("/icon/128.png"),
      title,
      message,
    });
  } catch {
    // Notifications may be blocked by OS/browser settings.
  }
}

async function refreshBadge(): Promise<void> {
  const settings = await getSettings();
  const actionApi = browser.action ?? (browser as unknown as { browserAction?: typeof browser.action }).browserAction;
  if (!actionApi) return;

  if (!settings.showBadge) {
    await actionApi.setBadgeText({ text: "" });
    return;
  }

  const profile = getActiveProfile(settings);
  try {
    const stat = await gdlRpc.getGlobalStat(profile);
    const active = Number.parseInt(stat.numActive || "0", 10);
    if (active > 0) {
      await actionApi.setBadgeText({ text: String(active) });
      await actionApi.setBadgeBackgroundColor({ color: "#3b82f6" });
    } else if (!isCaptureActive(settings)) {
      await actionApi.setBadgeText({ text: "OFF" });
      await actionApi.setBadgeBackgroundColor({ color: "#64748b" });
    } else {
      await actionApi.setBadgeText({ text: "" });
    }
  } catch {
    if (!isCaptureActive(settings)) {
      await actionApi.setBadgeText({ text: "OFF" });
      await actionApi.setBadgeBackgroundColor({ color: "#64748b" });
    } else {
      await actionApi.setBadgeText({ text: "" });
    }
  }
}

async function rebuildContextMenus(): Promise<void> {
  try {
    await browser.contextMenus.removeAll();
  } catch {
    // ignore
  }

  browser.contextMenus.create({
    id: "gdl-download-link",
    title: "Download with gdl",
    contexts: ["link", "image", "video", "audio"],
  });

  browser.contextMenus.create({
    id: "gdl-grab-link",
    title: "Send to gdl LinkGrabber",
    contexts: ["link", "selection", "page", "image", "video", "audio"],
  });

  const settings = await getSettings();
  const profile = getActiveProfile(settings);
  const categories = await fetchCategoriesSafe(profile);

  if (categories.length > 0) {
    browser.contextMenus.create({
      id: "gdl-download-cat-parent",
      title: "Download to category",
      contexts: ["link", "image", "video", "audio"],
    });
    for (const cat of categories.slice(0, 12)) {
      browser.contextMenus.create({
        id: `gdl-cat:${cat.name}`,
        parentId: "gdl-download-cat-parent",
        title: cat.name,
        contexts: ["link", "image", "video", "audio"],
      });
    }
  }

  browser.contextMenus.create({
    id: "gdl-batch-page",
    title: "Batch download links on page…",
    contexts: ["page", "selection"],
  });
}

async function handleInterceptedDownload(
  downloadId: number,
  url: string,
  filenameHint?: string,
  mimeHint?: string,
  fileSizeHint?: number,
  referer?: string,
  cookieStoreId?: string,
): Promise<boolean> {
  pruneCaches();
  if (!url) return false;
  if (handledDownloadIds.has(downloadId)) return false;

  const bypassExpiry = bypassUrls.get(url);
  if (bypassExpiry && bypassExpiry > Date.now()) {
    bypassUrls.delete(url);
    return false;
  }

  const settings = await getSettings();
  const cached = headerMetaCache.get(url);
  const filename = filenameHint || cached?.filename || extractFilename(url);
  const mime = mimeHint || cached?.mime;
  const fileSize =
    typeof fileSizeHint === "number" && fileSizeHint >= 0
      ? fileSizeHint
      : cached?.fileSize;
  const effectiveReferer = referer || cached?.referer;

  const decision = evaluateCapture(
    { url, filename, mime, fileSize },
    settings.interception,
  );
  if (!decision.shouldCapture) {
    return false;
  }

  // Fail-open liveness check: never cancel a browser download if gdl is offline.
  const profile = getActiveProfile(settings);
  try {
    await gdlRpc.getVersion(profile, 350);
  } catch {
    return false;
  }

  handledDownloadIds.add(downloadId);
  setTimeout(() => handledDownloadIds.delete(downloadId), 30_000);

  try {
    await browser.downloads.cancel(downloadId);
    await browser.downloads.erase({ id: downloadId });
  } catch {
    // Download may have already finished or been canceled.
  }

  const categories = await fetchCategoriesSafe(profile);
  const suggestedCategory = matchCategoryForFile(filename || url, categories);

  const capturedAuth = requestAuthCache.get(url);

  if (settings.interception.mode === "prompt") {
    const id = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
    const pending: PendingCapture = {
      id,
      url,
      filename,
      referer: effectiveReferer ?? capturedAuth?.referer,
      mime,
      fileSize,
      cookieStoreId,
      authorization: capturedAuth?.authorization,
      origin: capturedAuth?.origin,
      cookieHeader: capturedAuth?.cookie,
      userAgent: capturedAuth?.userAgent,
      suggestedCategory,
      createdAt: Date.now(),
    };
    await browser.storage.local.set({ [`${PENDING_PREFIX}${id}`]: pending });
    const confirmUrl = browser.runtime.getURL(`/confirm.html?id=${encodeURIComponent(id)}`);
    await browser.windows.create({
      url: confirmUrl,
      type: "popup",
      width: 440,
      height: 520,
      focused: true,
    });
    return true;
  }

  try {
    await sendToGdl({
      url,
      filename,
      referer: effectiveReferer ?? capturedAuth?.referer,
      category: suggestedCategory,
      cookieStoreId,
      authHeaders: capturedAuth,
    });
    await notify("Sent to gdl", filename);
    return true;
  } catch (err) {
    await notify(
      "gdl handoff failed",
      err instanceof Error ? err.message : "Falling back to browser",
    );
    bypassUrls.set(url, Date.now() + 30_000);
    await browser.downloads.download({ url, filename });
    return false;
  }
}

async function openBatchForTab(tabId: number, pageUrl?: string): Promise<void> {
  const results = await browser.scripting.executeScript({
    target: { tabId },
    func: () => {
      const seen = new Set<string>();
      const out: Array<{ url: string; text: string }> = [];
      const push = (raw: string | null | undefined, text: string) => {
        if (!raw) return;
        const trimmed = raw.trim();
        if (!trimmed) return;
        if (trimmed.startsWith("magnet:?")) {
          if (!seen.has(trimmed)) {
            seen.add(trimmed);
            out.push({ url: trimmed, text: text.trim() || "Magnet link" });
          }
          return;
        }
        try {
          const abs = new URL(trimmed, document.baseURI).href;
          if (!/^https?:\/\//i.test(abs)) return;
          if (seen.has(abs)) return;
          seen.add(abs);
          out.push({ url: abs, text: text.trim() });
        } catch {
          // ignore invalid URLs
        }
      };

      document.querySelectorAll("a[href]").forEach((el) => {
        push(el.getAttribute("href"), el.textContent || "");
      });
      document.querySelectorAll("img[src], video[src], audio[src], source[src]").forEach((el) => {
        push(el.getAttribute("src"), el.getAttribute("alt") || "");
      });
      return out.slice(0, 500);
    },
  });

  const rawLinks = (results?.[0]?.result ?? []) as Array<{ url: string; text: string }>;
  const classify = (url: string): Pick<ExtractedLink, "filename" | "ext" | "kind"> => {
    const filename = extractFilename(url);
    const dot = filename.lastIndexOf(".");
    const ext = dot > 0 ? filename.slice(dot + 1).toLowerCase() : "";
    if (url.startsWith("magnet:?") || ext === "torrent") {
      return { filename, ext: ext || "magnet", kind: "torrent" };
    }
    if (["zip", "tar", "gz", "tgz", "xz", "zst", "bz2", "7z", "rar", "iso", "img", "dmg", "deb", "rpm", "AppImage"].includes(ext)) {
      return { filename, ext, kind: "archive" };
    }
    if (["mp4", "mkv", "webm", "mov", "avi", "m4v", "ts"].includes(ext)) {
      return { filename, ext, kind: "video" };
    }
    if (["mp3", "flac", "wav", "ogg", "opus", "m4a", "aac"].includes(ext)) {
      return { filename, ext, kind: "audio" };
    }
    if (["png", "jpg", "jpeg", "webp", "gif", "avif", "svg"].includes(ext)) {
      return { filename, ext, kind: "image" };
    }
    if (["pdf", "epub", "doc", "docx", "csv", "xlsx", "pptx"].includes(ext)) {
      return { filename, ext, kind: "document" };
    }
    return { filename, ext, kind: "other" };
  };

  const links: ExtractedLink[] = rawLinks.map((item) => ({
    url: item.url,
    text: item.text,
    ...classify(item.url),
  }));

  const id = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
  await browser.storage.local.set({
    [`${BATCH_PREFIX}${id}`]: {
      id,
      pageUrl: pageUrl ?? "",
      links,
      createdAt: Date.now(),
    },
  });

  await browser.tabs.create({
    url: browser.runtime.getURL(`/batch.html?id=${encodeURIComponent(id)}`),
  });
}

async function getQueueSnapshot(): Promise<QueueSnapshot> {
  const settings = await getSettings();
  const profile = getActiveProfile(settings);
  try {
    const [ver, stat, active, waiting, stopped, categories] = await Promise.all([
      gdlRpc.getVersion(profile, 2000),
      gdlRpc.getGlobalStat(profile),
      gdlRpc.tellActive(profile),
      gdlRpc.tellWaiting(profile, 0, 50),
      gdlRpc.tellStopped(profile, 0, 30),
      fetchCategoriesSafe(profile),
    ]);
    return {
      online: true,
      version: ver.version,
      stat,
      active: active ?? [],
      waiting: waiting ?? [],
      stopped: stopped ?? [],
      categories,
    };
  } catch (err) {
    return {
      online: false,
      error: err instanceof Error ? err.message : "Could not reach gdl daemon",
      active: [],
      waiting: [],
      stopped: [],
      categories: [],
    };
  }
}

export default defineBackground(() => {
  browser.runtime.onInstalled.addListener(() => {
    void rebuildContextMenus();
    void refreshBadge();
    browser.alarms.create(ALARM_BADGE, { periodInMinutes: 1 });
  });

  browser.runtime.onStartup.addListener(() => {
    void rebuildContextMenus();
    void refreshBadge();
    browser.alarms.create(ALARM_BADGE, { periodInMinutes: 1 });
  });

  browser.alarms.onAlarm.addListener(async (alarm) => {
    if (alarm.name === ALARM_BADGE) {
      await refreshBadge();
    } else if (alarm.name === ALARM_RESUME_CAPTURE) {
      await updateSettings((s) => ({
        ...s,
        interception: { ...s.interception, pausedUntil: null },
      }));
      await refreshBadge();
    }
  });

  // Capture live request headers (Authorization, wire Cookie including CHIPS, Origin, Referer, UA)
  // on both Chromium (with extraHeaders) and Firefox.
  if (typeof browser.webRequest?.onBeforeSendHeaders !== "undefined") {
    const onBeforeSend = (details: Browser.webRequest.OnBeforeSendHeadersDetails) => {
      if (!details.requestHeaders?.length) return undefined;
      let cookie: string | undefined;
      let authorization: string | undefined;
      let origin: string | undefined;
      let referer: string | undefined;
      let userAgent: string | undefined;
      for (const h of details.requestHeaders) {
        const name = h.name.toLowerCase();
        if (!h.value) continue;
        if (name === "cookie") cookie = h.value;
        else if (name === "authorization") authorization = h.value;
        else if (name === "origin") origin = h.value;
        else if (name === "referer") referer = h.value;
        else if (name === "user-agent") userAgent = h.value;
      }
      if (cookie || authorization || origin || referer || userAgent) {
        requestAuthCache.set(details.url, {
          cookie,
          authorization,
          origin,
          referer,
          userAgent,
          ts: Date.now(),
        });
      }
      return undefined;
    };

    const filter: Browser.webRequest.RequestFilter = {
      urls: ["http://*/*", "https://*/*"],
      types: ["main_frame", "sub_frame", "xmlhttprequest", "other"],
    };
    try {
      browser.webRequest.onBeforeSendHeaders.addListener(onBeforeSend, filter, [
        "requestHeaders",
        "extraHeaders",
      ]);
    } catch {
      // Firefox does not support "extraHeaders" and already exposes Cookie/Authorization with "requestHeaders".
      browser.webRequest.onBeforeSendHeaders.addListener(onBeforeSend, filter, [
        "requestHeaders",
      ]);
    }
  }

  // Firefox: capture response headers so we know filename, MIME, and Content-Length
  // before downloads.onCreated fires.
  if (typeof browser.webRequest?.onHeadersReceived !== "undefined") {
    browser.webRequest.onHeadersReceived.addListener(
      (details) => {
        if (!details.responseHeaders) return undefined;
        let filename: string | undefined;
        let mime: string | undefined;
        let fileSize: number | undefined;
        for (const h of details.responseHeaders) {
          const name = h.name.toLowerCase();
          if (name === "content-disposition") {
            filename = parseContentDispositionFilename(h.value);
          } else if (name === "content-type" && h.value) {
            mime = h.value.split(";")[0]?.trim().toLowerCase();
          } else if (name === "content-length" && h.value) {
            const parsed = Number.parseInt(h.value, 10);
            if (Number.isFinite(parsed) && parsed >= 0) fileSize = parsed;
          }
        }
        if (filename || fileSize !== undefined || mime) {
          const extDetails = details as {
            originUrl?: string;
            documentUrl?: string;
            initiator?: string;
          };
          headerMetaCache.set(details.url, {
            filename,
            mime,
            fileSize,
            referer: extDetails.originUrl || extDetails.documentUrl || extDetails.initiator,
            ts: Date.now(),
          });
        }
        return undefined;
      },
      { urls: ["http://*/*", "https://*/*"], types: ["main_frame", "sub_frame", "other"] },
      ["responseHeaders"],
    );
  }

  // Chromium: onDeterminingFilename gives us the final resolved filename.
  const hasDeterminingFilename =
    typeof (browser.downloads as unknown as { onDeterminingFilename?: unknown })
      .onDeterminingFilename !== "undefined";

  if (hasDeterminingFilename) {
    (
      browser.downloads as unknown as {
        onDeterminingFilename: {
          addListener: (
            cb: (
              item: Browser.downloads.DownloadItem & { finalUrl?: string },
              suggest: () => void,
            ) => boolean | void,
          ) => void;
        };
      }
    ).onDeterminingFilename.addListener((item, suggest) => {
      const url = item.finalUrl || item.url;
      void handleInterceptedDownload(
        item.id,
        url,
        item.filename ? extractFilename(item.filename) : undefined,
        item.mime,
        item.fileSize,
        item.referrer,
      ).finally(() => {
        try {
          suggest();
        } catch {
          // ignore if download was already canceled
        }
      });
      return true;
    });
  } else {
    // Firefox: use downloads.onCreated paired with webRequest header cache.
    browser.downloads.onCreated.addListener((item) => {
      const url = item.url;
      void handleInterceptedDownload(
        item.id,
        url,
        item.filename ? extractFilename(item.filename) : undefined,
        item.mime,
        item.fileSize,
        item.referrer,
        (item as unknown as { cookieStoreId?: string }).cookieStoreId,
      );
    });
  }

  browser.contextMenus.onClicked.addListener(async (info, tab) => {
    if (info.menuItemId === "gdl-batch-page" && tab?.id != null) {
      await openBatchForTab(tab.id, tab.url);
      return;
    }

    if (info.menuItemId === "gdl-grab-link") {
      const settings = await getSettings();
      const profile = getActiveProfile(settings);
      const urls: string[] = [];
      if (info.linkUrl) urls.push(info.linkUrl);
      else if (info.srcUrl) urls.push(info.srcUrl);
      else if (!info.selectionText && (info.pageUrl || tab?.url)) {
        urls.push((info.pageUrl || tab?.url)!);
      }
      try {
        const res = await gdlRpc.grabLinks(profile, {
          urls: urls.length > 0 ? urls : undefined,
          text: info.selectionText || undefined,
        });
        if (settings.showNotifications) {
          browser.notifications.create({
            type: "basic",
            iconUrl: browser.runtime.getURL("/icon/128.png"),
            title: "Sent to gdl LinkGrabber",
            message: `Staged ${res.added.length} link${res.added.length === 1 ? "" : "s"} (${res.total} total)`,
          });
        }
      } catch (err) {
        if (settings.showNotifications) {
          browser.notifications.create({
            type: "basic",
            iconUrl: browser.runtime.getURL("/icon/128.png"),
            title: "LinkGrabber failed",
            message: err instanceof Error ? err.message : String(err),
          });
        }
      }
      return;
    }

    const targetUrl = info.linkUrl || info.srcUrl;
    if (!targetUrl) return;

    const category =
      typeof info.menuItemId === "string" && info.menuItemId.startsWith("gdl-cat:")
        ? info.menuItemId.slice("gdl-cat:".length)
        : undefined;

    try {
      await sendToGdl({
        url: targetUrl,
        referer: info.pageUrl || tab?.url,
        category,
        cookieStoreId: (tab as unknown as { cookieStoreId?: string })?.cookieStoreId,
      });
      await notify(
        "Added to gdl",
        category ? `${extractFilename(targetUrl)} → ${category}` : extractFilename(targetUrl),
      );
    } catch (err) {
      await notify(
        "Could not add to gdl",
        err instanceof Error ? err.message : "Check that gdl daemon is running",
      );
    }
  });

  browser.runtime.onMessage.addListener((msg: RuntimeMessage) => {
    return (async () => {
      switch (msg.type) {
        case "GET_SNAPSHOT":
          return getQueueSnapshot();

        case "TEST_CONNECTION": {
          try {
            const ver = await gdlRpc.getVersion(msg.profile, 3000);
            const cats = await fetchCategoriesSafe(msg.profile);
            return { ok: true, version: ver.version, categoriesCount: cats.length };
          } catch (err) {
            return {
              ok: false,
              error: err instanceof Error ? err.message : "Connection failed",
            };
          }
        }

        case "ADD_URI": {
          const gid = await sendToGdl({
            url: msg.url,
            extraOptions: msg.options,
            cookieStoreId: msg.cookieStoreId,
          });
          return { ok: true, gid };
        }

        case "ADD_BATCH": {
          const gids: string[] = [];
          const errors: string[] = [];
          for (const item of msg.items) {
            try {
              const gid = await sendToGdl({
                url: item.url,
                filename: item.filename,
                category: msg.category,
                dir: msg.dir,
                split: msg.split,
                referer: msg.referer,
              });
              gids.push(gid);
            } catch (err) {
              errors.push(
                `${item.url}: ${err instanceof Error ? err.message : "failed"}`,
              );
            }
          }
          if (gids.length > 0) {
            await notify("Batch queued in gdl", `${gids.length} transfer(s) added`);
          }
          return { ok: errors.length === 0, added: gids.length, errors };
        }

        case "TASK_ACTION": {
          const settings = await getSettings();
          const profile = getActiveProfile(settings);
          switch (msg.action) {
            case "pause":
              if (msg.gid) await gdlRpc.pause(profile, msg.gid);
              break;
            case "unpause":
              if (msg.gid) await gdlRpc.unpause(profile, msg.gid);
              break;
            case "remove":
              if (msg.gid) {
                try {
                  await gdlRpc.remove(profile, msg.gid);
                } catch {
                  await gdlRpc.removeResult(profile, msg.gid);
                }
              }
              break;
            case "retry":
              if (msg.gid) await gdlRpc.retryTask(profile, msg.gid);
              break;
            case "pauseAll":
              await gdlRpc.pauseAll(profile);
              break;
            case "unpauseAll":
              await gdlRpc.unpauseAll(profile);
              break;
            case "purge":
              await gdlRpc.purgeDownloadResult(profile);
              break;
          }
          void refreshBadge();
          return { ok: true };
        }

        case "GET_PENDING_CAPTURE": {
          const key = `${PENDING_PREFIX}${msg.id}`;
          const raw = await browser.storage.local.get(key);
          return raw[key] ?? null;
        }

        case "RESOLVE_CAPTURE": {
          const key = `${PENDING_PREFIX}${msg.id}`;
          const raw = await browser.storage.local.get(key);
          const pending = raw[key] as PendingCapture | undefined;
          await browser.storage.local.remove(key);
          if (!pending) return { ok: false, error: "Capture expired" };

          if (msg.action === "gdl") {
            const gid = await sendToGdl({
              url: pending.url,
              filename: msg.overrides?.filename || pending.filename,
              dir: msg.overrides?.dir,
              category: msg.overrides?.category,
              split: msg.overrides?.split,
              referer: pending.referer,
              cookieStoreId: pending.cookieStoreId,
              authHeaders: {
                cookie: pending.cookieHeader,
                authorization: pending.authorization,
                origin: pending.origin,
                referer: pending.referer,
                userAgent: pending.userAgent,
              },
            });
            await notify("Sent to gdl", msg.overrides?.filename || pending.filename);
            return { ok: true, gid };
          }

          if (msg.action === "browser") {
            bypassUrls.set(pending.url, Date.now() + 30_000);
            await browser.downloads.download({
              url: pending.url,
              filename: msg.overrides?.filename || pending.filename || undefined,
            });
            return { ok: true };
          }

          return { ok: true };
        }

        case "GET_BATCH_SESSION": {
          const key = `${BATCH_PREFIX}${msg.id}`;
          const raw = await browser.storage.local.get(key);
          return raw[key] ?? null;
        }

        case "SET_CAPTURE_ENABLED": {
          const pausedUntil =
            msg.pauseMinutes && msg.pauseMinutes > 0
              ? Date.now() + msg.pauseMinutes * 60_000
              : null;
          await updateSettings((s) => ({
            ...s,
            interception: {
              ...s.interception,
              enabled: msg.enabled,
              pausedUntil,
            },
          }));
          if (pausedUntil) {
            browser.alarms.create(ALARM_RESUME_CAPTURE, { when: pausedUntil });
          } else {
            await browser.alarms.clear(ALARM_RESUME_CAPTURE);
          }
          await refreshBadge();
          return { ok: true };
        }

        case "REFRESH_MENUS":
          await rebuildContextMenus();
          await refreshBadge();
          return { ok: true };

        case "OPEN_BATCH_FOR_ACTIVE_TAB": {
          const [tab] = await browser.tabs.query({ active: true, currentWindow: true });
          if (tab?.id != null) {
            await openBatchForTab(tab.id, tab.url);
            return { ok: true };
          }
          return { ok: false, error: "No active tab" };
        }

        case "GET_MEDIA_STATUS": {
          const settings = await getSettings();
          const profile = getActiveProfile(settings);
          try {
            const status = await gdlRpc.getMediaStatus(profile);
            return { ok: true, status };
          } catch (err) {
            return { ok: false, error: err instanceof Error ? err.message : String(err) };
          }
        }
        case "GET_MEDIA_EXTRACTORS": {
          const settings = await getSettings();
          const profile = getActiveProfile(settings);
          const cacheKey = "gdl_media_extractors_cache_v1";
          const version = msg.ytdlpVersion || "";
          const now = Date.now();
          const TTL_MS = 24 * 60 * 60 * 1000;
          try {
            const stored = await browser.storage.local.get(cacheKey);
            const cached = stored[cacheKey] as
              | { profileId: string; version: string; fetchedAt: number; items: string[] }
              | undefined;
            if (
              cached &&
              cached.profileId === profile.id &&
              cached.version === version &&
              now - cached.fetchedAt < TTL_MS &&
              Array.isArray(cached.items) &&
              cached.items.length > 0
            ) {
              return { ok: true, items: cached.items };
            }
            const res = await gdlRpc.listMediaExtractors(profile, { limit: 10000 });
            const items = Array.isArray(res.items) ? res.items : [];
            if (items.length > 0) {
              await browser.storage.local.set({
                [cacheKey]: { profileId: profile.id, version, fetchedAt: now, items },
              });
            }
            return { ok: true, items };
          } catch (err) {
            return { ok: false, error: err instanceof Error ? err.message : String(err) };
          }
        }

        case "INSPECT_MEDIA": {
          const settings = await getSettings();
          const profile = getActiveProfile(settings);
          try {
            let cookies: string | undefined;
            if (settings.interception.forwardCookies) {
              cookies = await buildCookieHeader(msg.url, msg.cookieStoreId, msg.url);
            }
            const info = await gdlRpc.inspectMedia(profile, {
              url: msg.url,
              cookies,
              userAgent: navigator.userAgent,
            });
            return { ok: true, info };
          } catch (err) {
            return { ok: false, error: err instanceof Error ? err.message : String(err) };
          }
        }

        case "ADD_MEDIA": {
          const settings = await getSettings();
          const profile = getActiveProfile(settings);
          try {
            const payload = { ...msg.payload };
            if (settings.interception.forwardCookies && !payload.cookies && payload.url) {
              payload.cookies = await buildCookieHeader(payload.url, msg.cookieStoreId, payload.url);
            }
            if (!payload.userAgent) {
              payload.userAgent = navigator.userAgent;
            }
            const result = await gdlRpc.addMedia(profile, payload);
            if (settings.showNotifications) {
              browser.notifications.create({
                type: "basic",
                iconUrl: browser.runtime.getURL("/icon/128.png"),
                title: "Sent media to gdl",
                message: result.filename,
              });
            }
            await refreshBadge();
            return { ok: true, result };
          } catch (err) {
            return { ok: false, error: err instanceof Error ? err.message : String(err) };
          }
        }

        case "GRAB_LINKS": {
          const settings = await getSettings();
          const profile = getActiveProfile(settings);
          try {
            const result = await gdlRpc.grabLinks(profile, msg.payload);
            if (settings.showNotifications && result.added.length > 0) {
              browser.notifications.create({
                type: "basic",
                iconUrl: browser.runtime.getURL("/icon/128.png"),
                title: "Sent to gdl LinkGrabber",
                message: `Staged ${result.added.length} link${result.added.length === 1 ? "" : "s"}`,
              });
            }
            return { ok: true, result };
          } catch (err) {
            return { ok: false, error: err instanceof Error ? err.message : String(err) };
          }
        }

        case "INSPECT_PLAYLIST": {
          const settings = await getSettings();
          const profile = getActiveProfile(settings);
          try {
            let cookies: string | undefined;
            if (settings.interception.forwardCookies) {
              cookies = await buildCookieHeader(msg.url, msg.cookieStoreId, msg.url);
            }
            const info = await gdlRpc.inspectPlaylist(profile, {
              url: msg.url,
              cookies,
              userAgent: navigator.userAgent,
            });
            return { ok: true, info };
          } catch (err) {
            return { ok: false, error: err instanceof Error ? err.message : String(err) };
          }
        }

        case "ADD_PLAYLIST": {
          const settings = await getSettings();
          const profile = getActiveProfile(settings);
          try {
            const payload = { ...msg.payload };
            const firstUrl = payload.entries[0]?.url;
            if (settings.interception.forwardCookies && !payload.cookies && firstUrl) {
              payload.cookies = await buildCookieHeader(firstUrl, msg.cookieStoreId, firstUrl);
            }
            if (!payload.userAgent) {
              payload.userAgent = navigator.userAgent;
            }
            const result = await gdlRpc.addPlaylist(profile, payload);
            if (settings.showNotifications) {
              browser.notifications.create({
                type: "basic",
                iconUrl: browser.runtime.getURL("/icon/128.png"),
                title: "Queued playlist in gdl",
                message: `${result.queued.length} item${result.queued.length === 1 ? "" : "s"} queued`,
              });
            }
            await refreshBadge();
            return { ok: true, result };
          } catch (err) {
            return { ok: false, error: err instanceof Error ? err.message : String(err) };
          }
        }
      }
    })();
  });
});

import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  ArrowDown,
  ArrowUp,
  ClipboardPaste,
  Clock,
  ExternalLink,
  Download,
  Film,
  Inbox,
  ListVideo,
  Layers,
  Pause,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  Settings,
  Shield,
  ShieldOff,
  Trash2,
  WifiOff,
} from "lucide-react";
import { formatBytes, formatEta, formatSpeed, getTaskDisplayName } from "../../lib/format";
import { buildExtractorIndex, matchUrlAgainstExtractors } from "../../lib/mediaSites";
import {
  getActiveProfile,
  getSettings,
  isCaptureActive,
  saveSettings,
} from "../../lib/storage";
import { applyTheme } from "../../lib/theme";
import type {
  Aria2TaskStatus,
  ExtensionSettings,
  AddMediaResult,
  AddPlaylistResult,
  GrabLinksResult,
  PlaylistInfo,
  MediaInfo,
  MediaStatus,
  QueueSnapshot,
  RuntimeMessage,
} from "../../lib/types";

type TabKey = "active" | "waiting" | "done";

function sendMsg<T = unknown>(msg: RuntimeMessage): Promise<T> {
  return browser.runtime.sendMessage(msg) as Promise<T>;
}

export function App() {
  const [settings, setSettings] = useState<ExtensionSettings | null>(null);
  const [snapshot, setSnapshot] = useState<QueueSnapshot | null>(null);
  const [tab, setTab] = useState<TabKey>("active");
  const [urlInput, setUrlInput] = useState("");
  const [selectedCategory, setSelectedCategory] = useState("");
  const [adding, setAdding] = useState(false);
  const [feedback, setFeedback] = useState<{ kind: "ok" | "err"; text: string } | null>(null);
  const [mediaStatus, setMediaStatus] = useState<MediaStatus | null>(null);
  const [mediaExtractors, setMediaExtractors] = useState<string[]>([]);
  const [activeTabUrl, setActiveTabUrl] = useState<string>("");
  const [activeTabCookieStoreId, setActiveTabCookieStoreId] = useState<string | undefined>(undefined);
  const [mediaInfo, setMediaInfo] = useState<MediaInfo | null>(null);
  const [selectedMediaFormatId, setSelectedMediaFormatId] = useState<string>("");
  const [mediaLoading, setMediaLoading] = useState(false);
  const [mediaDownloading, setMediaDownloading] = useState(false);
  const [grabbing, setGrabbing] = useState(false);
  const [playlistInfo, setPlaylistInfo] = useState<PlaylistInfo | null>(null);
  const [playlistLoading, setPlaylistLoading] = useState(false);
  const [playlistQueueing, setPlaylistQueueing] = useState(false);

  const loadAll = useCallback(async () => {
    const [cfg, snap] = await Promise.all([
      getSettings(),
      sendMsg<QueueSnapshot>({ type: "GET_SNAPSHOT" }),
    ]);
    setSettings(cfg);
    applyTheme(cfg.theme);
    setSnapshot(snap);
    const [tabs, mResp] = await Promise.all([
      browser.tabs.query({ active: true, currentWindow: true }),
      sendMsg<{ ok: boolean; status?: MediaStatus }>({ type: "GET_MEDIA_STATUS" }).catch(() => ({
        ok: false,
      })),
    ]);
    const currentTab = tabs[0];
    if (currentTab?.url && /^https?:\/\//i.test(currentTab.url)) {
      setActiveTabUrl(currentTab.url);
      setActiveTabCookieStoreId(
        (currentTab as { cookieStoreId?: string }).cookieStoreId,
      );
    }
    if (mResp && "status" in mResp && mResp.ok && mResp.status) {
      setMediaStatus(mResp.status);
      if (mResp.status.enabled && mResp.status.ytdlpFound) {
        const extResp = await sendMsg<{ ok: boolean; items?: string[] }>({
          type: "GET_MEDIA_EXTRACTORS",
          ytdlpVersion: mResp.status.ytdlpVersion,
        }).catch(() => ({ ok: false as const }));
        if (extResp && "items" in extResp && extResp.ok && Array.isArray(extResp.items)) {
          setMediaExtractors(extResp.items);
        }
      }
    }
  }, []);

  useEffect(() => {
    void loadAll();
    const timer = window.setInterval(() => {
      void sendMsg<QueueSnapshot>({ type: "GET_SNAPSHOT" }).then(setSnapshot);
    }, 1500);
    return () => window.clearInterval(timer);
  }, [loadAll]);

  const showToast = (kind: "ok" | "err", text: string) => {
    setFeedback({ kind, text });
    window.setTimeout(() => setFeedback(null), 2600);
  };

  const activeProfile = settings ? getActiveProfile(settings) : null;
  const extractorIndex = useMemo(() => buildExtractorIndex(mediaExtractors), [mediaExtractors]);
  const supportedMediaSite = useMemo(
    () => matchUrlAgainstExtractors(activeTabUrl, extractorIndex),
    [activeTabUrl, extractorIndex],
  );
  const isPlaylistUrl = useMemo(
    () => /[?&]list=|\/playlist\b|\/sets\/|\/album\//i.test(activeTabUrl),
    [activeTabUrl],
  );
  const captureOn = settings ? isCaptureActive(settings) : false;
  const pausedMinsLeft =
    settings?.interception.pausedUntil && settings.interception.pausedUntil > Date.now()
      ? Math.ceil((settings.interception.pausedUntil - Date.now()) / 60_000)
      : 0;

  const handleToggleCapture = async () => {
    if (!settings) return;
    const nextEnabled = !captureOn;
    await sendMsg({ type: "SET_CAPTURE_ENABLED", enabled: nextEnabled, pauseMinutes: null });
    await loadAll();
  };

  const handlePause15m = async () => {
    await sendMsg({ type: "SET_CAPTURE_ENABLED", enabled: true, pauseMinutes: 15 });
    await loadAll();
    showToast("ok", "Capture paused for 15 min");
  };

  const handleSwitchProfile = async (profileId: string) => {
    if (!settings) return;
    const next = { ...settings, activeProfileId: profileId };
    await saveSettings(next);
    setSettings(next);
    await sendMsg({ type: "REFRESH_MENUS" });
    await loadAll();
  };

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = urlInput.trim();
    if (!trimmed) return;
    setAdding(true);
    try {
      const options: Record<string, string> = {};
      if (selectedCategory) options["category"] = selectedCategory;
      await sendMsg({ type: "ADD_URI", url: trimmed, options });
      setUrlInput("");
      showToast("ok", "Queued in gdl");
      const snap = await sendMsg<QueueSnapshot>({ type: "GET_SNAPSHOT" });
      setSnapshot(snap);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "Failed to add");
    } finally {
      setAdding(false);
    }
  };

  const handleGrabToLinkGrabber = async () => {
    const trimmed = urlInput.trim();
    if (!trimmed) return;
    setGrabbing(true);
    try {
      const resp = await sendMsg<{ ok: boolean; result?: GrabLinksResult; error?: string }>({
        type: "GRAB_LINKS",
        payload: {
          text: trimmed,
          category: selectedCategory || undefined,
        },
      });
      if (!resp.ok || !resp.result) {
        showToast("err", resp.error || "Failed to send to LinkGrabber");
        return;
      }
      setUrlInput("");
      const count = resp.result.added.length;
      showToast("ok", `Staged ${count} link${count === 1 ? "" : "s"} in LinkGrabber`);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "LinkGrabber failed");
    } finally {
      setGrabbing(false);
    }
  };

  const handleInspectPlaylist = async () => {
    if (!activeTabUrl) return;
    setPlaylistLoading(true);
    try {
      const resp = await sendMsg<{ ok: boolean; info?: PlaylistInfo; error?: string }>({
        type: "INSPECT_PLAYLIST",
        url: activeTabUrl,
        cookieStoreId: activeTabCookieStoreId,
      });
      if (!resp.ok || !resp.info || resp.info.entries.length === 0) {
        showToast("err", resp.error || "No playlist items found on this tab");
        return;
      }
      setMediaInfo(null);
      setPlaylistInfo(resp.info);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "Playlist inspect failed");
    } finally {
      setPlaylistLoading(false);
    }
  };

  const handleQueuePlaylist = async () => {
    if (!playlistInfo || playlistInfo.entries.length === 0) return;
    setPlaylistQueueing(true);
    try {
      const resp = await sendMsg<{ ok: boolean; result?: AddPlaylistResult; error?: string }>({
        type: "ADD_PLAYLIST",
        payload: {
          playlistTitle: playlistInfo.title,
          entries: playlistInfo.entries.map((e) => ({ url: e.url, title: e.title })),
          createSubdir: true,
          category: selectedCategory || undefined,
        },
        cookieStoreId: activeTabCookieStoreId,
      });
      if (!resp.ok || !resp.result) {
        showToast("err", resp.error || "Failed to queue playlist");
        return;
      }
      showToast(
        "ok",
        `Queued ${resp.result.queued.length} item${resp.result.queued.length === 1 ? "" : "s"}`,
      );
      setPlaylistInfo(null);
      const snap = await sendMsg<QueueSnapshot>({ type: "GET_SNAPSHOT" });
      setSnapshot(snap);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "Failed to queue playlist");
    } finally {
      setPlaylistQueueing(false);
    }
  };

  const handlePaste = async () => {
    try {
      const text = (await navigator.clipboard.readText()).trim();
      if (text) setUrlInput(text);
    } catch {
      showToast("err", "Clipboard access blocked");
    }
  };

  const handleGrabCurrentTab = async () => {
    if (!activeTabUrl) return;
    setMediaLoading(true);
    try {
      const resp = await sendMsg<{ ok: boolean; info?: MediaInfo; error?: string }>({
        type: "INSPECT_MEDIA",
        url: activeTabUrl,
        cookieStoreId: activeTabCookieStoreId,
      });
      if (!resp.ok || !resp.info) {
        showToast("err", resp.error || "Could not extract media from this tab");
        return;
      }
      setMediaInfo(resp.info);
      setSelectedMediaFormatId(resp.info.formats[0]?.id ?? "");
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "Media inspect failed");
    } finally {
      setMediaLoading(false);
    }
  };

  const handleDownloadMedia = async () => {
    if (!mediaInfo) return;
    const chosen =
      mediaInfo.formats.find((f) => f.id === selectedMediaFormatId) ?? mediaInfo.formats[0];
    if (!chosen) return;
    setMediaDownloading(true);
    try {
      const resp = await sendMsg<{ ok: boolean; result?: AddMediaResult; error?: string }>({
        type: "ADD_MEDIA",
        payload: {
          url: mediaInfo.webpageUrl || activeTabUrl,
          title: mediaInfo.title,
          filename: mediaInfo.filenameBase,
          category: selectedCategory || undefined,
          formatId: chosen.id,
          format: chosen,
        },
        cookieStoreId: activeTabCookieStoreId,
      });
      if (!resp.ok) {
        showToast("err", resp.error || "Failed to queue media");
        return;
      }
      showToast("ok", `Queued ${resp.result?.filename ?? "media"}`);
      setMediaInfo(null);
      const snap = await sendMsg<QueueSnapshot>({ type: "GET_SNAPSHOT" });
      setSnapshot(snap);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "Failed to queue media");
    } finally {
      setMediaDownloading(false);
    }
  };

  const handleTaskAction = async (
    action: "pause" | "unpause" | "remove" | "retry" | "pauseAll" | "unpauseAll" | "purge",
    gid?: string,
  ) => {
    try {
      await sendMsg({ type: "TASK_ACTION", action, gid });
      const snap = await sendMsg<QueueSnapshot>({ type: "GET_SNAPSHOT" });
      setSnapshot(snap);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "Action failed");
    }
  };

  const tasks: Aria2TaskStatus[] = useMemo(() => {
    if (!snapshot) return [];
    if (tab === "active") return snapshot.active;
    if (tab === "waiting") return snapshot.waiting;
    return snapshot.stopped;
  }, [snapshot, tab]);

  const downSpeed = Number(snapshot?.stat?.downloadSpeed ?? 0);
  const upSpeed = Number(snapshot?.stat?.uploadSpeed ?? 0);

  return (
    <div
      className="flex flex-col w-[396px] h-[540px] select-none overflow-hidden"
      style={{ backgroundColor: "var(--bg)", color: "var(--fg)" }}
    >
      {/* Header */}
      <header
        className="flex items-center justify-between px-3.5 py-2.5 border-b"
        style={{ backgroundColor: "var(--surface)", borderColor: "var(--border)" }}
      >
        <div className="flex items-center gap-2 min-w-0">
          <div
            className="w-7 h-7 rounded-lg flex items-center justify-center font-bold text-xs tracking-tight shrink-0"
            style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
          >
            gdl
          </div>
          <div className="min-w-0">
            <div className="flex items-center gap-1.5">
              {settings && settings.profiles.length > 1 ? (
                <select
                  value={settings.activeProfileId}
                  onChange={(e) => void handleSwitchProfile(e.target.value)}
                  className="text-xs font-semibold bg-transparent outline-none cursor-pointer truncate max-w-[120px]"
                  style={{ color: "var(--fg)" }}
                >
                  {settings.profiles.map((p) => (
                    <option key={p.id} value={p.id} style={{ backgroundColor: "var(--surface)" }}>
                      {p.name}
                    </option>
                  ))}
                </select>
              ) : (
                <span className="text-xs font-semibold truncate">
                  {activeProfile?.name ?? "Local gdl"}
                </span>
              )}
              <span
                className="w-2 h-2 rounded-full shrink-0"
                style={{
                  backgroundColor: snapshot?.online ? "var(--success)" : "var(--danger)",
                }}
                title={snapshot?.online ? `Connected (v${snapshot.version})` : "Daemon offline"}
              />
            </div>
            <div className="flex items-center gap-2 text-[11px] font-mono-num" style={{ color: "var(--muted)" }}>
              {snapshot?.online ? (
                <>
                  <span className="inline-flex items-center gap-0.5">
                    <ArrowDown className="w-3 h-3" style={{ color: "var(--accent)" }} />
                    {formatSpeed(downSpeed)}
                  </span>
                  {upSpeed > 0 && (
                    <span className="inline-flex items-center gap-0.5">
                      <ArrowUp className="w-3 h-3" style={{ color: "var(--success)" }} />
                      {formatSpeed(upSpeed)}
                    </span>
                  )}
                </>
              ) : (
                <span>Daemon offline</span>
              )}
            </div>
          </div>
        </div>

        <div className="flex items-center gap-1">
          <button
            type="button"
            onClick={() => void handleToggleCapture()}
            title={
              captureOn
                ? "Auto-capture enabled (click to disable)"
                : pausedMinsLeft > 0
                  ? `Paused for ${pausedMinsLeft}m (click to resume)`
                  : "Auto-capture disabled (click to enable)"
            }
            className="inline-flex items-center gap-1 px-2 py-1 rounded-md text-[11px] font-medium border transition-colors cursor-pointer"
            style={{
              backgroundColor: captureOn ? "rgba(52, 211, 153, 0.12)" : "var(--surface-2)",
              borderColor: captureOn ? "rgba(52, 211, 153, 0.35)" : "var(--border)",
              color: captureOn ? "var(--success)" : "var(--muted)",
            }}
          >
            {captureOn ? <Shield className="w-3.5 h-3.5" /> : <ShieldOff className="w-3.5 h-3.5" />}
            {captureOn ? "On" : pausedMinsLeft > 0 ? `${pausedMinsLeft}m` : "Off"}
          </button>

          {captureOn && (
            <button
              type="button"
              onClick={() => void handlePause15m()}
              title="Pause auto-capture for 15 minutes"
              className="p-1.5 rounded-md hover:opacity-80 cursor-pointer"
              style={{ color: "var(--muted)" }}
            >
              <Clock className="w-3.5 h-3.5" />
            </button>
          )}

          <button
            type="button"
            onClick={() => void sendMsg({ type: "OPEN_BATCH_FOR_ACTIVE_TAB" })}
            title="Batch grab links from current page"
            className="p-1.5 rounded-md hover:opacity-80 cursor-pointer"
            style={{ color: "var(--muted)" }}
          >
            <Layers className="w-3.5 h-3.5" />
          </button>

          {activeProfile?.webUiUrl && (
            <button
              type="button"
              onClick={() => void browser.tabs.create({ url: activeProfile.webUiUrl })}
              title="Open gdl Web UI"
              className="p-1.5 rounded-md hover:opacity-80 cursor-pointer"
              style={{ color: "var(--muted)" }}
            >
              <ExternalLink className="w-3.5 h-3.5" />
            </button>
          )}

          <button
            type="button"
            onClick={() => void browser.runtime.openOptionsPage()}
            title="Extension settings"
            className="p-1.5 rounded-md hover:opacity-80 cursor-pointer"
            style={{ color: "var(--muted)" }}
          >
            <Settings className="w-3.5 h-3.5" />
          </button>
        </div>
      </header>

      {/* Quick Add Bar */}
      <form
        onSubmit={(e) => void handleAdd(e)}
        className="px-3.5 py-2.5 border-b space-y-2"
        style={{ backgroundColor: "var(--surface)", borderColor: "var(--border)" }}
      >
        <div className="flex items-center gap-1.5">
          <div
            className="flex-1 flex items-center rounded-lg border px-2.5 py-1.5 gap-1.5"
            style={{ backgroundColor: "var(--field)", borderColor: "var(--border)" }}
          >
            <input
              type="text"
              value={urlInput}
              onChange={(e) => setUrlInput(e.target.value)}
              placeholder="Paste HTTP, FTP, or magnet: link…"
              className="w-full bg-transparent text-xs outline-none"
              style={{ color: "var(--fg)" }}
            />
            <button
              type="button"
              onClick={() => void handlePaste()}
              title="Paste from clipboard"
              className="p-0.5 rounded hover:opacity-80 cursor-pointer shrink-0"
              style={{ color: "var(--muted)" }}
            >
              <ClipboardPaste className="w-3.5 h-3.5" />
            </button>
          </div>
          <button
            type="submit"
            disabled={adding || !urlInput.trim() || !snapshot?.online}
            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-semibold disabled:opacity-40 cursor-pointer shrink-0"
            style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
          >
            <Plus className="w-3.5 h-3.5" />
            Add
          </button>
          <button
            type="button"
            disabled={grabbing || !urlInput.trim() || !snapshot?.online}
            onClick={() => void handleGrabToLinkGrabber()}
            title="Send to LinkGrabber"
            className="inline-flex items-center gap-1 px-2 py-1.5 rounded-lg text-xs font-medium border disabled:opacity-40 cursor-pointer shrink-0"
            style={{
              backgroundColor: "var(--surface-2)",
              borderColor: "var(--border)",
              color: "var(--fg)",
            }}
          >
            <Inbox className="w-3.5 h-3.5" />
            Grab
          </button>
        </div>

        {snapshot?.categories && snapshot.categories.length > 0 && (
          <div className="flex items-center gap-1.5 overflow-x-auto pb-0.5">
            <button
              type="button"
              onClick={() => setSelectedCategory("")}
              className="px-2 py-0.5 rounded-full text-[11px] font-medium border shrink-0 cursor-pointer"
              style={{
                backgroundColor: selectedCategory === "" ? "var(--surface-3)" : "transparent",
                borderColor: selectedCategory === "" ? "var(--accent)" : "var(--border)",
                color: selectedCategory === "" ? "var(--fg)" : "var(--muted)",
              }}
            >
              Default
            </button>
            {snapshot.categories.map((cat) => {
              const active = selectedCategory === cat.name;
              return (
                <button
                  key={cat.name}
                  type="button"
                  onClick={() => setSelectedCategory(active ? "" : cat.name)}
                  className="px-2 py-0.5 rounded-full text-[11px] font-medium border shrink-0 cursor-pointer"
                  style={{
                    backgroundColor: active ? "var(--surface-3)" : "transparent",
                    borderColor: active ? "var(--accent)" : "var(--border)",
                    color: active ? "var(--fg)" : "var(--muted)",
                  }}
                >
                  {cat.name}
                </button>
              );
            })}
          </div>
        )}
      </form>

      {/* Media Grabber (yt-dlp) for Current Tab (supported media sites only) */}
      {snapshot?.online &&
        mediaStatus?.enabled &&
        mediaStatus.ytdlpFound &&
        (supportedMediaSite || mediaInfo || playlistInfo) && (
        <div
          className="px-3.5 py-2 border-b space-y-2"
          style={{ backgroundColor: "var(--surface-2)", borderColor: "var(--border)" }}
        >
          {playlistInfo ? (
            <div className="space-y-1.5">
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0 flex-1">
                  <div className="text-[11px] font-semibold truncate" title={playlistInfo.title}>
                    {playlistInfo.title || "Playlist"}
                  </div>
                  <div className="text-[10px]" style={{ color: "var(--muted)" }}>
                    {playlistInfo.entries.length} item{playlistInfo.entries.length === 1 ? "" : "s"} ·{" "}
                    {playlistInfo.extractor || "Playlist"}
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => setPlaylistInfo(null)}
                  className="text-[10px] px-1 cursor-pointer"
                  style={{ color: "var(--muted)" }}
                >
                  ✕
                </button>
              </div>
              <div className="flex items-center justify-end gap-1.5">
                <button
                  type="button"
                  disabled={playlistQueueing}
                  onClick={() => void handleQueuePlaylist()}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-[11px] font-semibold cursor-pointer disabled:opacity-50"
                  style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
                >
                  <Download className="w-3 h-3" />
                  {playlistQueueing ? "Queueing…" : `Queue All (${playlistInfo.entries.length})`}
                </button>
              </div>
            </div>
          ) : !mediaInfo ? (
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 min-w-0 text-[11px]" style={{ color: "var(--muted)" }}>
                <Film className="w-3.5 h-3.5 shrink-0" style={{ color: "var(--accent)" }} />
                <span className="truncate">
                  {supportedMediaSite?.label ?? "Media detected on this tab"}
                </span>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {isPlaylistUrl && (
                  <button
                    type="button"
                    disabled={playlistLoading}
                    onClick={() => void handleInspectPlaylist()}
                    className="inline-flex items-center gap-1 px-2 py-1 rounded-md text-[11px] font-medium border cursor-pointer disabled:opacity-50"
                    style={{
                      backgroundColor: "var(--surface)",
                      borderColor: "var(--border)",
                      color: "var(--fg)",
                    }}
                  >
                    <ListVideo className="w-3 h-3" />
                    {playlistLoading ? "…" : "Playlist"}
                  </button>
                )}
                <button
                  type="button"
                  disabled={mediaLoading}
                  onClick={() => void handleGrabCurrentTab()}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-[11px] font-semibold cursor-pointer disabled:opacity-50"
                  style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
                >
                  {mediaLoading ? "Inspecting…" : "Grab Media"}
                </button>
              </div>
            </div>
          ) : (
            <div className="space-y-1.5">
              <div className="flex items-start gap-2">
                {mediaInfo.thumbnail && (
                  <img
                    src={mediaInfo.thumbnail}
                    alt=""
                    className="w-14 h-9 rounded object-cover shrink-0 border"
                    style={{ borderColor: "var(--border)" }}
                  />
                )}
                <div className="min-w-0 flex-1">
                  <div className="text-[11px] font-semibold truncate" title={mediaInfo.title}>
                    {mediaInfo.title}
                  </div>
                  <div className="text-[10px]" style={{ color: "var(--muted)" }}>
                    {mediaInfo.extractorKey || "Media"} · Valid formats with audio
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => setMediaInfo(null)}
                  className="text-[10px] px-1 cursor-pointer"
                  style={{ color: "var(--muted)" }}
                >
                  ✕
                </button>
              </div>
              {mediaInfo.formats.length > 0 ? (
                <div className="flex items-center gap-1.5">
                  <select
                    value={selectedMediaFormatId}
                    onChange={(e) => setSelectedMediaFormatId(e.target.value)}
                    className="flex-1 min-w-0 rounded-md border px-2 py-1 text-[11px] font-mono outline-none"
                    style={{
                      backgroundColor: "var(--field)",
                      borderColor: "var(--border)",
                      color: "var(--fg)",
                    }}
                  >
                    {mediaInfo.formats.map((f) => (
                      <option key={f.id} value={f.id} style={{ backgroundColor: "var(--surface)" }}>
                        {f.label}
                      </option>
                    ))}
                  </select>
                  <button
                    type="button"
                    disabled={mediaDownloading}
                    onClick={() => void handleDownloadMedia()}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-[11px] font-semibold cursor-pointer disabled:opacity-50 shrink-0"
                    style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
                  >
                    <Download className="w-3 h-3" />
                    {mediaDownloading ? "…" : "Save"}
                  </button>
                </div>
              ) : (
                <div className="text-[11px]" style={{ color: "var(--muted)" }}>
                  No downloadable formats with audio found.
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {/* Tabs + Global Queue Actions */}
      <div
        className="flex items-center justify-between px-3.5 py-2 border-b"
        style={{ borderColor: "var(--border)" }}
      >
        <div
          className="inline-flex p-0.5 rounded-lg border"
          style={{ backgroundColor: "var(--surface)", borderColor: "var(--border)" }}
        >
          {(
            [
              ["active", "Active", snapshot?.active.length ?? 0],
              ["waiting", "Queued", snapshot?.waiting.length ?? 0],
              ["done", "Done", snapshot?.stopped.length ?? 0],
            ] as const
          ).map(([key, label, count]) => {
            const selected = tab === key;
            return (
              <button
                key={key}
                type="button"
                onClick={() => setTab(key)}
                className="px-2.5 py-1 rounded-md text-[11px] font-medium transition-colors cursor-pointer"
                style={{
                  backgroundColor: selected ? "var(--surface-3)" : "transparent",
                  color: selected ? "var(--fg)" : "var(--muted)",
                }}
              >
                {label}
                {count > 0 && (
                  <span className="ml-1 font-mono-num opacity-75">{count}</span>
                )}
              </button>
            );
          })}
        </div>

        <div className="flex items-center gap-1">
          {tab === "active" && (snapshot?.active.length ?? 0) > 0 && (
            <button
              type="button"
              onClick={() => void handleTaskAction("pauseAll")}
              title="Pause all"
              className="px-2 py-1 rounded-md text-[11px] font-medium hover:opacity-80 cursor-pointer"
              style={{ color: "var(--muted)" }}
            >
              Pause all
            </button>
          )}
          {tab === "waiting" && (snapshot?.waiting.length ?? 0) > 0 && (
            <button
              type="button"
              onClick={() => void handleTaskAction("unpauseAll")}
              title="Resume all"
              className="px-2 py-1 rounded-md text-[11px] font-medium hover:opacity-80 cursor-pointer"
              style={{ color: "var(--muted)" }}
            >
              Resume all
            </button>
          )}
          {tab === "done" && (snapshot?.stopped.length ?? 0) > 0 && (
            <button
              type="button"
              onClick={() => void handleTaskAction("purge")}
              title="Clear completed list"
              className="px-2 py-1 rounded-md text-[11px] font-medium hover:opacity-80 cursor-pointer"
              style={{ color: "var(--muted)" }}
            >
              Clear
            </button>
          )}
          <button
            type="button"
            onClick={() => void loadAll()}
            title="Refresh"
            className="p-1 rounded-md hover:opacity-80 cursor-pointer"
            style={{ color: "var(--muted)" }}
          >
            <RefreshCw className="w-3.5 h-3.5" />
          </button>
        </div>
      </div>

      {/* Transfer List */}
      <main className="flex-1 overflow-y-auto px-3 py-2.5 space-y-2">
        {snapshot && !snapshot.online ? (
          <div className="h-full flex flex-col items-center justify-center text-center px-6 gap-2.5">
            <WifiOff className="w-7 h-7" style={{ color: "var(--danger)" }} />
            <div className="text-sm font-semibold">Cannot reach gdl daemon</div>
            <p className="text-xs leading-relaxed" style={{ color: "var(--muted)" }}>
              Start your daemon with{" "}
              <code
                className="px-1.5 py-0.5 rounded font-mono-num text-[11px]"
                style={{ backgroundColor: "var(--surface-2)", color: "var(--fg)" }}
              >
                gdl --enable-rpc
              </code>{" "}
              or update the RPC URL in Settings.
            </p>
            <div className="flex items-center gap-2 pt-1">
              <button
                type="button"
                onClick={() => void loadAll()}
                className="px-3 py-1.5 rounded-lg text-xs font-medium border cursor-pointer"
                style={{ borderColor: "var(--border)", backgroundColor: "var(--surface)" }}
              >
                Retry
              </button>
              <button
                type="button"
                onClick={() => void browser.runtime.openOptionsPage()}
                className="px-3 py-1.5 rounded-lg text-xs font-semibold cursor-pointer"
                style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
              >
                Open Settings
              </button>
            </div>
          </div>
        ) : tasks.length === 0 ? (
          <div
            className="h-full flex flex-col items-center justify-center text-center px-6 gap-1.5"
            style={{ color: "var(--muted)" }}
          >
            <div className="text-xs font-medium">
              {tab === "active"
                ? "No active transfers"
                : tab === "waiting"
                  ? "No queued or paused transfers"
                  : "No recent finished transfers"}
            </div>
            <div className="text-[11px] opacity-80">
              {captureOn
                ? "Browser downloads will hand off to gdl automatically."
                : "Auto-capture is paused. Paste a URL above or right-click any link."}
            </div>
          </div>
        ) : (
          tasks.map((task) => {
            const total = Number(task.totalLength || 0);
            const done = Number(task.completedLength || 0);
            const speed = Number(task.downloadSpeed || 0);
            const pct = total > 0 ? Math.min(100, (done / total) * 100) : task.status === "complete" ? 100 : 0;
            const name = getTaskDisplayName(task);
            const isError = task.status === "error";
            const isPaused = task.status === "paused";
            const isComplete = task.status === "complete";

            return (
              <div
                key={task.gid}
                className="rounded-lg border p-2.5 space-y-1.5"
                style={{ backgroundColor: "var(--surface)", borderColor: "var(--border)" }}
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-medium truncate" title={name}>
                      {name}
                    </div>
                    <div className="flex items-center gap-2 text-[11px] font-mono-num mt-0.5" style={{ color: "var(--muted)" }}>
                      <span>
                        {formatBytes(done)}
                        {total > 0 ? ` / ${formatBytes(total)}` : ""}
                      </span>
                      {task.status === "active" && speed > 0 && (
                        <>
                          <span style={{ color: "var(--accent)" }}>{formatSpeed(speed)}</span>
                          <span>{formatEta(total - done, speed)}</span>
                        </>
                      )}
                      {task.category && (
                        <span
                          className="px-1.5 py-0 rounded text-[10px]"
                          style={{ backgroundColor: "var(--surface-2)", color: "var(--fg)" }}
                        >
                          {task.category}
                        </span>
                      )}
                    </div>
                  </div>

                  <div className="flex items-center gap-0.5 shrink-0">
                    {task.status === "active" && (
                      <button
                        type="button"
                        onClick={() => void handleTaskAction("pause", task.gid)}
                        title="Pause"
                        className="p-1 rounded hover:opacity-80 cursor-pointer"
                        style={{ color: "var(--muted)" }}
                      >
                        <Pause className="w-3.5 h-3.5" />
                      </button>
                    )}
                    {(isPaused || task.status === "waiting") && (
                      <button
                        type="button"
                        onClick={() => void handleTaskAction("unpause", task.gid)}
                        title="Resume"
                        className="p-1 rounded hover:opacity-80 cursor-pointer"
                        style={{ color: "var(--accent)" }}
                      >
                        <Play className="w-3.5 h-3.5" />
                      </button>
                    )}
                    {isError && (
                      <button
                        type="button"
                        onClick={() => void handleTaskAction("retry", task.gid)}
                        title="Retry"
                        className="p-1 rounded hover:opacity-80 cursor-pointer"
                        style={{ color: "var(--warning)" }}
                      >
                        <RotateCcw className="w-3.5 h-3.5" />
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => void handleTaskAction("remove", task.gid)}
                      title="Remove"
                      className="p-1 rounded hover:opacity-80 cursor-pointer"
                      style={{ color: "var(--muted)" }}
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  </div>
                </div>

                {/* Progress Bar */}
                <div
                  className="h-1.5 w-full rounded-full overflow-hidden"
                  style={{ backgroundColor: "var(--track)" }}
                >
                  <div
                    className="h-full rounded-full transition-all duration-300"
                    style={{
                      width: `${pct.toFixed(1)}%`,
                      backgroundColor: isError
                        ? "var(--danger)"
                        : isComplete
                          ? "var(--success)"
                          : isPaused
                            ? "var(--warning)"
                            : "var(--accent)",
                    }}
                  />
                </div>

                {isError && task.errorMessage && (
                  <div className="text-[11px] truncate" style={{ color: "var(--danger)" }} title={task.errorMessage}>
                    {task.errorMessage}
                  </div>
                )}
              </div>
            );
          })
        )}
      </main>

      {/* Subtle Toast Footer */}
      {feedback && (
        <div
          className="px-3.5 py-1.5 text-[11px] font-medium border-t"
          style={{
            backgroundColor:
              feedback.kind === "ok"
                ? "rgba(52, 211, 153, 0.12)"
                : "rgba(248, 113, 113, 0.14)",
            borderColor: "var(--border)",
            color: feedback.kind === "ok" ? "var(--success)" : "var(--danger)",
          }}
        >
          {feedback.text}
        </div>
      )}
    </div>
  );
}

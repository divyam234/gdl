import { getSettings } from "../lib/storage";
import type { AddMediaResult, MediaFormatOption, MediaInfo, MediaStatus } from "../lib/types";

const BUTTON_ID = "gdl-yt-download-root";

export default defineContentScript({
  matches: ["*://*.youtube.com/*"],
  runAt: "document_idle",
  async main() {
    const settings = await getSettings();
    if (!settings.youtubeButton) return;

    let lastUrl = "";
    let cachedUrl = "";
    let cachedInfo: MediaInfo | null = null;

    const isVideoPage = () =>
      location.pathname === "/watch" || location.pathname.startsWith("/shorts/");

    const removeExisting = () => {
      document.getElementById(BUTTON_ID)?.remove();
    };

    const mountButton = () => {
      if (!isVideoPage()) {
        removeExisting();
        return;
      }
      if (document.getElementById(BUTTON_ID)) return;

      const actionsBar =
        document.querySelector("ytd-watch-metadata #top-level-buttons-computed") ||
        document.querySelector("#actions-inner #top-level-buttons-computed") ||
        document.querySelector("#actions #top-level-buttons-computed") ||
        document.querySelector("ytd-reel-player-overlay-renderer #actions");
      if (!actionsBar) return;

      const root = document.createElement("div");
      root.id = BUTTON_ID;
      root.style.cssText =
        "position:relative;display:inline-flex;align-items:center;margin-left:8px;font-family:Roboto,Arial,sans-serif;z-index:2000;";

      const btn = document.createElement("button");
      btn.type = "button";
      btn.textContent = "⬇ gdl";
      btn.title = "Download video with audio via gdl";
      btn.style.cssText =
        "display:inline-flex;align-items:center;gap:6px;height:36px;padding:0 14px;border-radius:18px;border:none;cursor:pointer;font-size:13px;font-weight:600;background:#3b82f6;color:#fff;transition:opacity .15s;";
      btn.onmouseenter = () => {
        btn.style.opacity = "0.9";
      };
      btn.onmouseleave = () => {
        btn.style.opacity = "1";
      };

      const panel = document.createElement("div");
      panel.style.cssText =
        "display:none;position:absolute;top:42px;right:0;width:320px;background:#141418;color:#f4f4f5;border:1px solid #2e2e36;border-radius:12px;box-shadow:0 12px 32px rgba(0,0,0,.45);padding:12px;z-index:99999;";

      const header = document.createElement("div");
      header.style.cssText =
        "display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;font-size:12px;font-weight:600;";
      header.innerHTML = `<span>Download via gdl (with audio)</span>`;

      const closeBtn = document.createElement("button");
      closeBtn.type = "button";
      closeBtn.textContent = "✕";
      closeBtn.style.cssText =
        "background:transparent;border:none;color:#a1a1aa;cursor:pointer;font-size:13px;padding:2px 4px;";
      closeBtn.onclick = () => {
        panel.style.display = "none";
      };
      header.appendChild(closeBtn);

      const statusEl = document.createElement("div");
      statusEl.style.cssText = "font-size:12px;color:#a1a1aa;padding:6px 0;";

      const selectEl = document.createElement("select");
      selectEl.style.cssText =
        "display:none;width:100%;padding:7px 8px;border-radius:8px;border:1px solid #33333d;background:#1c1c22;color:#f4f4f5;font-size:12px;font-family:monospace;margin-bottom:8px;";

      const dlBtn = document.createElement("button");
      dlBtn.type = "button";
      dlBtn.textContent = "Send to gdl";
      dlBtn.style.cssText =
        "display:none;width:100%;padding:8px 12px;border-radius:8px;border:none;background:#3b82f6;color:#fff;font-size:12px;font-weight:600;cursor:pointer;";

      let currentFormats: MediaFormatOption[] = [];

      dlBtn.onclick = async () => {
        const chosen = currentFormats.find((f) => f.id === selectEl.value) ?? currentFormats[0];
        if (!chosen || !cachedInfo) return;
        dlBtn.disabled = true;
        dlBtn.textContent = "Sending…";
        try {
          const resp = (await browser.runtime.sendMessage({
            type: "ADD_MEDIA",
            payload: {
              url: location.href,
              title: cachedInfo.title,
              filename: cachedInfo.filenameBase,
              formatId: chosen.id,
              format: chosen,
            },
          })) as { ok: boolean; result?: AddMediaResult; error?: string };
          if (!resp.ok) {
            statusEl.style.color = "#f87171";
            statusEl.textContent = resp.error || "Failed to queue download";
          } else {
            statusEl.style.color = "#34d399";
            statusEl.textContent = resp.result?.merged
              ? `Queued ${resp.result.filename} (auto-merging audio + video)`
              : `Queued ${resp.result?.filename ?? "download"} in gdl`;
            setTimeout(() => {
              panel.style.display = "none";
            }, 1800);
          }
        } catch (err) {
          statusEl.style.color = "#f87171";
          statusEl.textContent = err instanceof Error ? err.message : String(err);
        } finally {
          dlBtn.disabled = false;
          dlBtn.textContent = "Send to gdl";
        }
      };

      const loadFormats = async () => {
        const currentUrl = location.href;
        statusEl.style.color = "#a1a1aa";
        statusEl.textContent = "Checking gdl media extractor…";
        selectEl.style.display = "none";
        dlBtn.style.display = "none";

        const stResp = (await browser.runtime.sendMessage({
          type: "GET_MEDIA_STATUS",
        })) as { ok: boolean; status?: MediaStatus; error?: string };

        if (!stResp.ok || !stResp.status) {
          statusEl.style.color = "#f87171";
          statusEl.textContent = stResp.error || "gdl daemon is offline";
          return;
        }
        if (!stResp.status.enabled) {
          statusEl.style.color = "#fbbf24";
          statusEl.textContent =
            "Media Extractor is disabled. Enable it in gdl Web UI → Settings → Media Extractor.";
          return;
        }
        if (!stResp.status.ytdlpFound) {
          statusEl.style.color = "#fbbf24";
          statusEl.textContent =
            "yt-dlp is not installed. Click Install yt-dlp in gdl Web UI → Settings → Media Extractor.";
          return;
        }

        if (cachedUrl !== currentUrl || !cachedInfo) {
          statusEl.textContent = "Fetching valid formats with audio…";
          const resp = (await browser.runtime.sendMessage({
            type: "INSPECT_MEDIA",
            url: currentUrl,
          })) as { ok: boolean; info?: MediaInfo; error?: string };

          if (!resp.ok || !resp.info) {
            statusEl.style.color = "#f87171";
            statusEl.textContent = resp.error || "Failed to inspect video";
            return;
          }
          cachedUrl = currentUrl;
          cachedInfo = resp.info;
        }

        currentFormats = cachedInfo.formats ?? [];
        if (currentFormats.length === 0) {
          statusEl.style.color = "#fbbf24";
          statusEl.textContent = "No direct formats with audio found for this video.";
          return;
        }

        selectEl.innerHTML = "";
        for (const f of currentFormats) {
          const opt = document.createElement("option");
          opt.value = f.id;
          opt.textContent = f.label;
          selectEl.appendChild(opt);
        }
        statusEl.style.color = "#a1a1aa";
        statusEl.textContent = cachedInfo.title;
        selectEl.style.display = "block";
        dlBtn.style.display = "block";
      };

      btn.onclick = (e) => {
        e.stopPropagation();
        const opening = panel.style.display === "none";
        panel.style.display = opening ? "block" : "none";
        if (opening) {
          void loadFormats();
        }
      };

      document.addEventListener("click", (e) => {
        if (!root.contains(e.target as Node)) {
          panel.style.display = "none";
        }
      });

      panel.appendChild(header);
      panel.appendChild(statusEl);
      panel.appendChild(selectEl);
      panel.appendChild(dlBtn);
      root.appendChild(btn);
      root.appendChild(panel);
      actionsBar.appendChild(root);
    };

    const onNavigate = () => {
      if (location.href !== lastUrl) {
        lastUrl = location.href;
        cachedUrl = "";
        cachedInfo = null;
        removeExisting();
      }
      mountButton();
    };

    window.addEventListener("yt-navigate-finish", onNavigate);
    const observer = new MutationObserver(() => {
      if (isVideoPage() && !document.getElementById(BUTTON_ID)) {
        mountButton();
      }
    });
    observer.observe(document.documentElement, { childList: true, subtree: true });
    onNavigate();
  },
});

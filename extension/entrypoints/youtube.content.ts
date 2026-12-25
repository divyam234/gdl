import { getSettings } from "../lib/storage";
import type { AddMediaResult, MediaFormatOption, MediaInfo, MediaStatus } from "../lib/types";

const BUTTON_ID = "gdl-yt-download-root";
const PANEL_ID = "gdl-yt-download-panel";

function isDarkMode(): boolean {
  return (
    document.documentElement.hasAttribute("dark") ||
    window.matchMedia?.("(prefers-color-scheme: dark)").matches
  );
}

function formatSize(bytes?: number, approx?: boolean): string {
  if (!bytes || bytes <= 0) return "";
  const units = ["B", "KB", "MB", "GB"];
  let val = bytes;
  let i = 0;
  while (val >= 1024 && i < units.length - 1) {
    val /= 1024;
    i++;
  }
  const text = `${val >= 100 || i === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[i]}`;
  return approx ? `~${text}` : text;
}

function makeDownloadIcon(): SVGSVGElement {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("width", "18");
  svg.setAttribute("height", "18");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("fill", "none");
  svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "2");
  svg.setAttribute("stroke-linecap", "round");
  svg.setAttribute("stroke-linejoin", "round");
  svg.style.flexShrink = "0";
  svg.innerHTML = `<path d="M12 3v12"/><path d="m7 10 5 5 5-5"/><path d="M5 20h14"/>`;
  return svg;
}

function makeChevronIcon(): SVGSVGElement {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("width", "14");
  svg.setAttribute("height", "14");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("fill", "none");
  svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "2.2");
  svg.setAttribute("stroke-linecap", "round");
  svg.setAttribute("stroke-linejoin", "round");
  svg.style.flexShrink = "0";
  svg.style.transition = "transform 150ms ease";
  svg.innerHTML = `<path d="m6 9 6 6 6-6"/>`;
  return svg;
}

export default defineContentScript({
  matches: ["*://*.youtube.com/*"],
  runAt: "document_idle",
  async main() {
    let enabled = (await getSettings()).youtubeButton;

    let lastUrl = "";
    let cachedUrl = "";
    let cachedInfo: MediaInfo | null = null;
    let isOpen = false;
    let activeBtn: HTMLButtonElement | null = null;
    let activeChevron: SVGSVGElement | null = null;

    const isVideoPage = () =>
      location.pathname === "/watch" || location.pathname.startsWith("/shorts/");

    const closePanel = () => {
      isOpen = false;
      const panel = document.getElementById(PANEL_ID);
      if (panel) panel.style.display = "none";
      if (activeChevron) activeChevron.style.transform = "rotate(0deg)";
      if (activeBtn) applyBtnStyle(activeBtn, false, false);
    };

    const removeExisting = () => {
      closePanel();
      document.getElementById(BUTTON_ID)?.remove();
      document.getElementById(PANEL_ID)?.remove();
      activeBtn = null;
      activeChevron = null;
    };

    const applyBtnStyle = (btn: HTMLButtonElement, hovered: boolean, open: boolean) => {
      const dark = isDarkMode();
      const bg = open
        ? dark
          ? "rgba(62, 166, 255, 0.2)"
          : "rgba(6, 95, 212, 0.12)"
        : hovered
          ? dark
            ? "rgba(255, 255, 255, 0.2)"
            : "rgba(0, 0, 0, 0.1)"
          : dark
            ? "rgba(255, 255, 255, 0.1)"
            : "rgba(0, 0, 0, 0.05)";
      const fg = open ? (dark ? "#3ea6ff" : "#065fd4") : dark ? "#f1f1f1" : "#0f0f0f";
      const border = open
        ? dark
          ? "1px solid rgba(62, 166, 255, 0.45)"
          : "1px solid rgba(6, 95, 212, 0.35)"
        : "1px solid transparent";
      btn.style.background = bg;
      btn.style.color = fg;
      btn.style.border = border;
    };

    const positionPanel = (btn: HTMLButtonElement, panel: HTMLDivElement) => {
      const rect = btn.getBoundingClientRect();
      const panelWidth = 340;
      const margin = 12;
      let left = rect.right - panelWidth;
      if (left < margin) left = Math.max(margin, rect.left);
      if (left + panelWidth > window.innerWidth - margin) {
        left = Math.max(margin, window.innerWidth - panelWidth - margin);
      }

      panel.style.left = `${Math.round(left)}px`;
      const spaceBelow = window.innerHeight - rect.bottom - margin;
      if (spaceBelow < 220 && rect.top > 260) {
        panel.style.top = "auto";
        panel.style.bottom = `${Math.round(window.innerHeight - rect.top + 8)}px`;
      } else {
        panel.style.bottom = "auto";
        panel.style.top = `${Math.round(rect.bottom + 8)}px`;
      }
    };

    const ensurePanel = () => {
      let panel = document.getElementById(PANEL_ID) as HTMLDivElement | null;
      if (panel) return panel;

      const dark = isDarkMode();
      panel = document.createElement("div");
      panel.id = PANEL_ID;
      panel.style.cssText = [
        "display:none",
        "position:fixed",
        "width:340px",
        "max-width:calc(100vw - 24px)",
        "border-radius:14px",
        `background:${dark ? "#18181b" : "#ffffff"}`,
        `color:${dark ? "#f4f4f5" : "#0f0f0f"}`,
        `border:1px solid ${dark ? "rgba(255,255,255,0.12)" : "rgba(0,0,0,0.12)"}`,
        `box-shadow:${dark ? "0 16px 40px rgba(0,0,0,0.55)" : "0 12px 32px rgba(0,0,0,0.16)"}`,
        "font-family:Roboto,Arial,sans-serif",
        "z-index:2147483647",
        "overflow:hidden",
        "box-sizing:border-box",
      ].join(";");
      document.body.appendChild(panel);
      return panel;
    };

    const mountButton = () => {
      if (!enabled || !isVideoPage()) {
        removeExisting();
        return;
      }
      if (document.getElementById(BUTTON_ID)) return;

      const topLevel =
        document.querySelector("ytd-watch-metadata #top-level-buttons-computed") ||
        document.querySelector("#actions-inner #top-level-buttons-computed") ||
        document.querySelector("#actions #top-level-buttons-computed");
      const shortsActions = document.querySelector("ytd-reel-player-overlay-renderer #actions");
      const mountTarget = topLevel || shortsActions;
      if (!mountTarget) return;

      const root = document.createElement("div");
      root.id = BUTTON_ID;
      root.style.cssText =
        "display:inline-flex;align-items:center;height:36px;margin-left:8px;flex-shrink:0;vertical-align:middle;";

      const btn = document.createElement("button");
      btn.type = "button";
      btn.title = "Download video with audio via gdl";
      btn.style.cssText = [
        "display:inline-flex",
        "align-items:center",
        "justify-content:center",
        "gap:6px",
        "height:36px",
        "min-height:36px",
        "padding:0 14px 0 12px",
        "border-radius:18px",
        "cursor:pointer",
        "font-family:Roboto,Arial,sans-serif",
        "font-size:14px",
        "font-weight:500",
        "line-height:36px",
        "letter-spacing:0",
        "white-space:nowrap",
        "box-sizing:border-box",
        "transition:background 140ms ease,color 140ms ease,border-color 140ms ease",
      ].join(";");
      applyBtnStyle(btn, false, false);

      const dlIcon = makeDownloadIcon();
      const label = document.createElement("span");
      label.textContent = "gdl";
      const chevron = makeChevronIcon();

      btn.appendChild(dlIcon);
      btn.appendChild(label);
      btn.appendChild(chevron);

      btn.onmouseenter = () => applyBtnStyle(btn, true, isOpen);
      btn.onmouseleave = () => applyBtnStyle(btn, false, isOpen);

      activeBtn = btn;
      activeChevron = chevron;

      const panel = ensurePanel();

      const renderPanelChrome = (
        statusText: string,
        statusKind: "muted" | "error" | "warn" | "ok" = "muted",
        formats: MediaFormatOption[] = [],
        showRetry = false,
      ) => {
        const dark = isDarkMode();
        panel.style.background = dark ? "#18181b" : "#ffffff";
        panel.style.color = dark ? "#f4f4f5" : "#0f0f0f";
        panel.style.borderColor = dark ? "rgba(255,255,255,0.12)" : "rgba(0,0,0,0.12)";
        panel.innerHTML = "";

        const header = document.createElement("div");
        header.style.cssText = [
          "display:flex",
          "align-items:center",
          "justify-content:space-between",
          "padding:10px 12px",
          `border-bottom:1px solid ${dark ? "rgba(255,255,255,0.08)" : "rgba(0,0,0,0.08)"}`,
        ].join(";");

        const titleWrap = document.createElement("div");
        titleWrap.style.cssText = "display:flex;align-items:center;gap:7px;font-size:13px;font-weight:600;";
        const dot = document.createElement("span");
        dot.style.cssText =
          "width:8px;height:8px;border-radius:999px;background:#3ea6ff;display:inline-block;flex-shrink:0;";
        const titleSpan = document.createElement("span");
        titleSpan.textContent = "Download via gdl";
        titleWrap.appendChild(dot);
        titleWrap.appendChild(titleSpan);

        const closeBtn = document.createElement("button");
        closeBtn.type = "button";
        closeBtn.textContent = "✕";
        closeBtn.setAttribute("aria-label", "Close");
        closeBtn.style.cssText = [
          "background:transparent",
          "border:none",
          `color:${dark ? "#a1a1aa" : "#606060"}`,
          "cursor:pointer",
          "font-size:14px",
          "line-height:1",
          "padding:4px 6px",
          "border-radius:6px",
        ].join(";");
        closeBtn.onclick = (e) => {
          e.stopPropagation();
          closePanel();
        };

        header.appendChild(titleWrap);
        header.appendChild(closeBtn);
        panel.appendChild(header);

        const body = document.createElement("div");
        body.style.cssText = "padding:10px 12px;";

        const statusColors = {
          muted: dark ? "#a1a1aa" : "#606060",
          error: dark ? "#f87171" : "#dc2626",
          warn: dark ? "#fbbf24" : "#b45309",
          ok: dark ? "#34d399" : "#059669",
        };
        const statusEl = document.createElement("div");
        statusEl.style.cssText = [
          "font-size:12px",
          "line-height:1.45",
          `color:${statusColors[statusKind]}`,
          "word-break:break-word",
          formats.length > 0 ? "margin-bottom:8px;font-weight:500;" : "padding:4px 0;",
        ].join(";");
        statusEl.textContent = statusText;
        body.appendChild(statusEl);

        if (showRetry) {
          const retryBtn = document.createElement("button");
          retryBtn.type = "button";
          retryBtn.textContent = "Retry";
          retryBtn.style.cssText = [
            "margin-top:8px",
            "padding:6px 12px",
            "border-radius:8px",
            `border:1px solid ${dark ? "rgba(255,255,255,0.16)" : "rgba(0,0,0,0.15)"}`,
            `background:${dark ? "rgba(255,255,255,0.08)" : "rgba(0,0,0,0.05)"}`,
            `color:${dark ? "#f4f4f5" : "#0f0f0f"}`,
            "font-size:12px",
            "font-weight:500",
            "cursor:pointer",
          ].join(";");
          retryBtn.onclick = (e) => {
            e.stopPropagation();
            cachedUrl = "";
            cachedInfo = null;
            void loadFormats();
          };
          body.appendChild(retryBtn);
        }

        if (formats.length > 0) {
          const list = document.createElement("div");
          list.style.cssText =
            "display:flex;flex-direction:column;gap:4px;max-height:280px;overflow-y:auto;padding-right:2px;";

          for (const fmt of formats) {
            const row = document.createElement("button");
            row.type = "button";
            row.style.cssText = [
              "display:flex",
              "align-items:center",
              "justify-content:space-between",
              "gap:8px",
              "width:100%",
              "text-align:left",
              "padding:8px 10px",
              "border-radius:10px",
              `border:1px solid ${dark ? "rgba(255,255,255,0.08)" : "rgba(0,0,0,0.08)"}`,
              `background:${dark ? "rgba(255,255,255,0.04)" : "rgba(0,0,0,0.03)"}`,
              `color:${dark ? "#f4f4f5" : "#0f0f0f"}`,
              "cursor:pointer",
              "font-family:Roboto,Arial,sans-serif",
              "font-size:12px",
              "transition:background 120ms ease,border-color 120ms ease",
            ].join(";");

            row.onmouseenter = () => {
              row.style.background = dark ? "rgba(62,166,255,0.14)" : "rgba(6,95,212,0.08)";
              row.style.borderColor = dark ? "rgba(62,166,255,0.4)" : "rgba(6,95,212,0.3)";
            };
            row.onmouseleave = () => {
              row.style.background = dark ? "rgba(255,255,255,0.04)" : "rgba(0,0,0,0.03)";
              row.style.borderColor = dark ? "rgba(255,255,255,0.08)" : "rgba(0,0,0,0.08)";
            };

            const leftCol = document.createElement("div");
            leftCol.style.cssText = "display:flex;align-items:center;gap:6px;min-width:0;flex:1;";

            const badge = document.createElement("span");
            const isAudio = fmt.kind === "audio";
            const resText = isAudio
              ? "AUDIO"
              : fmt.height
                ? `${fmt.height}p${fmt.fps && fmt.fps > 30 ? Math.round(fmt.fps) : ""}`
                : "VIDEO";
            badge.textContent = resText;
            badge.style.cssText = [
              "display:inline-flex",
              "align-items:center",
              "justify-content:center",
              "padding:2px 6px",
              "border-radius:6px",
              "font-size:11px",
              "font-weight:700",
              "flex-shrink:0",
              isAudio
                ? dark
                  ? "background:rgba(167,139,250,0.18);color:#c4b5fd;"
                  : "background:rgba(124,58,237,0.12);color:#6d28d9;"
                : dark
                  ? "background:rgba(62,166,255,0.18);color:#3ea6ff;"
                  : "background:rgba(6,95,212,0.12);color:#065fd4;",
            ].join(";");

            const meta = document.createElement("span");
            meta.style.cssText =
              "overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-weight:500;";
            const extTag = fmt.ext.toUpperCase();
            const codecBits = [fmt.vcodec, fmt.acodec]
              .filter((c) => c && c !== "none")
              .map((c) => c!.split(".")[0])
              .join("+");
            meta.textContent = codecBits ? `${extTag} · ${codecBits}` : extTag;

            leftCol.appendChild(badge);
            leftCol.appendChild(meta);

            const rightCol = document.createElement("span");
            rightCol.style.cssText = `font-size:11px;color:${dark ? "#a1a1aa" : "#606060"};flex-shrink:0;font-variant-numeric:tabular-nums;`;
            rightCol.textContent = formatSize(fmt.filesize, fmt.filesizeApprox) || "Queue";

            row.appendChild(leftCol);
            row.appendChild(rightCol);

            row.onclick = async (e) => {
              e.stopPropagation();
              if (!cachedInfo) return;
              row.disabled = true;
              rightCol.textContent = "Sending…";
              try {
                const resp = (await browser.runtime.sendMessage({
                  type: "ADD_MEDIA",
                  payload: {
                    url: location.href,
                    title: cachedInfo.title,
                    filename: cachedInfo.filenameBase,
                    formatId: fmt.id,
                    format: fmt,
                  },
                })) as { ok: boolean; result?: AddMediaResult; error?: string };
                if (!resp?.ok) {
                  renderPanelChrome(
                    resp?.error || "Failed to queue download",
                    "error",
                    formats,
                    false,
                  );
                } else {
                  const msg = resp.result?.merged
                    ? `Queued ${resp.result.filename} (auto-merging audio + video)`
                    : `Queued ${resp.result?.filename ?? "download"} in gdl`;
                  renderPanelChrome(msg, "ok", [], false);
                  setTimeout(() => closePanel(), 1800);
                }
              } catch (err) {
                renderPanelChrome(
                  err instanceof Error ? err.message : String(err),
                  "error",
                  formats,
                  false,
                );
              }
            };

            list.appendChild(row);
          }

          body.appendChild(list);
        }

        panel.appendChild(body);
      };

      const loadFormats = async () => {
        const currentUrl = location.href;
        renderPanelChrome("Checking gdl media extractor…", "muted");

        try {
          const stResp = (await browser.runtime.sendMessage({
            type: "GET_MEDIA_STATUS",
          })) as { ok: boolean; status?: MediaStatus; error?: string } | undefined;

          if (!stResp?.ok || !stResp.status) {
            renderPanelChrome(
              stResp?.error || "gdl daemon is offline. Start gdl with --enable-rpc.",
              "error",
              [],
              true,
            );
            return;
          }
          if (!stResp.status.enabled) {
            renderPanelChrome(
              "Media Extractor is disabled. Enable it in gdl Web UI → Settings → Media Extractor.",
              "warn",
              [],
              true,
            );
            return;
          }
          if (!stResp.status.ytdlpFound) {
            renderPanelChrome(
              "yt-dlp is not installed. Click Install yt-dlp in gdl Web UI → Settings → Media Extractor.",
              "warn",
              [],
              true,
            );
            return;
          }

          if (cachedUrl !== currentUrl || !cachedInfo) {
            renderPanelChrome("Fetching formats with audio…", "muted");
            const resp = (await browser.runtime.sendMessage({
              type: "INSPECT_MEDIA",
              url: currentUrl,
            })) as { ok: boolean; info?: MediaInfo; error?: string } | undefined;

            if (!resp?.ok || !resp.info) {
              renderPanelChrome(
                resp?.error || "Failed to inspect video formats.",
                "error",
                [],
                true,
              );
              return;
            }
            cachedUrl = currentUrl;
            cachedInfo = resp.info;
          }

          const formats = cachedInfo.formats ?? [];
          if (formats.length === 0) {
            renderPanelChrome(
              "No direct formats with audio found for this video.",
              "warn",
              [],
              true,
            );
            return;
          }

          renderPanelChrome(cachedInfo.title, "muted", formats, false);
        } catch (err) {
          renderPanelChrome(
            err instanceof Error ? err.message : String(err),
            "error",
            [],
            true,
          );
        }
      };

      btn.onclick = (e) => {
        e.preventDefault();
        e.stopPropagation();
        if (isOpen) {
          closePanel();
          return;
        }
        isOpen = true;
        applyBtnStyle(btn, true, true);
        chevron.style.transform = "rotate(180deg)";
        positionPanel(btn, panel);
        panel.style.display = "block";
        void loadFormats();
      };

      root.appendChild(btn);
      if (topLevel && topLevel.parentElement) {
        topLevel.insertAdjacentElement("afterend", root);
      } else {
        mountTarget.appendChild(root);
      }
    };

    document.addEventListener("click", (e) => {
      if (!isOpen) return;
      const target = e.target as Node;
      const root = document.getElementById(BUTTON_ID);
      const panel = document.getElementById(PANEL_ID);
      if (root?.contains(target) || panel?.contains(target)) return;
      closePanel();
    });

    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && isOpen) closePanel();
    });

    window.addEventListener(
      "resize",
      () => {
        if (isOpen && activeBtn) {
          const panel = document.getElementById(PANEL_ID) as HTMLDivElement | null;
          if (panel) positionPanel(activeBtn, panel);
        }
      },
      { passive: true },
    );

    browser.storage.onChanged.addListener(async () => {
      const next = (await getSettings()).youtubeButton;
      if (next !== enabled) {
        enabled = next;
        if (!enabled) {
          removeExisting();
        } else {
          mountButton();
        }
      }
    });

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
      if (enabled && isVideoPage() && !document.getElementById(BUTTON_ID)) {
        mountButton();
      }
    });
    observer.observe(document.documentElement, { childList: true, subtree: true });
    onNavigate();
  },
});

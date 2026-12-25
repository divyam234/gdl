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

function makeDownloadIcon(size = 18): SVGSVGElement {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("width", String(size));
  svg.setAttribute("height", String(size));
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("fill", "none");
  svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "1.9");
  svg.setAttribute("stroke-linecap", "round");
  svg.setAttribute("stroke-linejoin", "round");
  svg.style.flexShrink = "0";
  svg.innerHTML = `<path d="M12 3v12"/><path d="m7 10 5 5 5-5"/><path d="M5 20h14"/>`;
  return svg;
}

function makeAudioIcon(): SVGSVGElement {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("width", "18");
  svg.setAttribute("height", "18");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("fill", "none");
  svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "1.9");
  svg.setAttribute("stroke-linecap", "round");
  svg.setAttribute("stroke-linejoin", "round");
  svg.style.flexShrink = "0";
  svg.innerHTML = `<path d="M9 18V5l12-2v13"/><circle cx="6" cy="18" r="3"/><circle cx="18" cy="16" r="3"/>`;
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
  svg.setAttribute("stroke-width", "2.1");
  svg.setAttribute("stroke-linecap", "round");
  svg.setAttribute("stroke-linejoin", "round");
  svg.style.flexShrink = "0";
  svg.style.transition = "transform 150ms ease";
  svg.innerHTML = `<path d="m6 9 6 6 6-6"/>`;
  return svg;
}

function qualitySupBadge(fmt: MediaFormatOption): string {
  if (fmt.kind === "audio") return "";
  if ((fmt.height ?? 0) >= 2160) return "4K";
  if ((fmt.height ?? 0) >= 1440) return "2K";
  if ((fmt.height ?? 0) >= 720) return "HD";
  return "";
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

    const applyBtnStyle = (btn: HTMLButtonElement, hovered: boolean, open: boolean) => {
      const dark = isDarkMode();
      const bg = open || hovered
        ? dark
          ? "rgba(255, 255, 255, 0.2)"
          : "rgba(0, 0, 0, 0.1)"
        : dark
          ? "rgba(255, 255, 255, 0.1)"
          : "rgba(0, 0, 0, 0.05)";
      const fg = dark ? "#f1f1f1" : "#0f0f0f";
      btn.style.background = bg;
      btn.style.color = fg;
    };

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

    const positionPanel = (btn: HTMLButtonElement, panel: HTMLDivElement) => {
      const rect = btn.getBoundingClientRect();
      const panelWidth = 300;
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
      panel.setAttribute("role", "menu");
      panel.style.cssText = [
        "display:none",
        "position:fixed",
        "width:300px",
        "max-width:calc(100vw - 24px)",
        "border-radius:12px",
        `background:${dark ? "#282828" : "#ffffff"}`,
        `color:${dark ? "#f1f1f1" : "#0f0f0f"}`,
        `box-shadow:${dark ? "0 4px 32px 0 rgba(0,0,0,0.45)" : "0 4px 32px 0 rgba(0,0,0,0.12)"}`,
        "font-family:Roboto,Arial,sans-serif",
        "z-index:2147483647",
        "overflow:hidden",
        "box-sizing:border-box",
        "padding:8px 0",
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
      btn.title = "Download via gdl";
      btn.style.cssText = [
        "display:inline-flex",
        "align-items:center",
        "justify-content:center",
        "gap:6px",
        "height:36px",
        "min-height:36px",
        "padding:0 14px 0 12px",
        "border-radius:18px",
        "border:none",
        "cursor:pointer",
        "font-family:Roboto,Arial,sans-serif",
        "font-size:14px",
        "font-weight:500",
        "line-height:36px",
        "letter-spacing:0",
        "white-space:nowrap",
        "box-sizing:border-box",
        "transition:background 120ms ease",
      ].join(";");
      applyBtnStyle(btn, false, false);

      const dlIcon = makeDownloadIcon(18);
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

      const renderPanel = (
        statusText: string,
        statusKind: "muted" | "error" | "warn" | "ok" = "muted",
        formats: MediaFormatOption[] = [],
        showRetry = false,
      ) => {
        const dark = isDarkMode();
        const dividerColor = dark ? "rgba(255,255,255,0.1)" : "rgba(0,0,0,0.1)";
        const mutedColor = dark ? "#aaaaaa" : "#606060";
        const hoverBg = dark ? "rgba(255,255,255,0.1)" : "rgba(0,0,0,0.05)";
        const primaryFg = dark ? "#f1f1f1" : "#0f0f0f";
        const accentColor = dark ? "#3ea6ff" : "#065fd4";

        panel.style.background = dark ? "#282828" : "#ffffff";
        panel.style.color = primaryFg;
        panel.style.boxShadow = dark
          ? "0 4px 32px 0 rgba(0,0,0,0.45)"
          : "0 4px 32px 0 rgba(0,0,0,0.12)";
        panel.innerHTML = "";

        // Native YouTube-style menu header
        const header = document.createElement("div");
        header.style.cssText = [
          "display:flex",
          "align-items:center",
          "justify-content:space-between",
          "gap:8px",
          "padding:4px 16px 10px",
          `border-bottom:1px solid ${dividerColor}`,
        ].join(";");

        const titleWrap = document.createElement("div");
        titleWrap.style.cssText = "min-width:0;flex:1;";

        const heading = document.createElement("div");
        heading.style.cssText = "font-size:14px;font-weight:500;line-height:20px;";
        heading.textContent = "Download quality";
        titleWrap.appendChild(heading);

        if (formats.length > 0 && statusText) {
          const sub = document.createElement("div");
          sub.style.cssText = [
            "font-size:12px",
            "line-height:16px",
            `color:${mutedColor}`,
            "overflow:hidden",
            "text-overflow:ellipsis",
            "white-space:nowrap",
            "margin-top:1px",
          ].join(";");
          sub.textContent = statusText;
          titleWrap.appendChild(sub);
        }

        const closeBtn = document.createElement("button");
        closeBtn.type = "button";
        closeBtn.textContent = "✕";
        closeBtn.setAttribute("aria-label", "Close");
        closeBtn.style.cssText = [
          "background:transparent",
          "border:none",
          `color:${mutedColor}`,
          "cursor:pointer",
          "font-size:15px",
          "line-height:1",
          "width:28px",
          "height:28px",
          "border-radius:999px",
          "display:inline-flex",
          "align-items:center",
          "justify-content:center",
          "flex-shrink:0",
          "transition:background 120ms ease",
        ].join(";");
        closeBtn.onmouseenter = () => {
          closeBtn.style.background = hoverBg;
        };
        closeBtn.onmouseleave = () => {
          closeBtn.style.background = "transparent";
        };
        closeBtn.onclick = (e) => {
          e.stopPropagation();
          closePanel();
        };

        header.appendChild(titleWrap);
        header.appendChild(closeBtn);
        panel.appendChild(header);

        // Status-only view (loading / error / queued confirmation)
        if (formats.length === 0) {
          const msgWrap = document.createElement("div");
          msgWrap.style.cssText = "padding:12px 16px 6px;";

          const statusColors = {
            muted: mutedColor,
            error: dark ? "#ff8983" : "#cc0000",
            warn: dark ? "#fbc02d" : "#b45309",
            ok: dark ? "#2ba640" : "#0b8043",
          };

          const statusEl = document.createElement("div");
          statusEl.style.cssText = [
            "font-size:13px",
            "line-height:19px",
            `color:${statusColors[statusKind]}`,
            "word-break:break-word",
          ].join(";");
          statusEl.textContent = statusText;
          msgWrap.appendChild(statusEl);

          if (showRetry) {
            const retryBtn = document.createElement("button");
            retryBtn.type = "button";
            retryBtn.textContent = "Try again";
            retryBtn.style.cssText = [
              "margin-top:10px",
              "height:32px",
              "padding:0 14px",
              "border-radius:16px",
              "border:none",
              `background:${hoverBg}`,
              `color:${primaryFg}`,
              "font-family:Roboto,Arial,sans-serif",
              "font-size:13px",
              "font-weight:500",
              "cursor:pointer",
            ].join(";");
            retryBtn.onclick = (e) => {
              e.stopPropagation();
              cachedUrl = "";
              cachedInfo = null;
              void loadFormats();
            };
            msgWrap.appendChild(retryBtn);
          }

          panel.appendChild(msgWrap);
          return;
        }

        // Native YouTube-style scrollable menu list
        const list = document.createElement("div");
        list.style.cssText = "max-height:320px;overflow-y:auto;padding:4px 0;";

        const videoFormats = formats.filter((f) => f.kind !== "audio");
        const audioFormats = formats.filter((f) => f.kind === "audio");

        const renderSection = (items: MediaFormatOption[], withTopDivider: boolean) => {
          if (items.length === 0) return;
          if (withTopDivider) {
            const sep = document.createElement("div");
            sep.style.cssText = `height:1px;background:${dividerColor};margin:6px 0;`;
            list.appendChild(sep);
          }

          for (const fmt of items) {
            const row = document.createElement("button");
            row.type = "button";
            row.setAttribute("role", "menuitem");
            row.style.cssText = [
              "display:flex",
              "align-items:center",
              "justify-content:space-between",
              "gap:12px",
              "width:100%",
              "min-height:40px",
              "padding:8px 16px",
              "border:none",
              "background:transparent",
              `color:${primaryFg}`,
              "cursor:pointer",
              "text-align:left",
              "font-family:Roboto,Arial,sans-serif",
              "transition:background 100ms ease",
              "box-sizing:border-box",
            ].join(";");

            row.onmouseenter = () => {
              row.style.background = hoverBg;
            };
            row.onmouseleave = () => {
              row.style.background = "transparent";
            };

            const left = document.createElement("div");
            left.style.cssText = "display:flex;align-items:center;gap:12px;min-width:0;flex:1;";

            const iconWrap = document.createElement("span");
            iconWrap.style.cssText = `display:inline-flex;align-items:center;color:${mutedColor};flex-shrink:0;`;
            iconWrap.appendChild(fmt.kind === "audio" ? makeAudioIcon() : makeDownloadIcon(18));

            const textCol = document.createElement("div");
            textCol.style.cssText = "min-width:0;flex:1;";

            const primaryLine = document.createElement("div");
            primaryLine.style.cssText =
              "display:flex;align-items:baseline;gap:4px;font-size:14px;font-weight:400;line-height:20px;";

            const mainLabel = document.createElement("span");
            if (fmt.kind === "audio") {
              mainLabel.textContent = fmt.label || "Audio only";
            } else {
              const fpsSuffix = fmt.fps && fmt.fps > 30 ? String(Math.round(fmt.fps)) : "";
              mainLabel.textContent = fmt.height ? `${fmt.height}p${fpsSuffix}` : "Video";
            }
            primaryLine.appendChild(mainLabel);

            const sup = qualitySupBadge(fmt);
            if (sup) {
              const supEl = document.createElement("span");
              supEl.textContent = sup;
              supEl.style.cssText = `font-size:10px;font-weight:700;color:${accentColor};vertical-align:super;line-height:1;`;
              primaryLine.appendChild(supEl);
            }

            const subLine = document.createElement("div");
            subLine.style.cssText = [
              "font-size:12px",
              "line-height:16px",
              `color:${mutedColor}`,
              "overflow:hidden",
              "text-overflow:ellipsis",
              "white-space:nowrap",
            ].join(";");
            const codecBits = [fmt.vcodec, fmt.acodec]
              .filter((c) => c && c !== "none")
              .map((c) => c!.split(".")[0])
              .join(" · ");
            subLine.textContent = codecBits
              ? `${fmt.ext.toUpperCase()} · ${codecBits}`
              : fmt.ext.toUpperCase();

            textCol.appendChild(primaryLine);
            textCol.appendChild(subLine);

            left.appendChild(iconWrap);
            left.appendChild(textCol);

            const right = document.createElement("span");
            right.style.cssText = `font-size:12px;color:${mutedColor};flex-shrink:0;font-variant-numeric:tabular-nums;`;
            right.textContent = formatSize(fmt.filesize, fmt.filesizeApprox);

            row.appendChild(left);
            row.appendChild(right);

            row.onclick = async (e) => {
              e.stopPropagation();
              if (!cachedInfo) return;
              row.disabled = true;
              right.style.color = accentColor;
              right.textContent = "Starting…";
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
                  renderPanel(
                    resp?.error || "Failed to start download",
                    "error",
                    [],
                    true,
                  );
                } else {
                  renderPanel(
                    `Queued ${resp.result?.filename ?? "download"} in gdl`,
                    "ok",
                    [],
                    false,
                  );
                  setTimeout(() => closePanel(), 1600);
                }
              } catch (err) {
                renderPanel(
                  err instanceof Error ? err.message : String(err),
                  "error",
                  [],
                  true,
                );
              }
            };

            list.appendChild(row);
          }
        };

        renderSection(videoFormats, false);
        renderSection(audioFormats, videoFormats.length > 0);
        panel.appendChild(list);
      };

      const loadFormats = async () => {
        const currentUrl = location.href;
        renderPanel("Checking gdl…", "muted");

        try {
          const stResp = (await browser.runtime.sendMessage({
            type: "GET_MEDIA_STATUS",
          })) as { ok: boolean; status?: MediaStatus; error?: string } | undefined;

          if (!stResp?.ok || !stResp.status) {
            renderPanel(
              stResp?.error || "gdl daemon is offline. Start gdl with --enable-rpc.",
              "error",
              [],
              true,
            );
            return;
          }
          if (!stResp.status.enabled) {
            renderPanel(
              "Media Extractor is disabled. Enable it in gdl Web UI → Settings → Media Extractor.",
              "warn",
              [],
              true,
            );
            return;
          }
          if (!stResp.status.ytdlpFound) {
            renderPanel(
              "yt-dlp is not installed. Click Install yt-dlp in gdl Web UI → Settings → Media Extractor.",
              "warn",
              [],
              true,
            );
            return;
          }

          if (cachedUrl !== currentUrl || !cachedInfo) {
            renderPanel("Loading available qualities…", "muted");
            const resp = (await browser.runtime.sendMessage({
              type: "INSPECT_MEDIA",
              url: currentUrl,
            })) as { ok: boolean; info?: MediaInfo; error?: string } | undefined;

            if (!resp?.ok || !resp.info) {
              renderPanel(
                resp?.error || "Failed to load video formats.",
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
            renderPanel(
              "No downloadable formats with audio found for this video.",
              "warn",
              [],
              true,
            );
            return;
          }

          renderPanel(cachedInfo.title, "muted", formats, false);
        } catch (err) {
          renderPanel(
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

import React, { useEffect, useState } from "react";
import { Download, Globe, X } from "lucide-react";
import { extractHost, formatBytes } from "../../lib/format";
import { getSettings } from "../../lib/storage";
import { applyTheme } from "../../lib/theme";
import type {
  GdlCategory,
  PendingCapture,
  QueueSnapshot,
  RuntimeMessage,
} from "../../lib/types";

function sendMsg<T = unknown>(msg: RuntimeMessage): Promise<T> {
  return browser.runtime.sendMessage(msg) as Promise<T>;
}

export function App() {
  const [capture, setCapture] = useState<PendingCapture | null>(null);
  const [categories, setCategories] = useState<GdlCategory[]>([]);
  const [filename, setFilename] = useState("");
  const [category, setCategory] = useState("");
  const [dir, setDir] = useState("");
  const [split, setSplit] = useState(16);
  const [busy, setBusy] = useState(false);

  const captureId = new URLSearchParams(window.location.search).get("id") ?? "";

  useEffect(() => {
    void (async () => {
      const [cfg, pending, snap] = await Promise.all([
        getSettings(),
        sendMsg<PendingCapture | null>({ type: "GET_PENDING_CAPTURE", id: captureId }),
        sendMsg<QueueSnapshot>({ type: "GET_SNAPSHOT" }),
      ]);
      applyTheme(cfg.theme);
      setSplit(cfg.defaultSplit);
      setCategories(snap.categories ?? []);
      if (pending) {
        setCapture(pending);
        setFilename(pending.filename);
        setCategory(pending.suggestedCategory ?? "");
      }
    })();
  }, [captureId]);

  const resolve = async (action: "gdl" | "browser" | "cancel") => {
    setBusy(true);
    try {
      await sendMsg({
        type: "RESOLVE_CAPTURE",
        id: captureId,
        action,
        overrides: {
          filename: filename.trim() || undefined,
          dir: dir.trim() || undefined,
          category: category || undefined,
          split,
        },
      });
    } finally {
      window.close();
    }
  };

  if (!capture) {
    return (
      <div className="min-h-screen flex items-center justify-center text-xs" style={{ color: "var(--muted)" }}>
        Loading download details…
      </div>
    );
  }

  return (
    <div
      className="min-h-screen p-4 flex flex-col justify-between gap-4"
      style={{ backgroundColor: "var(--bg)", color: "var(--fg)" }}
    >
      <div className="space-y-4">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2">
            <div
              className="w-7 h-7 rounded-lg flex items-center justify-center font-bold text-xs"
              style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
            >
              gdl
            </div>
            <div>
              <div className="text-sm font-semibold">Download with gdl</div>
              <div className="text-[11px] font-mono-num" style={{ color: "var(--muted)" }}>
                {extractHost(capture.url)}
                {typeof capture.fileSize === "number" && capture.fileSize > 0
                  ? ` · ${formatBytes(capture.fileSize)}`
                  : ""}
              </div>
            </div>
          </div>
          <button
            type="button"
            onClick={() => void resolve("cancel")}
            className="p-1 rounded hover:opacity-80 cursor-pointer"
            style={{ color: "var(--muted)" }}
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div
          className="rounded-xl border p-3.5 space-y-3"
          style={{ backgroundColor: "var(--surface)", borderColor: "var(--border)" }}
        >
          <label className="space-y-1 block">
            <span className="text-[11px] font-medium" style={{ color: "var(--muted)" }}>
              Filename
            </span>
            <input
              type="text"
              value={filename}
              onChange={(e) => setFilename(e.target.value)}
              className="w-full rounded-lg border px-2.5 py-1.5 text-xs outline-none"
              style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
            />
          </label>

          {categories.length > 0 && (
            <div className="space-y-1">
              <span className="text-[11px] font-medium block" style={{ color: "var(--muted)" }}>
                Category
              </span>
              <div className="flex items-center gap-1.5 flex-wrap">
                <button
                  type="button"
                  onClick={() => setCategory("")}
                  className="px-2.5 py-1 rounded-full text-[11px] font-medium border cursor-pointer"
                  style={{
                    backgroundColor: category === "" ? "var(--surface-3)" : "transparent",
                    borderColor: category === "" ? "var(--accent)" : "var(--border)",
                  }}
                >
                  Default
                </button>
                {categories.map((c) => (
                  <button
                    key={c.name}
                    type="button"
                    onClick={() => setCategory(c.name)}
                    className="px-2.5 py-1 rounded-full text-[11px] font-medium border cursor-pointer"
                    style={{
                      backgroundColor: category === c.name ? "var(--surface-3)" : "transparent",
                      borderColor: category === c.name ? "var(--accent)" : "var(--border)",
                    }}
                  >
                    {c.name}
                  </button>
                ))}
              </div>
            </div>
          )}

          <div className="grid grid-cols-[1fr_92px] gap-2.5">
            <label className="space-y-1 block">
              <span className="text-[11px] font-medium" style={{ color: "var(--muted)" }}>
                Directory Override (optional)
              </span>
              <input
                type="text"
                value={dir}
                onChange={(e) => setDir(e.target.value)}
                placeholder="Use daemon / category default"
                className="w-full rounded-lg border px-2.5 py-1.5 text-xs font-mono-num outline-none"
                style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
              />
            </label>

            <label className="space-y-1 block">
              <span className="text-[11px] font-medium" style={{ color: "var(--muted)" }}>
                Split (-x)
              </span>
              <input
                type="number"
                min={1}
                max={64}
                value={split}
                onChange={(e) => setSplit(Math.max(1, Math.min(64, Number(e.target.value) || 16)))}
                className="w-full rounded-lg border px-2.5 py-1.5 text-xs font-mono-num outline-none"
                style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
              />
            </label>
          </div>
        </div>
      </div>

      <div className="flex items-center justify-between gap-2 pt-2 border-t" style={{ borderColor: "var(--border)" }}>
        <button
          type="button"
          disabled={busy}
          onClick={() => void resolve("browser")}
          className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg text-xs font-medium border cursor-pointer"
          style={{ borderColor: "var(--border)", backgroundColor: "var(--surface)" }}
        >
          <Globe className="w-3.5 h-3.5" />
          Use Browser
        </button>

        <button
          type="button"
          disabled={busy}
          onClick={() => void resolve("gdl")}
          className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg text-xs font-semibold cursor-pointer"
          style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
        >
          <Download className="w-3.5 h-3.5" />
          Send to gdl
        </button>
      </div>
    </div>
  );
}

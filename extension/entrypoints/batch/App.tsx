import React, { useEffect, useMemo, useState } from "react";
import { CheckSquare, Download, Search, Square } from "lucide-react";
import { getSettings } from "../../lib/storage";
import { applyTheme } from "../../lib/theme";
import type {
  ExtractedLink,
  GdlCategory,
  QueueSnapshot,
  RuntimeMessage,
} from "../../lib/types";

type KindFilter = "all" | ExtractedLink["kind"];

interface BatchSession {
  id: string;
  pageUrl: string;
  links: ExtractedLink[];
}

function sendMsg<T = unknown>(msg: RuntimeMessage): Promise<T> {
  return browser.runtime.sendMessage(msg) as Promise<T>;
}

export function App() {
  const [session, setSession] = useState<BatchSession | null>(null);
  const [categories, setCategories] = useState<GdlCategory[]>([]);
  const [kind, setKind] = useState<KindFilter>("all");
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [category, setCategory] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [status, setStatus] = useState<string | null>(null);

  const batchId = new URLSearchParams(window.location.search).get("id") ?? "";

  useEffect(() => {
    void (async () => {
      const [cfg, data, snap] = await Promise.all([
        getSettings(),
        sendMsg<BatchSession | null>({ type: "GET_BATCH_SESSION", id: batchId }),
        sendMsg<QueueSnapshot>({ type: "GET_SNAPSHOT" }),
      ]);
      applyTheme(cfg.theme);
      setCategories(snap.categories ?? []);
      if (data) {
        setSession(data);
        // Pre-select obvious downloadable files (archives, videos, torrents).
        const pre = new Set(
          data.links
            .filter((l) => l.kind === "archive" || l.kind === "video" || l.kind === "torrent")
            .map((l) => l.url),
        );
        setSelected(pre);
      }
    })();
  }, [batchId]);

  const filtered = useMemo(() => {
    if (!session) return [];
    let regex: RegExp | null = null;
    if (query.trim()) {
      try {
        regex = new RegExp(query.trim(), "i");
      } catch {
        regex = null;
      }
    }
    return session.links.filter((l) => {
      if (kind !== "all" && l.kind !== kind) return false;
      if (!query.trim()) return true;
      if (regex) return regex.test(l.url) || regex.test(l.filename) || regex.test(l.text);
      const q = query.trim().toLowerCase();
      return (
        l.url.toLowerCase().includes(q) ||
        l.filename.toLowerCase().includes(q) ||
        l.text.toLowerCase().includes(q)
      );
    });
  }, [session, kind, query]);

  const toggleOne = (url: string) => {
    const next = new Set(selected);
    if (next.has(url)) next.delete(url);
    else next.add(url);
    setSelected(next);
  };

  const selectAllVisible = () => {
    const next = new Set(selected);
    for (const l of filtered) next.add(l.url);
    setSelected(next);
  };

  const clearVisible = () => {
    const next = new Set(selected);
    for (const l of filtered) next.delete(l.url);
    setSelected(next);
  };

  const handleQueue = async () => {
    if (!session || selected.size === 0) return;
    setSubmitting(true);
    setStatus(null);
    const items = session.links
      .filter((l) => selected.has(l.url))
      .map((l) => ({ url: l.url }));

    const res = await sendMsg<{ ok: boolean; added: number; errors: string[] }>({
      type: "ADD_BATCH",
      items,
      category: category || undefined,
      referer: session.pageUrl || undefined,
    });
    setSubmitting(false);
    setStatus(
      res.errors.length === 0
        ? `Queued ${res.added} transfer(s) in gdl.`
        : `Queued ${res.added}, failed ${res.errors.length}.`,
    );
  };

  return (
    <div className="min-h-screen" style={{ backgroundColor: "var(--bg)", color: "var(--fg)" }}>
      <div className="max-w-5xl mx-auto px-6 py-6 space-y-4">
        <div className="flex items-center justify-between gap-4 flex-wrap">
          <div>
            <h1 className="text-lg font-semibold">Batch Download Links</h1>
            <p className="text-xs truncate max-w-xl" style={{ color: "var(--muted)" }}>
              {session?.pageUrl || "Extracted links from active page"}
            </p>
          </div>

          <div className="flex items-center gap-2">
            {categories.length > 0 && (
              <select
                value={category}
                onChange={(e) => setCategory(e.target.value)}
                className="rounded-lg border px-2.5 py-2 text-xs outline-none"
                style={{ backgroundColor: "var(--surface)", borderColor: "var(--border)", color: "var(--fg)" }}
              >
                <option value="">Default category</option>
                {categories.map((c) => (
                  <option key={c.name} value={c.name}>
                    {c.name}
                  </option>
                ))}
              </select>
            )}

            <button
              type="button"
              disabled={submitting || selected.size === 0}
              onClick={() => void handleQueue()}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg text-xs font-semibold disabled:opacity-40 cursor-pointer"
              style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
            >
              <Download className="w-3.5 h-3.5" />
              Queue {selected.size} in gdl
            </button>
          </div>
        </div>

        {status && (
          <div
            className="rounded-lg border px-3.5 py-2 text-xs font-medium"
            style={{
              backgroundColor: "rgba(52, 211, 153, 0.12)",
              borderColor: "rgba(52, 211, 153, 0.35)",
              color: "var(--success)",
            }}
          >
            {status}
          </div>
        )}

        {/* Filter Bar */}
        <div className="flex items-center justify-between gap-3 flex-wrap">
          <div className="flex items-center gap-1.5 flex-wrap">
            {(
              [
                ["all", "All"],
                ["archive", "Archives"],
                ["torrent", "Torrents"],
                ["video", "Video"],
                ["audio", "Audio"],
                ["image", "Images"],
                ["document", "Docs"],
              ] as const
            ).map(([k, label]) => (
              <button
                key={k}
                type="button"
                onClick={() => setKind(k)}
                className="px-2.5 py-1 rounded-full text-xs font-medium border cursor-pointer"
                style={{
                  backgroundColor: kind === k ? "var(--surface-3)" : "var(--surface)",
                  borderColor: kind === k ? "var(--accent)" : "var(--border)",
                  color: kind === k ? "var(--fg)" : "var(--muted)",
                }}
              >
                {label}
              </button>
            ))}
          </div>

          <div className="flex items-center gap-2">
            <div
              className="flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5"
              style={{ backgroundColor: "var(--field)", borderColor: "var(--border)" }}
            >
              <Search className="w-3.5 h-3.5" style={{ color: "var(--muted)" }} />
              <input
                type="text"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Filter text or regex…"
                className="bg-transparent text-xs outline-none w-48"
                style={{ color: "var(--fg)" }}
              />
            </div>

            <button
              type="button"
              onClick={selectAllVisible}
              className="px-2.5 py-1.5 rounded-lg text-xs border cursor-pointer"
              style={{ borderColor: "var(--border)", backgroundColor: "var(--surface)" }}
            >
              Select visible
            </button>
            <button
              type="button"
              onClick={clearVisible}
              className="px-2.5 py-1.5 rounded-lg text-xs border cursor-pointer"
              style={{ borderColor: "var(--border)", backgroundColor: "var(--surface)" }}
            >
              Clear
            </button>
          </div>
        </div>

        {/* Links Table */}
        <div
          className="rounded-xl border divide-y overflow-hidden"
          style={{ backgroundColor: "var(--surface)", borderColor: "var(--border)" }}
        >
          {filtered.length === 0 ? (
            <div className="p-8 text-center text-xs" style={{ color: "var(--muted)" }}>
              No matching links found on this page.
            </div>
          ) : (
            filtered.map((link) => {
              const checked = selected.has(link.url);
              return (
                <button
                  key={link.url}
                  type="button"
                  onClick={() => toggleOne(link.url)}
                  className="w-full flex items-center gap-3 px-3.5 py-2.5 text-left hover:opacity-90 cursor-pointer"
                  style={{
                    borderColor: "var(--border)",
                    backgroundColor: checked ? "rgba(96, 165, 250, 0.08)" : "transparent",
                  }}
                >
                  {checked ? (
                    <CheckSquare className="w-4 h-4 shrink-0" style={{ color: "var(--accent)" }} />
                  ) : (
                    <Square className="w-4 h-4 shrink-0" style={{ color: "var(--muted)" }} />
                  )}
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-medium truncate">{link.filename}</div>
                    <div className="text-[11px] font-mono-num truncate" style={{ color: "var(--muted)" }}>
                      {link.url}
                    </div>
                  </div>
                  {link.ext && (
                    <span
                      className="px-2 py-0.5 rounded text-[10px] font-mono-num uppercase shrink-0"
                      style={{ backgroundColor: "var(--surface-2)", color: "var(--muted)" }}
                    >
                      {link.ext}
                    </span>
                  )}
                </button>
              );
            })
          )}
        </div>
      </div>
    </div>
  );
}

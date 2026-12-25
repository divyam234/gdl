import { useMemo, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useStore } from "@tanstack/react-store";
import { Button, Chip, Tabs } from "@heroui/react";
import {
  AlertTriangle,
  Archive,
  CheckCircle2,
  Copy,
  History,
  Magnet,
  Package,
  RotateCcw,
  Trash2,
} from "lucide-react";
import { toast } from "sonner";
import {
  useCategories,
  useDownloadMutations,
  useStoppedDownloads,
} from "../hooks/useGdl";
import { extractFilename, extractHost, formatBytes } from "../lib/format";
import { isArchiveFilename } from "../lib/rpc";
import { uiActions, uiStore } from "../store/uiStore";

type FilterMode = "all" | "complete" | "error";

export function HistoryPage() {
  const navigate = useNavigate();
  const { data: stopped = [] } = useStoppedDownloads();
  const { retryTask, purgeStopped, pruneMissing, extractTask } = useDownloadMutations();
  const searchQuery = useStore(uiStore, (s) => s.searchQuery);
  const [filter, setFilter] = useState<FilterMode>("all");
  const { data: categories = [] } = useCategories();

  const categoryColors = useMemo(() => {
    const map: Record<string, string> = {};
    for (const c of categories) {
      if (c.color) map[c.name] = c.color;
    }
    return map;
  }, [categories]);

  const filtered = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return stopped.filter((t) => {
      if (filter === "complete" && t.status !== "complete") return false;
      if (filter === "error" && t.status !== "error" && t.status !== "removed") {
        return false;
      }
      if (!q) return true;
      const f = t.files?.[0];
      const name = (
        t.bittorrent?.info?.name ||
        extractFilename(f?.path || f?.uris?.[0]?.uri, t.gid)
      ).toLowerCase();
      const host = extractHost(f?.uris?.[0]?.uri).toLowerCase();
      return (
        name.includes(q) ||
        host.includes(q) ||
        t.gid.toLowerCase().includes(q) ||
        (t.category || "").toLowerCase().includes(q) ||
        (t.packageName || "").toLowerCase().includes(q)
      );
    });
  }, [stopped, filter, searchQuery]);

  const stats = useMemo(() => {
    let complete = 0;
    let error = 0;
    let missing = 0;
    let totalBytes = 0;
    for (const t of stopped) {
      if (t.status === "complete") {
        complete++;
        if (t.fileMissing) missing++;
        totalBytes += Number(t.totalLength) || Number(t.completedLength) || 0;
      } else {
        error++;
      }
    }
    return { all: stopped.length, complete, error, missing, totalBytes };
  }, [stopped]);

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-lg font-semibold text-[var(--foreground)]">
            History & Checksum Ledger
          </h1>
          <p className="text-xs text-[var(--muted)]">
            Completed, stopped, and errored transfers
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {stats.missing > 0 && (
            <Button
              size="sm"
              variant="secondary"
              isPending={pruneMissing.isPending}
              onPress={() => pruneMissing.mutate()}
            >
              <AlertTriangle className="h-3.5 w-3.5 text-[var(--warning)]" />
              Clean Missing ({stats.missing})
            </Button>
          )}
          <Button
            size="sm"
            variant="danger-soft"
            isDisabled={stopped.length === 0}
            onPress={() => purgeStopped.mutate()}
          >
            <Trash2 className="h-3.5 w-3.5" />
            Purge History
          </Button>
        </div>
      </div>

      {/* Filter Tabs + Category Filter */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Tabs
          className="gdl-tabs"
          selectedKey={filter}
          onSelectionChange={(key) => setFilter(String(key) as FilterMode)}
        >
          <Tabs.ListContainer>
            <Tabs.List aria-label="History filter">
              <Tabs.Tab id="all">
                All ({stats.all})
                <Tabs.Indicator />
              </Tabs.Tab>
              <Tabs.Tab id="complete">
                Completed ({stats.complete})
                <Tabs.Indicator />
              </Tabs.Tab>
              <Tabs.Tab id="error">
                Errors / Removed ({stats.error})
                <Tabs.Indicator />
              </Tabs.Tab>
            </Tabs.List>
          </Tabs.ListContainer>
        </Tabs>

      </div>

      {filtered.length === 0 ? (
        <div className="gdl-card flex flex-col items-center justify-center gap-2.5 px-6 py-16 text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--surface-secondary)] text-[var(--muted)]">
            <History className="h-6 w-6" />
          </div>
          <p className="text-sm font-semibold">No history entries</p>
          <p className="text-xs text-[var(--muted)]">
            Finished and stopped downloads will be recorded here.
          </p>
        </div>
      ) : (
        <div className="gdl-card overflow-hidden">
          <div className="overflow-x-auto">
            <table className="w-full min-w-[680px] text-left text-xs">
              <thead className="border-b border-[var(--border)] bg-[var(--surface-secondary)] text-[var(--muted)]">
                <tr>
                  <th className="px-4 py-3 font-medium">File</th>
                  <th className="px-4 py-3 font-medium">Integrity / Status</th>
                  <th className="px-4 py-3 text-right font-medium">Size</th>
                  <th className="px-4 py-3 font-medium">Host / Diagnostics</th>
                  <th className="px-4 py-3 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--separator)]">
                {filtered.map((task) => {
                  const f = task.files?.[0];
                  const uri = f?.uris?.[0]?.uri;
                  const isTorrent = Boolean(
                    task.isTorrent ||
                      task.infoHash ||
                      task.bittorrent ||
                      uri?.startsWith("magnet:"),
                  );
                  const name =
                    task.bittorrent?.info?.name || extractFilename(f?.path || uri, task.gid);
                  const total = Number(task.totalLength) || Number(task.completedLength) || 0;
                  const isOk = task.status === "complete";
                  const isMissing = Boolean(task.fileMissing);

                  return (
                    <tr
                      key={task.gid}
                      onClick={() =>
                        void navigate({ to: "/downloads/$gid", params: { gid: task.gid } })
                      }
                      className="cursor-pointer transition-colors hover:bg-[var(--surface-secondary)]/50"
                    >
                      <td className="max-w-[260px] px-4 py-3">
                        <div className="flex items-center gap-2">
                          <span className="truncate font-medium text-[var(--foreground)]">
                            {name}
                          </span>
                          {task.category && (
                            <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-[var(--border)] bg-[var(--surface-secondary)] px-2 py-0.5 text-[10px] font-medium text-[var(--foreground)]">
                              <span
                                className="h-1.5 w-1.5 rounded-full"
                                style={{
                                  backgroundColor:
                                    categoryColors[task.category] || "var(--accent)",
                                }}
                              />
                              {task.category}
                            </span>
                          )}
                          {task.packageName && (
                            <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-[var(--border)] bg-[var(--surface-secondary)] px-2 py-0.5 text-[10px] font-medium text-[var(--muted)]">
                              <Package className="h-2.5 w-2.5 text-[var(--accent)]" />
                              <span className="max-w-[110px] truncate">{task.packageName}</span>
                            </span>
                          )}
                        </div>
                        <div
                          className={`truncate font-mono text-[11px] text-[var(--muted)] ${
                            isMissing ? "line-through opacity-70" : ""
                          }`}
                        >
                          {f?.path || task.dir}
                        </div>
                      </td>
                      <td className="px-4 py-3">
                        <Chip
                          size="sm"
                          variant="soft"
                          color={isOk ? (isMissing ? "warning" : "success") : "danger"}
                          className="capitalize"
                        >
                          <span className="inline-flex items-center gap-1">
                            {isOk && !isMissing ? (
                              <CheckCircle2 className="h-3 w-3" />
                            ) : (
                              <AlertTriangle className="h-3 w-3" />
                            )}
                            {isOk
                              ? isMissing
                                ? "Missing on disk"
                                : "Verified"
                              : task.errorCode && task.errorCode !== "0"
                                ? `Exit ${task.errorCode}`
                                : task.status}
                          </span>
                        </Chip>
                      </td>
                      <td className="px-4 py-3 text-right font-mono tabular-nums text-[var(--foreground)]">
                        {formatBytes(total)}
                      </td>
                      <td className="max-w-[220px] px-4 py-3">
                        {task.errorMessage ? (
                          <span className="line-clamp-2 font-mono text-[11px] text-[var(--danger)]">
                            {task.errorMessage}
                          </span>
                        ) : isTorrent ? (
                          <span className="inline-flex items-center gap-1 font-mono text-[var(--muted)]">
                            <Magnet className="h-3.5 w-3.5 text-[var(--accent)] opacity-85" />
                            BitTorrent
                          </span>
                        ) : (
                          <span className="font-mono text-[var(--muted)]">
                            {extractHost(uri)}
                          </span>
                        )}
                      </td>
                      <td
                        className="px-4 py-3 text-right"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <div className="inline-flex items-center gap-1">
                          {uri && (
                            <Button
                              isIconOnly
                              size="sm"
                              variant="ghost"
                              aria-label="Copy URL"
                              onPress={() => {
                                void navigator.clipboard.writeText(uri);
                                toast.success("Copied URL");
                              }}
                            >
                              <Copy className="h-3.5 w-3.5" />
                            </Button>
                          )}
                          {isOk && !isMissing && isArchiveFilename(name) && (
                            <Button
                              isIconOnly
                              size="sm"
                              variant="ghost"
                              aria-label="Extract archive"
                              isPending={extractTask.isPending}
                              onPress={() => extractTask.mutate({ gid: task.gid })}
                            >
                              <Archive className="h-3.5 w-3.5 text-[var(--accent)]" />
                            </Button>
                          )}
                          <Button
                            isIconOnly
                            size="sm"
                            variant="ghost"
                            aria-label="Retry download"
                            isPending={retryTask.isPending}
                            onPress={() => retryTask.mutate(task.gid)}
                          >
                            <RotateCcw className="h-3.5 w-3.5 text-[var(--accent)]" />
                          </Button>
                          <Button
                            isIconOnly
                            size="sm"
                            variant="ghost"
                            aria-label="Delete entry"
                            onPress={() => {
                              uiActions.openDeleteModal({
                                gid: task.gid,
                                filename: name,
                                status: task.status,
                                path: f?.path,
                                fileMissing: task.fileMissing,
                                isTorrent,
                              });
                            }}
                          >
                            <Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          {/* Session Summary Footer */}
          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border)] bg-[var(--surface-secondary)]/50 px-4 py-2.5 font-mono text-[11px] text-[var(--muted)] tabular-nums">
            <span>
              Session total: {formatBytes(stats.totalBytes)} downloaded · {stats.complete} completed · {stats.error} errors
            </span>
            <span>Showing {filtered.length} of {stats.all}</span>
          </div>
        </div>
      )}
    </div>
  );
}

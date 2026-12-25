import { useMemo } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useStore } from "@tanstack/react-store";
import { Button, Chip } from "@heroui/react";
import { Download, Pause, Play, Plus } from "lucide-react";
import { PackageGroupList } from "../components/PackageGroupList";
import { ThroughputSparkline } from "../components/ThroughputSparkline";
import {
  useActiveDownloads,
  useCategories,
  useDownloadMutations,
  useGlobalOptions,
  useTelemetry,
} from "../hooks/useGdl";
import { extractFilename, extractHost, formatBytes, formatSpeed } from "../lib/format";
import { uiActions, uiStore } from "../store/uiStore";

export function ActivePage() {
  const { data: active = [] } = useActiveDownloads();
  const { data: telemetry } = useTelemetry();
  const { data: globalOpts } = useGlobalOptions();
  const { data: categories = [] } = useCategories();
  const { pause, unpause, pauseAll, unpauseAll, pausePackage, resumePackage, removePackage } =
    useDownloadMutations();

  const navigate = useNavigate();
  const searchQuery = useStore(uiStore, (s) => s.searchQuery);
  const speedHistory = useStore(uiStore, (s) => s.speedHistory);

  const speedCap = globalOpts?.["max-overall-download-limit"];
  const capLabel = !speedCap || speedCap === "0" ? "Cap: Unlimited" : `Cap: ${speedCap}/s`;

  const categoryColors = useMemo(() => {
    const map: Record<string, string> = {};
    for (const c of categories) {
      if (c.color) map[c.name] = c.color;
    }
    return map;
  }, [categories]);

  const filtered = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return active;
    return active.filter((t) => {
      const f = t.files?.[0];
      const name = extractFilename(f?.path || f?.uris?.[0]?.uri, t.gid).toLowerCase();
      const host = extractHost(f?.uris?.[0]?.uri).toLowerCase();
      return (
        name.includes(q) ||
        host.includes(q) ||
        t.gid.toLowerCase().includes(q) ||
        (t.category || "").toLowerCase().includes(q) ||
        (t.packageName || "").toLowerCase().includes(q)
      );
    });
  }, [active, searchQuery]);

  return (
    <div className="space-y-6">
      {/* Live Throughput Hero Card */}
      <section className="gdl-card overflow-hidden p-5">
        <div className="flex flex-col gap-4 md:flex-row md:items-center md:justify-between">
          <div>
            <div className="flex items-center gap-2">
              <span className="text-xs font-medium uppercase tracking-wider text-[var(--muted)]">
                Aggregate Throughput
              </span>
              <Chip size="sm" variant="soft" color="default" className="font-mono text-[11px]">
                {capLabel}
              </Chip>
            </div>
            <div className="mt-1 flex flex-wrap items-baseline gap-3">
              <span className="font-mono text-3xl font-bold tracking-tight text-[var(--foreground)] tabular-nums">
                {formatSpeed(telemetry?.downloadSpeed ?? 0)}
              </span>
              <span className="font-mono text-xs text-[var(--muted)] tabular-nums">
                {telemetry?.totalConns ?? 0} active TCP streams ·{" "}
                {telemetry ? formatBytes(telemetry.rssBytes) : "—"} RSS
              </span>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              variant="secondary"
              isDisabled={active.length === 0}
              onPress={() => pauseAll.mutate()}
            >
              <Pause className="h-3.5 w-3.5" />
              Pause All
            </Button>
            <Button
              size="sm"
              variant="secondary"
              onPress={() => unpauseAll.mutate()}
            >
              <Play className="h-3.5 w-3.5" />
              Resume All
            </Button>
            <Button
              size="sm"
              variant="primary"
              onPress={() => uiActions.setAddModalOpen(true)}
            >
              <Plus className="h-3.5 w-3.5" />
              Add Download
            </Button>
          </div>
        </div>

        <div className="mt-4">
          <ThroughputSparkline samples={speedHistory} height={76} />
        </div>
      </section>

      {/* Active Queue List */}
      <section className="space-y-3">
        <div className="flex items-center justify-between">
          <h1 className="text-sm font-semibold text-[var(--foreground)]">
            Active Transfers ({filtered.length})
          </h1>
          <span className="hidden text-xs text-[var(--muted)] sm:inline">
            Click any transfer to open Segment Heatmap & Mirror Inspector
          </span>
        </div>


        {filtered.length === 0 ? (
          <div className="gdl-card flex flex-col items-center justify-center gap-3 px-6 py-16 text-center">
            <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--surface-secondary)] text-[var(--accent)]">
              <Download className="h-6 w-6" />
            </div>
            <div>
              <p className="text-sm font-semibold text-[var(--foreground)]">
                {searchQuery ? "No matching active downloads" : "Queue is idle"}
              </p>
              <p className="mt-1 text-xs text-[var(--muted)]">
                {searchQuery
                  ? "Clear the search filter or check Waiting / History."
                  : "Press N or click New Download to start a multi-connection transfer."}
              </p>
            </div>
            {!searchQuery && (
              <Button
                size="sm"
                variant="primary"
                onPress={() => uiActions.setAddModalOpen(true)}
              >
                <Plus className="h-4 w-4" />
                New Download
              </Button>
            )}
          </div>
        ) : (
          <PackageGroupList
            tasks={filtered}
            categoryColors={categoryColors}
            onSelect={(gid) =>
              void navigate({ to: "/downloads/$gid", params: { gid } })
            }
            onPause={(gid) => pause.mutate(gid)}
            onResume={(gid) => unpause.mutate(gid)}
            onPausePackage={(pkgId) => pausePackage.mutate(pkgId)}
            onResumePackage={(pkgId) => resumePackage.mutate(pkgId)}
            onRemovePackage={(pkgId) => removePackage.mutate(pkgId)}
            onRemove={(task) => {
              const f = task.files?.[0];
              const isTorrent = Boolean(
                task.isTorrent ||
                  task.infoHash ||
                  task.bittorrent ||
                  f?.uris?.[0]?.uri?.startsWith("magnet:"),
              );
              uiActions.openDeleteModal({
                gid: task.gid,
                filename:
                  task.bittorrent?.info?.name ||
                  extractFilename(f?.path || f?.uris?.[0]?.uri, task.gid),
                status: task.status,
                path: f?.path,
                fileMissing: task.fileMissing,
                isTorrent,
              });
            }}
          />
        )}
      </section>
    </div>
  );
}

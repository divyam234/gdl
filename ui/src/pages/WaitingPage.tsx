import { useMemo } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useStore } from "@tanstack/react-store";
import { Button } from "@heroui/react";
import { Clock, Play, Plus } from "lucide-react";
import { PackageGroupList } from "../components/PackageGroupList";
import {
  useCategories,
  useDownloadMutations,
  useWaitingDownloads,
} from "../hooks/useGdl";
import { extractFilename, extractHost } from "../lib/format";
import { uiActions, uiStore } from "../store/uiStore";

export function WaitingPage() {
  const { data: waiting = [] } = useWaitingDownloads();
  const { data: categories = [] } = useCategories();
  const { pause, unpause, unpauseAll, pausePackage, resumePackage, removePackage } =
    useDownloadMutations();

  const navigate = useNavigate();
  const searchQuery = useStore(uiStore, (s) => s.searchQuery);

  const categoryColors = useMemo(() => {
    const map: Record<string, string> = {};
    for (const c of categories) {
      if (c.color) map[c.name] = c.color;
    }
    return map;
  }, [categories]);

  const filtered = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return waiting;
    return waiting.filter((t) => {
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
  }, [waiting, searchQuery]);

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-lg font-semibold text-[var(--foreground)]">
            Waiting & Paused ({filtered.length})
          </h1>
          <p className="text-xs text-[var(--muted)]">
            Queued jobs awaiting a concurrency slot or manually paused transfers
          </p>
        </div>

        <div className="flex items-center gap-2">
          <Button
            size="sm"
            variant="secondary"
            isDisabled={waiting.length === 0}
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


      {filtered.length === 0 ? (
        <div className="gdl-card flex flex-col items-center justify-center gap-2.5 px-6 py-16 text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--surface-secondary)] text-[var(--muted)]">
            <Clock className="h-6 w-6" />
          </div>
          <p className="text-sm font-semibold">No waiting or paused downloads</p>
          <p className="text-xs text-[var(--muted)]">
            Paused or queued downloads will appear here.
          </p>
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
    </div>
  );
}

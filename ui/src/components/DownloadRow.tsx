import { Button, Chip } from "@heroui/react";
import {
  Activity,
  AlertTriangle,
  ArrowUp,
  ChevronRight,
  FolderTree,
  Globe,
  Layers,
  Magnet,
  Pause,
  Play,
  Trash2,
  Users,
} from "lucide-react";
import {
  extractFilename,
  extractHost,
  formatBytes,
  formatEta,
  formatSpeed,
} from "../lib/format";
import type { Aria2TaskStatus } from "../lib/rpc";
import { CompactSegmentStrip } from "./SegmentBar";

interface DownloadRowProps {
  task: Aria2TaskStatus;
  selected?: boolean;
  categoryColor?: string;
  onSelect: (gid: string) => void;
  onPause: (gid: string) => void;
  onResume: (gid: string) => void;
  onRemove: (gid: string) => void;
}

export function DownloadRow({
  task,
  selected = false,
  categoryColor,
  onSelect,
  onPause,
  onResume,
  onRemove,
}: DownloadRowProps) {
  const total = Number(task.totalLength) || 0;
  const completed = Number(task.completedLength) || 0;
  const speed = Number(task.downloadSpeed) || 0;
  const uploadSpeed = Number(task.uploadSpeed) || 0;
  const uploadLength = Number(task.uploadLength) || 0;
  const conns = Number(task.connections) || 0;
  const numSeeders = Number(task.numSeeders) || 0;
  const pct = total > 0 ? Math.min(100, (completed / total) * 100) : 0;

  const firstFile = task.files?.[0];
  const uris = firstFile?.uris ?? [];
  const firstUri = uris[0]?.uri;
  const isTorrent = Boolean(
    task.isTorrent ||
      task.infoHash ||
      task.bittorrent ||
      firstUri?.startsWith("magnet:"),
  );
  const isSeeding =
    isTorrent &&
    (task.seeder === "true" || (task.status === "active" && pct >= 99.95 && uploadSpeed > 0));
  const filename =
    task.bittorrent?.info?.name ||
    extractFilename(firstFile?.path || firstUri, task.gid);
  const host = isTorrent ? "BitTorrent" : extractHost(firstUri);
  const fileCount = task.files?.length ?? 0;
  const shareRatio = completed > 0 ? uploadLength / completed : 0;
  const isActive = task.status === "active";
  const isPaused = task.status === "paused" || task.status === "waiting";

  const statusColor =
    task.status === "active"
      ? "accent"
      : task.status === "complete"
        ? "success"
        : task.status === "error"
          ? "danger"
          : "default";

  return (
    <div
      onClick={() => onSelect(task.gid)}
      role="button"
      tabIndex={0}
      onKeyDown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onSelect(task.gid);
        }
      }}
      className={`group gdl-card cursor-pointer p-4 transition-all duration-150 ${
        selected
          ? "ring-2 ring-[var(--accent)] border-[var(--accent)]"
          : "hover:border-[var(--accent)]/60"
      }`}
    >
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex items-center gap-2.5">
            <span className="truncate text-sm font-semibold text-[var(--foreground)]">
              {filename}
            </span>
            <Chip size="sm" variant="soft" color={statusColor} className="capitalize">
              {isSeeding ? "Seeding" : task.status}
            </Chip>
            {isTorrent && (
              <Chip size="sm" variant="soft" color="accent" className="font-mono text-[10px]">
                <span className="inline-flex items-center gap-1">
                  <Magnet className="h-3 w-3" />
                  BT
                </span>
              </Chip>
            )}
            {task.fileMissing && (
              <Chip size="sm" variant="soft" color="warning">
                <span className="inline-flex items-center gap-1">
                  <AlertTriangle className="h-3 w-3" />
                  File missing
                </span>
              </Chip>
            )}
            {task.category && (
              <span className="inline-flex items-center gap-1.5 rounded-full border border-[var(--border)] bg-[var(--surface-secondary)] px-2 py-0.5 text-[11px] font-medium text-[var(--foreground)]">
                <span
                  className="h-2 w-2 rounded-full"
                  style={{ backgroundColor: categoryColor || "var(--accent)" }}
                />
                {task.category}
              </span>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-[var(--muted)]">
            <span className="inline-flex items-center gap-1 font-mono">
              {isTorrent ? (
                <Magnet className="h-3.5 w-3.5 text-[var(--accent)] opacity-85" />
              ) : (
                <Globe className="h-3.5 w-3.5 opacity-75" />
              )}
              {host}
            </span>
            {!isTorrent && uris.length > 1 && (
              <span className="inline-flex items-center gap-1 font-mono text-[var(--accent)]">
                <Layers className="h-3.5 w-3.5" />
                {uris.length} mirrors
              </span>
            )}
            {isTorrent && fileCount > 1 && (
              <span className="inline-flex items-center gap-1 font-mono">
                <FolderTree className="h-3.5 w-3.5 opacity-75" />
                {fileCount} files
              </span>
            )}
            <span className="font-mono tabular-nums">
              {formatBytes(completed)} / {total > 0 ? formatBytes(total) : "Unknown"}
            </span>
            {isActive && isTorrent ? (
              <>
                <span className="inline-flex items-center gap-1 font-mono tabular-nums">
                  <Users className="h-3.5 w-3.5 text-[var(--accent)]" />
                  {conns} peer{conns === 1 ? "" : "s"}
                  {numSeeders > 0 ? ` (${numSeeders} seed)` : ""}
                </span>
                {(uploadSpeed > 0 || uploadLength > 0) && (
                  <span className="inline-flex items-center gap-1 font-mono tabular-nums text-[var(--success)]">
                    <ArrowUp className="h-3 w-3" />
                    {formatSpeed(uploadSpeed)}
                    {shareRatio > 0 ? ` · ${shareRatio.toFixed(2)}x` : ""}
                  </span>
                )}
              </>
            ) : (
              isActive && (
                <span className="inline-flex items-center gap-1 font-mono tabular-nums">
                  <Activity className="h-3.5 w-3.5 text-[var(--accent)]" />
                  {conns} conn{conns === 1 ? "" : "s"}
                </span>
              )
            )}
            <span className="font-mono text-[11px] opacity-70">#{task.gid.slice(0, 8)}</span>
          </div>
        </div>

        <div
          className="flex items-center justify-between gap-3 sm:justify-end"
          onClick={(e) => e.stopPropagation()}
        >
          <div className="text-right font-mono tabular-nums">
            <div className="text-sm font-semibold text-[var(--foreground)]">
              {isSeeding
                ? `↑ ${formatSpeed(uploadSpeed)}`
                : isActive
                  ? formatSpeed(speed)
                  : `${pct.toFixed(1)}%`}
            </div>
            <div className="text-[11px] text-[var(--muted)]">
              {isSeeding
                ? `Ratio ${shareRatio.toFixed(2)}`
                : isActive
                  ? `ETA ${formatEta(Math.max(0, total - completed), speed)}`
                  : task.status === "complete"
                    ? "Completed"
                    : task.status === "error"
                      ? "Error"
                      : task.status === "removed"
                        ? "Removed"
                        : task.status === "paused"
                          ? "Paused"
                          : "Queued"}
            </div>
          </div>

          <div className="flex items-center gap-1">
            {isActive && (
              <Button
                isIconOnly
                size="sm"
                variant="ghost"
                aria-label="Pause download"
                onPress={() => onPause(task.gid)}
              >
                <Pause className="h-4 w-4" />
              </Button>
            )}
            {isPaused && (
              <Button
                isIconOnly
                size="sm"
                variant="ghost"
                aria-label="Resume download"
                onPress={() => onResume(task.gid)}
              >
                <Play className="h-4 w-4 text-[var(--accent)]" />
              </Button>
            )}
            <Button
              isIconOnly
              size="sm"
              variant="ghost"
              aria-label="Remove download"
              onPress={() => onRemove(task.gid)}
            >
              <Trash2 className="h-4 w-4 text-[var(--danger)]" />
            </Button>
            <ChevronRight className="h-4 w-4 text-[var(--muted)] opacity-60 transition-transform group-hover:translate-x-0.5" />
          </div>
        </div>
      </div>

      <div className="mt-3 flex items-center gap-3">
        <CompactSegmentStrip percent={pct} active={isActive} segments={20} />
        <span className="w-12 text-right font-mono text-xs text-[var(--muted)] tabular-nums">
          {pct.toFixed(1)}%
        </span>
      </div>
    </div>
  );
}

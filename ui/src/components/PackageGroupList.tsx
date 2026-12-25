import { useMemo, useState } from "react";
import { Button, Chip } from "@heroui/react";
import { ChevronDown, ChevronRight, Package, Pause, Play, Trash2 } from "lucide-react";
import { formatBytes, formatEta, formatSpeed } from "../lib/format";
import type { Aria2TaskStatus } from "../lib/rpc";
import { DownloadRow } from "./DownloadRow";
import { CompactSegmentStrip } from "./SegmentBar";

interface PackageGroupListProps {
  tasks: Aria2TaskStatus[];
  categoryColors: Record<string, string>;
  onSelect: (gid: string) => void;
  onPause: (gid: string) => void;
  onResume: (gid: string) => void;
  onRemove: (task: Aria2TaskStatus) => void;
  onPausePackage?: (packageId: string) => void;
  onResumePackage?: (packageId: string) => void;
  onRemovePackage?: (packageId: string) => void;
}

type ListEntry =
  | { kind: "single"; task: Aria2TaskStatus }
  | {
      kind: "package";
      key: string;
      packageId?: string;
      packageName: string;
      tasks: Aria2TaskStatus[];
    };

export function PackageGroupList({
  tasks,
  categoryColors,
  onSelect,
  onPause,
  onResume,
  onRemove,
  onPausePackage,
  onResumePackage,
  onRemovePackage,
}: PackageGroupListProps) {
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});

  const entries = useMemo<ListEntry[]>(() => {
    const out: ListEntry[] = [];
    const pkgIndex = new Map<string, number>();

    for (const task of tasks) {
      const pkgId = task.packageId?.trim();
      const pkgName = task.packageName?.trim();
      if (!pkgId && !pkgName) {
        out.push({ kind: "single", task });
        continue;
      }

      const key = pkgId || `name:${pkgName}`;
      const existingIdx = pkgIndex.get(key);
      if (existingIdx !== undefined) {
        const entry = out[existingIdx];
        if (entry.kind === "package") {
          entry.tasks.push(task);
        }
      } else {
        pkgIndex.set(key, out.length);
        out.push({
          kind: "package",
          key,
          packageId: pkgId || undefined,
          packageName: pkgName || (pkgId ? `Package #${pkgId.slice(0, 8)}` : "Package"),
          tasks: [task],
        });
      }
    }
    return out;
  }, [tasks]);

  const toggleCollapse = (key: string) => {
    setCollapsed((prev) => ({ ...prev, [key]: !prev[key] }));
  };

  return (
    <div className="space-y-3">
      {entries.map((entry) => {
        if (entry.kind === "single") {
          const { task } = entry;
          return (
            <DownloadRow
              key={task.gid}
              task={task}
              categoryColor={task.category ? categoryColors[task.category] : undefined}
              onSelect={onSelect}
              onPause={onPause}
              onResume={onResume}
              onRemove={() => onRemove(task)}
            />
          );
        }

        const isCollapsed = Boolean(collapsed[entry.key]);
        let totalBytes = 0;
        let completedBytes = 0;
        let aggregateSpeed = 0;
        let hasActive = false;
        let hasPausedOrWaiting = false;

        for (const t of entry.tasks) {
          totalBytes += Number(t.totalLength) || 0;
          completedBytes += Number(t.completedLength) || 0;
          aggregateSpeed += Number(t.downloadSpeed) || 0;
          if (t.status === "active") hasActive = true;
          if (t.status === "paused" || t.status === "waiting") hasPausedOrWaiting = true;
        }

        const pct = totalBytes > 0 ? Math.min(100, (completedBytes / totalBytes) * 100) : 0;

        return (
          <div
            key={entry.key}
            className="rounded-2xl border border-[var(--border)] bg-[var(--surface-secondary)]/35 p-2.5 transition-colors"
          >
            <div
              role="button"
              tabIndex={0}
              onClick={() => toggleCollapse(entry.key)}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") {
                  e.preventDefault();
                  toggleCollapse(entry.key);
                }
              }}
              className="flex cursor-pointer flex-col gap-2.5 rounded-xl px-2.5 py-2 transition-colors hover:bg-[var(--surface-secondary)]/70 sm:flex-row sm:items-center sm:justify-between"
            >
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  {isCollapsed ? (
                    <ChevronRight className="h-4 w-4 shrink-0 text-[var(--muted)]" />
                  ) : (
                    <ChevronDown className="h-4 w-4 shrink-0 text-[var(--muted)]" />
                  )}
                  <Package className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                  <span className="truncate text-sm font-semibold text-[var(--foreground)]">
                    {entry.packageName}
                  </span>
                  <Chip size="sm" variant="soft" color="default" className="font-mono text-[10px]">
                    {entry.tasks.length} {entry.tasks.length === 1 ? "file" : "files"}
                  </Chip>
                </div>
                <div className="flex flex-wrap items-center gap-x-4 gap-y-1 pl-6 text-xs text-[var(--muted)] font-mono tabular-nums">
                  <span>
                    {formatBytes(completedBytes)} / {totalBytes > 0 ? formatBytes(totalBytes) : "Unknown"}
                  </span>
                  {hasActive && (
                    <span>
                      {formatSpeed(aggregateSpeed)} · ETA{" "}
                      {formatEta(Math.max(0, totalBytes - completedBytes), aggregateSpeed)}
                    </span>
                  )}
                  <span>{pct.toFixed(1)}%</span>
                </div>
              </div>

              <div
                className="flex items-center justify-between gap-2 pl-6 sm:justify-end sm:pl-0"
                onClick={(e) => e.stopPropagation()}
              >
                <div className="hidden w-28 sm:block">
                  <CompactSegmentStrip percent={pct} active={hasActive} segments={12} />
                </div>
                {entry.packageId && (
                  <div className="flex items-center gap-1">
                    {hasActive && onPausePackage && (
                      <Button
                        isIconOnly
                        size="sm"
                        variant="ghost"
                        aria-label="Pause package"
                        onPress={() => onPausePackage(entry.packageId!)}
                      >
                        <Pause className="h-4 w-4" />
                      </Button>
                    )}
                    {hasPausedOrWaiting && onResumePackage && (
                      <Button
                        isIconOnly
                        size="sm"
                        variant="ghost"
                        aria-label="Resume package"
                        onPress={() => onResumePackage(entry.packageId!)}
                      >
                        <Play className="h-4 w-4 text-[var(--accent)]" />
                      </Button>
                    )}
                    {onRemovePackage && (
                      <Button
                        isIconOnly
                        size="sm"
                        variant="ghost"
                        aria-label="Remove package"
                        onPress={() => onRemovePackage(entry.packageId!)}
                      >
                        <Trash2 className="h-4 w-4 text-[var(--danger)]" />
                      </Button>
                    )}
                  </div>
                )}
              </div>
            </div>

            {!isCollapsed && (
              <div className="mt-2 space-y-2 pl-3 sm:pl-5">
                {entry.tasks.map((task) => (
                  <DownloadRow
                    key={task.gid}
                    task={task}
                    categoryColor={task.category ? categoryColors[task.category] : undefined}
                    onSelect={onSelect}
                    onPause={onPause}
                    onResume={onResume}
                    onRemove={() => onRemove(task)}
                  />
                ))}
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}

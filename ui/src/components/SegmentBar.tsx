import { formatBytes } from "../lib/format";
import type { SegmentBlock } from "../lib/rpc";

interface CompactSegmentStripProps {
  percent: number;
  active: boolean;
  segments?: number;
}

export function CompactSegmentStrip({
  percent,
  active,
  segments = 16,
}: CompactSegmentStripProps) {
  const clamped = Math.max(0, Math.min(100, percent));
  const filledCount = Math.floor((clamped / 100) * segments);
  const activeHead = active && clamped < 100 ? Math.min(filledCount + 2, segments) : filledCount;

  return (
    <div
      className="flex w-full items-center gap-[3px]"
      role="progressbar"
      aria-valuenow={Math.round(clamped)}
      aria-valuemin={0}
      aria-valuemax={100}
    >
      {Array.from({ length: segments }).map((_, i) => {
        const isDone = i < filledCount;
        const isActive = !isDone && i < activeHead;
        return (
          <span
            key={i}
            className={`h-2 flex-1 rounded-[3px] transition-colors duration-200 ${
              isActive ? "gdl-seg-active" : ""
            }`}
            style={{
              backgroundColor: isDone
                ? "var(--gdl-done)"
                : isActive
                  ? "var(--gdl-steal)"
                  : "var(--gdl-track)",
            }}
          />
        );
      })}
    </div>
  );
}

interface SegmentHeatmapProps {
  segments: SegmentBlock[];
}

export function SegmentHeatmap({ segments }: SegmentHeatmapProps) {
  if (!segments || segments.length === 0) {
    return (
      <div className="rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)] p-4 text-xs text-[var(--muted)]">
        No segment map available yet.
      </div>
    );
  }

  return (
    <div className="space-y-3">
      <div className="grid grid-cols-8 gap-1.5 sm:grid-cols-16">
        {segments.map((seg) => {
          const bg =
            seg.status === "completed"
              ? "var(--gdl-done)"
              : seg.status === "active"
                ? "var(--gdl-steal)"
                : "var(--gdl-track)";
          const rangeLabel =
            seg.end > seg.start
              ? `${formatBytes(seg.start)} – ${formatBytes(seg.end)}`
              : `Segment #${seg.index + 1}`;
          return (
            <div
              key={seg.index}
              title={`#${seg.index + 1} · ${seg.status} · ${rangeLabel}`}
              className={`h-6 rounded-[5px] border border-black/10 transition-transform hover:scale-105 ${
                seg.status === "active" ? "gdl-seg-active" : ""
              }`}
              style={{ backgroundColor: bg }}
            />
          );
        })}
      </div>

      <div className="flex flex-wrap items-center gap-4 text-xs text-[var(--muted)]">
        <span className="inline-flex items-center gap-1.5">
          <span
            className="inline-block h-2.5 w-2.5 rounded-[3px]"
            style={{ backgroundColor: "var(--gdl-done)" }}
          />
          Completed
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span
            className="inline-block h-2.5 w-2.5 rounded-[3px]"
            style={{ backgroundColor: "var(--gdl-steal)" }}
          />
          Active / Work-stealing
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span
            className="inline-block h-2.5 w-2.5 rounded-[3px]"
            style={{ backgroundColor: "var(--gdl-track)" }}
          />
          Pending
        </span>
      </div>
    </div>
  );
}

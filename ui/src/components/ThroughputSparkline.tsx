import { useId, useMemo } from "react";
import { formatSpeed } from "../lib/format";
import type { SpeedSample } from "../store/uiStore";

interface ThroughputSparklineProps {
  samples: SpeedSample[];
  height?: number;
  showAxis?: boolean;
}

export function ThroughputSparkline({
  samples,
  height = 84,
  showAxis = false,
}: ThroughputSparklineProps) {
  const gradId = useId();

  const { linePath, areaPath, peak } = useMemo(() => {
    const width = 600;
    const padTop = 8;
    const padBottom = 6;
    const usableH = height - padTop - padBottom;

    const padded: number[] =
      samples.length >= 2
        ? samples.map((s) => s.speed)
        : [0, ...(samples.length === 1 ? [samples[0]!.speed] : [0])];

    const maxVal = Math.max(...padded, 1024);
    const stepX = width / Math.max(padded.length - 1, 1);

    const pts = padded.map((v, i) => {
      const x = i * stepX;
      const y = padTop + usableH - (v / maxVal) * usableH;
      return [x, y] as const;
    });

    const line = pts
      .map(([x, y], idx) => `${idx === 0 ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`)
      .join(" ");
    const area = `${line} L${width},${height} L0,${height} Z`;

    return { linePath: line, areaPath: area, peak: Math.max(...padded, 0) };
  }, [samples, height]);

  return (
    <div className="relative w-full select-none">
      {showAxis && (
        <div className="mb-1.5 flex items-center justify-between text-[11px] font-mono text-[var(--muted)] tabular-nums">
          <span>Peak: {formatSpeed(peak)}</span>
          <span>Window: {samples.length} samples</span>
        </div>
      )}
      <svg
        viewBox={`0 0 600 ${height}`}
        preserveAspectRatio="none"
        className="w-full overflow-visible"
        style={{ height }}
        aria-label="Live throughput graph"
      >
        <defs>
          <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--accent)" stopOpacity="0.32" />
            <stop offset="100%" stopColor="var(--accent)" stopOpacity="0.0" />
          </linearGradient>
        </defs>
        <line
          x1="0"
          y1={height * 0.33}
          x2="600"
          y2={height * 0.33}
          stroke="var(--gdl-grid)"
          strokeDasharray="4 4"
        />
        <line
          x1="0"
          y1={height * 0.66}
          x2="600"
          y2={height * 0.66}
          stroke="var(--gdl-grid)"
          strokeDasharray="4 4"
        />
        <path d={areaPath} fill={`url(#${gradId})`} />
        <path
          d={linePath}
          fill="none"
          stroke="var(--accent)"
          strokeWidth="2"
          strokeLinejoin="round"
          strokeLinecap="round"
          vectorEffect="non-scaling-stroke"
        />
      </svg>
    </div>
  );
}

import { Link } from "@tanstack/react-router";
import { useStore } from "@tanstack/react-store";
import { Chip } from "@heroui/react";
import {
  Activity,
  Cpu,
  Database,
  Gauge,
  HardDrive,
  Network,
  Terminal,
  Timer,
} from "lucide-react";
import { ThroughputSparkline } from "../components/ThroughputSparkline";
import { useEngineVersion, useTelemetry } from "../hooks/useGdl";
import { formatBytes, formatSpeed, formatUptime } from "../lib/format";
import { uiStore } from "../store/uiStore";

export function TelemetryPage() {
  const { data: telemetry } = useTelemetry();
  const { data: version } = useEngineVersion();
  const speedHistory = useStore(uiStore, (s) => s.speedHistory);
  const engineEvents = useStore(uiStore, (s) => s.engineEvents);

  const hostEntries = Object.entries(telemetry?.hostConnections ?? {}).sort(
    (a, b) => b[1] - a[1],
  );

  const kpis = [
    {
      label: "Live Throughput",
      value: formatSpeed(telemetry?.downloadSpeed ?? 0),
      sub: `${telemetry?.numActive ?? 0} active · ${telemetry?.numWaiting ?? 0} waiting`,
      icon: Gauge,
    },
    {
      label: "Process RSS",
      value: telemetry ? formatBytes(telemetry.rssBytes) : "—",
      sub: telemetry
        ? `Heap ${formatBytes(telemetry.memAllocBytes)} · Sys ${formatBytes(telemetry.memSysBytes)}`
        : "Waiting for engine",
      icon: HardDrive,
    },
    {
      label: "Open TCP Sockets",
      value: String(telemetry?.totalConns ?? 0),
      sub: `${hostEntries.length} active host${hostEntries.length === 1 ? "" : "s"}`,
      icon: Network,
    },
    {
      label: "Go Runtime",
      value: telemetry ? `${telemetry.goroutines} goroutines` : "—",
      sub: telemetry
        ? `GOMAXPROCS ${telemetry.gomaxprocs} / ${telemetry.numCPU} CPUs`
        : "—",
      icon: Cpu,
    },
  ];

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-lg font-semibold text-[var(--foreground)]">
            Engine Telemetry & Diagnostics
          </h1>
          <p className="text-xs text-[var(--muted)]">
            Real-time runtime metrics, memory footprint, and active socket distribution
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {version && (
            <Chip size="sm" variant="soft" color="accent" className="font-mono">
              gdl {version.version}
            </Chip>
          )}
          {telemetry?.persistenceMode && (
            <Link to="/settings/$section" params={{ section: "categories" }}>
              <Chip
                size="sm"
                variant="soft"
                color={telemetry.persistenceMode === "sqlite" ? "success" : "warning"}
                className="font-mono"
              >
                <span className="inline-flex items-center gap-1">
                  <Database className="h-3 w-3" />
                  {telemetry.persistenceMode === "sqlite" ? "SQLite" : "In-Memory"}
                </span>
              </Chip>
            </Link>
          )}
          <Chip size="sm" variant="soft" color="default" className="font-mono tabular-nums">
            <span className="inline-flex items-center gap-1">
              <Timer className="h-3 w-3" />
              Up {formatUptime(telemetry?.uptimeSec ?? 0)}
            </span>
          </Chip>
        </div>
      </div>

      {/* KPI Cards */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        {kpis.map((card) => {
          const Icon = card.icon;
          return (
            <div key={card.label} className="gdl-card p-4">
              <div className="flex items-center justify-between">
                <span className="text-xs font-medium text-[var(--muted)]">
                  {card.label}
                </span>
                <Icon className="h-4 w-4 text-[var(--accent)]" />
              </div>
              <div className="mt-2 font-mono text-xl font-bold text-[var(--foreground)] tabular-nums">
                {card.value}
              </div>
              <div className="mt-1 font-mono text-[11px] text-[var(--muted)] tabular-nums">
                {card.sub}
              </div>
            </div>
          );
        })}
      </div>

      {/* Live Throughput Chart */}
      <section className="gdl-card p-5">
        <div className="mb-3 flex items-center justify-between">
          <div className="flex items-center gap-2">
            <Activity className="h-4 w-4 text-[var(--accent)]" />
            <h2 className="text-sm font-semibold">Aggregate Download Speed (last 60 samples)</h2>
          </div>
          <span className="font-mono text-xs text-[var(--accent)] tabular-nums">
            {formatSpeed(telemetry?.downloadSpeed ?? 0)}
          </span>
        </div>
        <ThroughputSparkline samples={speedHistory} height={160} showAxis />
      </section>

      {/* Bottom Split: Per-host sockets & Live Engine Events */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <section className="gdl-card p-5">
          <h2 className="text-sm font-semibold text-[var(--foreground)]">
            Active Connections by Host
          </h2>
          <p className="mt-0.5 text-xs text-[var(--muted)]">
            Live TCP socket breakdown across active transfers
          </p>

          {hostEntries.length === 0 ? (
            <div className="mt-4 rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)] p-6 text-center text-xs text-[var(--muted)]">
              No active remote connections right now.
            </div>
          ) : (
            <div className="mt-4 space-y-2.5">
              {hostEntries.map(([host, count]) => {
                const maxC = hostEntries[0]?.[1] ?? 1;
                const widthPct = Math.max(8, (count / maxC) * 100);
                return (
                  <div key={host} className="space-y-1">
                    <div className="flex items-center justify-between text-xs font-mono">
                      <span className="truncate text-[var(--foreground)]">{host}</span>
                      <span className="text-[var(--accent)] tabular-nums">
                        {count} socket{count === 1 ? "" : "s"}
                      </span>
                    </div>
                    <div className="h-2 w-full overflow-hidden rounded-full bg-[var(--gdl-track)]">
                      <div
                        className="h-full rounded-full transition-all"
                        style={{
                          width: `${widthPct}%`,
                          backgroundColor: "var(--accent)",
                        }}
                      />
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </section>

        <section className="gdl-card p-5">
          <div className="flex items-center gap-2">
            <Terminal className="h-4 w-4 text-[var(--accent)]" />
            <h2 className="text-sm font-semibold text-[var(--foreground)]">
              Live Engine Events
            </h2>
          </div>
          <p className="mt-0.5 text-xs text-[var(--muted)]">
            Real-time queue, option, and RPC telemetry log
          </p>

          <div className="mt-4 max-h-52 space-y-1.5 overflow-y-auto rounded-xl border border-[var(--border)] bg-[var(--field-background)] p-3 font-mono text-[11px]">
            {engineEvents.map((ev) => (
              <div key={ev.id} className="flex items-start gap-2 leading-relaxed">
                <span className="shrink-0 text-[var(--muted)] tabular-nums">{ev.ts}</span>
                <span className="shrink-0 rounded bg-[var(--accent)]/15 px-1.5 text-[10px] font-semibold text-[var(--accent)]">
                  {ev.tag}
                </span>
                <span className="break-all text-[var(--foreground)]">{ev.message}</span>
              </div>
            ))}
          </div>
        </section>
      </div>

      {/* Engine Capabilities */}
      <section className="gdl-card p-5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold text-[var(--foreground)]">
              Engine Capabilities
            </h2>
            <p className="mt-0.5 text-xs text-[var(--muted)]">
              Advertised by <code className="font-mono">aria2.getVersion</code>
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            {(version?.enabledFeatures ?? [
              "HTTPS",
              "HTTP/2",
              "Metalink",
              "Multi-Mirror",
              "Work-Stealing",
              "JSON-RPC 2.0",
            ]).map((feat) => (
              <Chip key={feat} size="sm" variant="soft" color="default" className="font-mono">
                {feat}
              </Chip>
            ))}
          </div>
        </div>
      </section>
    </div>
  );
}

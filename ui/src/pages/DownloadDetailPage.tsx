import { useEffect, useState } from "react";
import { Link, useNavigate, useParams, useRouter } from "@tanstack/react-router";
import {
  Button,
  Chip,
  Input,
  Label,
  ListBox,
  Select,
  Spinner,
  Tabs,
  TextArea,
  TextField,
} from "@heroui/react";
import {
  AlertTriangle,
  ArrowLeft,
  CheckCircle2,
  Copy,
  FileCheck2,
  FolderOpen,
  Globe,
  Lock,
  Pause,
  Pencil,
  Play,
  RotateCcw,
  Save,
  Server,
  ShieldCheck,
  Sliders,
  Trash2,
} from "lucide-react";
import { toast } from "sonner";
import {
  useCategories,
  useDownloadMutations,
  useTaskDetail,
  useTaskOption,
} from "../hooks/useGdl";
import {
  extractFilename,
  extractHost,
  formatBytes,
  formatEta,
  formatSpeed,
} from "../lib/format";
import { SegmentHeatmap } from "../components/SegmentBar";
import { uiActions } from "../store/uiStore";

type DetailTab = "segments" | "files" | "http" | "options";

export function DownloadDetailPage() {
  const { gid } = useParams({ from: "/downloads/$gid" });
  const navigate = useNavigate();
  const router = useRouter();

  const { data: detail, isLoading, isError } = useTaskDetail(gid);
  const { data: taskOpts } = useTaskOption(gid);
  const { data: categories = [] } = useCategories();
  const { addUri, pause, unpause, changeTaskOption, editTask } = useDownloadMutations();

  const [activeTab, setActiveTab] = useState<DetailTab>("segments");
  const [speedLimit, setSpeedLimit] = useState("");
  const [editUris, setEditUris] = useState("");
  const [editCategory, setEditCategory] = useState("");
  const [editSplit, setEditSplit] = useState("");
  const [editMaxConn, setEditMaxConn] = useState("");
  const [editMinSplit, setEditMinSplit] = useState("");
  const [editLowestSpeed, setEditLowestSpeed] = useState("");
  const [editUserAgent, setEditUserAgent] = useState("");
  const [editReferer, setEditReferer] = useState("");
  const [hydratedGid, setHydratedGid] = useState<string | null>(null);

  useEffect(() => {
    setActiveTab("segments");
    setSpeedLimit("");
    setHydratedGid(null);
  }, [gid]);

  useEffect(() => {
    if (taskOpts?.["max-download-limit"]) {
      setSpeedLimit(taskOpts["max-download-limit"]);
    }
  }, [taskOpts]);

  useEffect(() => {
    if (!detail || hydratedGid === detail.gid) return;
    setEditUris((detail.uris ?? []).join("\n"));
    setEditCategory(detail.category ?? "");
    setEditSplit(detail.split > 0 ? String(detail.split) : "");
    setEditMaxConn(detail.maxConnPerServer > 0 ? String(detail.maxConnPerServer) : "");
    setEditMinSplit(
      taskOpts?.["min-split-size"] ??
        (detail.minSplitSize ? String(detail.minSplitSize) : ""),
    );
    setSpeedLimit(
      taskOpts?.["max-download-limit"] ??
        (detail.rateLimit ? String(detail.rateLimit) : ""),
    );
    setEditLowestSpeed(
      taskOpts?.["lowest-speed-limit"] ??
        (detail.lowestSpeedLimit ? String(detail.lowestSpeedLimit) : ""),
    );
    setEditUserAgent(detail.userAgent ?? taskOpts?.["user-agent"] ?? "");
    setEditReferer(detail.referer ?? taskOpts?.["referer"] ?? "");
    setHydratedGid(detail.gid);
  }, [detail, taskOpts, hydratedGid]);

  const filename = detail
    ? extractFilename(detail.outPath || detail.out || detail.uris?.[0], detail.gid)
    : gid;
  const pct =
    detail && detail.totalLength > 0
      ? Math.min(100, (detail.completedLength / detail.totalLength) * 100)
      : 0;

  const isEditable = detail
    ? ["paused", "waiting", "error", "removed"].includes(detail.status)
    : false;
  const canResume = isEditable;
  const categoryColor = detail?.category
    ? categories.find((c) => c.name === detail.category)?.color
    : undefined;

  const handleSaveTaskOptions = () => {
    if (!gid) return;
    changeTaskOption.mutate({
      gid,
      options: {
        "max-download-limit": speedLimit.trim() || "0",
      },
    });
  };

  const handleSaveEdit = async (andResume = false) => {
    if (!gid || !isEditable) return;
    const uris = editUris
      .split(/\r?\n/)
      .map((u) => u.trim())
      .filter(Boolean);
    if (uris.length === 0) {
      toast.error("At least one valid URI is required");
      return;
    }

    const splitNum = editSplit.trim() ? Number.parseInt(editSplit.trim(), 10) : undefined;
    const maxConnNum = editMaxConn.trim()
      ? Number.parseInt(editMaxConn.trim(), 10)
      : undefined;

    try {
      await editTask.mutateAsync({
        gid,
        edit: {
          uris,
          category: editCategory.trim(),
          ...(splitNum && splitNum > 0 ? { split: splitNum } : {}),
          ...(maxConnNum && maxConnNum > 0 ? { maxConnectionPerServer: maxConnNum } : {}),
          ...(editMinSplit.trim() ? { minSplitSize: editMinSplit.trim() } : {}),
          maxDownloadLimit: speedLimit.trim() || "0",
          lowestSpeedLimit: editLowestSpeed.trim() || "0",
          userAgent: editUserAgent.trim(),
          referer: editReferer.trim(),
        },
      });
      if (andResume) {
        await unpause.mutateAsync(gid);
      }
    } catch {
      // toast handled by mutation
    }
  };

  const handleBack = () => {
    if (window.history.length > 1) {
      router.history.back();
    } else {
      void navigate({ to: "/" });
    }
  };

  const handleRemove = () => {
    if (!detail) return;
    uiActions.openDeleteModal({
      gid: detail.gid,
      filename,
      status: detail.status,
      path:
        detail.outPath ||
        (detail.dir && detail.out ? `${detail.dir}/${detail.out}` : undefined),
      fileMissing: detail.fileMissing,
      onDeleted: () => {
        void navigate({ to: "/" });
      },
    });
  };

  const tabs: { id: DetailTab; label: string }[] = [
    { id: "segments", label: "Segments & Mirrors" },
    { id: "files", label: "Files & Checksum" },
    { id: "http", label: "HTTP & Headers" },
    { id: "options", label: isEditable ? "Edit & Options" : "Options" },
  ];

  return (
    <div className="space-y-5">
      {/* Top Breadcrumb + Title + Actions */}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 space-y-1.5">
          <Button
            size="sm"
            variant="ghost"
            onPress={handleBack}
            className="-ml-2 text-xs text-[var(--muted)]"
          >
            <ArrowLeft className="h-3.5 w-3.5" />
            Back
          </Button>
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="truncate text-lg font-semibold text-[var(--foreground)]">
              {filename}
            </h1>
            {detail && (
              <Chip
                size="sm"
                variant="soft"
                color={
                  detail.status === "active"
                    ? "accent"
                    : detail.status === "complete"
                      ? "success"
                      : detail.status === "error"
                        ? "danger"
                        : "default"
                }
                className="capitalize"
              >
                {detail.status}
              </Chip>
            )}
            {detail?.category && (
              <span className="inline-flex items-center gap-1.5 rounded-full border border-[var(--border)] bg-[var(--surface-secondary)] px-2.5 py-0.5 text-xs font-medium text-[var(--foreground)]">
                <span
                  className="h-2 w-2 rounded-full"
                  style={{ backgroundColor: categoryColor || "var(--accent)" }}
                />
                {detail.category}
              </span>
            )}
          </div>
          <p className="font-mono text-xs text-[var(--muted)]">GID {gid}</p>
        </div>

        {detail && (
          <div className="flex flex-wrap items-center gap-2">
            {detail.status === "active" && (
              <Button
                size="sm"
                variant="secondary"
                onPress={() => pause.mutate(detail.gid)}
              >
                <Pause className="h-3.5 w-3.5" />
                Pause
              </Button>
            )}
            {isEditable && (
              <Button
                size="sm"
                variant="secondary"
                onPress={() => setActiveTab("options")}
              >
                <Pencil className="h-3.5 w-3.5" />
                Edit
              </Button>
            )}
            {canResume && (
              <Button
                size="sm"
                variant="primary"
                onPress={() => unpause.mutate(detail.gid)}
              >
                {detail.status === "error" || detail.status === "removed" ? (
                  <>
                    <RotateCcw className="h-3.5 w-3.5" />
                    Retry
                  </>
                ) : (
                  <>
                    <Play className="h-3.5 w-3.5" />
                    Resume
                  </>
                )}
              </Button>
            )}
            <Button
              size="sm"
              variant="danger-soft"
              onPress={handleRemove}
            >
              <Trash2 className="h-3.5 w-3.5" />
              Delete
            </Button>
          </div>
        )}
      </div>

      {isLoading && (
        <div className="gdl-card flex items-center justify-center py-20">
          <Spinner size="md" />
        </div>
      )}

      {isError && (
        <div className="rounded-xl border border-[var(--danger)]/40 bg-[var(--danger)]/10 p-4 text-sm text-[var(--danger)]">
          Unable to load transfer details for GID {gid}.
        </div>
      )}

      {detail && (
        <>
          {/* Quick KPI Row */}
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
            <div className="gdl-card p-4">
              <div className="text-[11px] uppercase tracking-wider text-[var(--muted)]">
                Progress
              </div>
              <div className="mt-1 font-mono text-xl font-semibold tabular-nums">
                {pct.toFixed(1)}%
              </div>
              <div className="mt-0.5 font-mono text-[11px] text-[var(--muted)] tabular-nums">
                {formatBytes(detail.completedLength)} /{" "}
                {detail.totalLength > 0 ? formatBytes(detail.totalLength) : "Unknown"}
              </div>
            </div>
            <div className="gdl-card p-4">
              <div className="text-[11px] uppercase tracking-wider text-[var(--muted)]">
                Speed
              </div>
              <div className="mt-1 font-mono text-xl font-semibold text-[var(--accent)] tabular-nums">
                {formatSpeed(detail.downloadSpeed)}
              </div>
              <div className="mt-0.5 font-mono text-[11px] text-[var(--muted)]">
                Live transfer rate
              </div>
            </div>
            <div className="gdl-card p-4">
              <div className="text-[11px] uppercase tracking-wider text-[var(--muted)]">
                ETA
              </div>
              <div className="mt-1 font-mono text-xl font-semibold tabular-nums">
                {detail.status === "active"
                  ? formatEta(
                      Math.max(0, detail.totalLength - detail.completedLength),
                      detail.downloadSpeed,
                    )
                  : "—"}
              </div>
              <div className="mt-0.5 font-mono text-[11px] text-[var(--muted)]">
                Estimated remaining
              </div>
            </div>
            <div className="gdl-card p-4">
              <div className="text-[11px] uppercase tracking-wider text-[var(--muted)]">
                Sockets / Split
              </div>
              <div className="mt-1 font-mono text-xl font-semibold tabular-nums">
                {detail.connections} / {detail.split}
              </div>
              <div className="mt-0.5 font-mono text-[11px] text-[var(--muted)]">
                -x {detail.maxConnPerServer} · -s {detail.split}
              </div>
            </div>
          </div>

          {/* Error banner if failed */}
          {detail.errorMessage && (
            <div className="rounded-xl border border-[var(--danger)]/40 bg-[var(--danger)]/10 p-3.5 text-xs text-[var(--danger)]">
              <div className="font-semibold">Transfer Error</div>
              <div className="mt-1 font-mono break-all">{detail.errorMessage}</div>
            </div>
          )}

          {/* Warning banner if file was moved or deleted from disk */}
          {detail.fileMissing && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[var(--warning)]/40 bg-[var(--warning)]/10 p-3.5 text-xs text-[var(--warning)]">
              <div className="flex items-start gap-2.5">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                <div>
                  <div className="font-semibold">File missing on disk</div>
                  <div className="mt-0.5 text-[var(--foreground)]/80">
                    {detail.status === "complete"
                      ? "The downloaded file was moved or deleted outside gdl. You can re-download it or delete this history entry."
                      : "The partial file was deleted outside gdl. Resuming will restart the transfer from byte 0."}
                  </div>
                </div>
              </div>
              {detail.status === "complete" && detail.uris && detail.uris.length > 0 && (
                <Button
                  size="sm"
                  variant="secondary"
                  isPending={addUri.isPending}
                  onPress={() =>
                    addUri.mutate({
                      uris: detail.uris,
                      options: {
                        ...(detail.dir ? { dir: detail.dir } : {}),
                        ...(detail.out ? { out: detail.out } : {}),
                        ...(detail.category ? { category: detail.category } : {}),
                      },
                    })
                  }
                >
                  <RotateCcw className="h-3.5 w-3.5" />
                  Re-download
                </Button>
              )}
            </div>
          )}

          {/* 4-Tab Bar */}
          <Tabs
            className="gdl-tabs"
            selectedKey={activeTab}
            onSelectionChange={(key) => setActiveTab(String(key) as DetailTab)}
          >
            <Tabs.ListContainer>
              <Tabs.List aria-label="Download detail sections">
                {tabs.map((tab) => (
                  <Tabs.Tab key={tab.id} id={tab.id} className="text-xs">
                    {tab.label}
                    <Tabs.Indicator />
                  </Tabs.Tab>
                ))}
              </Tabs.List>
            </Tabs.ListContainer>
          </Tabs>

          {/* TAB 1: Segments & Mirrors */}
          {activeTab === "segments" && (
            <div className="grid grid-cols-1 gap-5 xl:grid-cols-[1.2fr_1fr]">
              <section className="space-y-2.5">
                <div className="flex items-center justify-between">
                  <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--muted)]">
                    Work-Stealing Segment Map ({detail.segments?.length ?? 0} blocks)
                  </h2>
                  <span className="font-mono text-xs text-[var(--muted)] tabular-nums">
                    {formatBytes(detail.completedLength)} /{" "}
                    {detail.totalLength > 0 ? formatBytes(detail.totalLength) : "Unknown"}
                  </span>
                </div>
                <div className="gdl-card p-4">
                  <SegmentHeatmap segments={detail.segments} />
                </div>
              </section>

              <section className="space-y-2.5">
                <div className="flex items-center gap-2">
                  <Server className="h-3.5 w-3.5 text-[var(--muted)]" />
                  <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--muted)]">
                    Adaptive Mirrors ({detail.mirrors?.length ?? 0})
                  </h2>
                </div>
                <div className="gdl-card overflow-x-auto">
                  <table className="w-full text-left text-xs">
                    <thead className="border-b border-[var(--border)] bg-[var(--surface-secondary)] text-[var(--muted)]">
                      <tr>
                        <th className="px-3 py-2.5 font-medium">Mirror Host</th>
                        <th className="px-3 py-2.5 text-right font-medium">Conns</th>
                        <th className="px-3 py-2.5 text-right font-medium">EWMA</th>
                        <th className="px-3 py-2.5 text-right font-medium">State</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-[var(--separator)] font-mono tabular-nums">
                      {(detail.mirrors ?? []).map((m, idx) => {
                        const uri = m.URI ?? m.uri ?? "";
                        const activeConns = m.ActiveConns ?? m.activeConns ?? 0;
                        const ewma = m.EWMA ?? m.ewma ?? 0;
                        const failures = m.Failures ?? m.failures ?? 0;
                        const cooldown = m.Cooldown ?? m.cooldown ?? false;
                        return (
                          <tr
                            key={`${uri}-${idx}`}
                            className="hover:bg-[var(--surface-secondary)]/50"
                          >
                            <td className="max-w-[220px] truncate px-3 py-2.5 text-[var(--foreground)]">
                              {extractHost(uri)}
                            </td>
                            <td className="px-3 py-2.5 text-right">{activeConns}</td>
                            <td className="px-3 py-2.5 text-right text-[var(--accent)]">
                              {formatSpeed(ewma)}
                            </td>
                            <td className="px-3 py-2.5 text-right">
                              {cooldown ? (
                                <span className="text-[var(--warning)]">Hedged Out</span>
                              ) : failures > 0 ? (
                                <span className="text-[var(--danger)]">{failures} err</span>
                              ) : (
                                <span className="text-[var(--success)]">
                                  {idx === 0 ? "Primary" : "Active"}
                                </span>
                              )}
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              </section>
            </div>
          )}

          {/* TAB 2: Files & Checksum */}
          {activeTab === "files" && (
            <section className="space-y-3">
              <div className="flex items-center gap-2">
                <FileCheck2 className="h-4 w-4 text-[var(--accent)]" />
                <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--muted)]">
                  Storage, .gdl Checkpoint & Integrity
                </h2>
              </div>
              <div className="gdl-card divide-y divide-[var(--separator)] text-xs">
                <div className="flex items-center justify-between gap-3 px-4 py-3">
                  <span className="inline-flex items-center gap-1.5 text-[var(--muted)]">
                    <FolderOpen className="h-3.5 w-3.5" />
                    Directory
                  </span>
                  <span className="truncate font-mono text-[var(--foreground)]">
                    {detail.dir || "."}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3 px-4 py-3">
                  <span className="text-[var(--muted)]">Output Path</span>
                  <span className="truncate font-mono text-[var(--foreground)]">
                    {detail.outPath || `${detail.dir || "."}/${detail.out || filename}`}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3 px-4 py-3">
                  <span className="text-[var(--muted)]">Transferred / Total</span>
                  <span className="font-mono tabular-nums text-[var(--foreground)]">
                    {formatBytes(detail.completedLength)} /{" "}
                    {detail.totalLength > 0 ? formatBytes(detail.totalLength) : "Unknown"}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3 px-4 py-3">
                  <span className="inline-flex items-center gap-1.5 text-[var(--muted)]">
                    <ShieldCheck className="h-3.5 w-3.5" />
                    .gdl Bitfield State
                  </span>
                  <span className="inline-flex items-center gap-1 font-mono text-[var(--foreground)]">
                    {detail.resumed ? (
                      <>
                        <CheckCircle2 className="h-3.5 w-3.5 text-[var(--success)]" />
                        Resumed from .gdl state
                      </>
                    ) : (
                      "Fresh transfer"
                    )}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3 px-4 py-3">
                  <span className="text-[var(--muted)]">Checksum</span>
                  <span className="truncate font-mono text-[var(--foreground)]">
                    {detail.checksum || "None configured"}
                  </span>
                </div>
              </div>
            </section>
          )}

          {/* TAB 3: HTTP & Headers */}
          {activeTab === "http" && (
            <section className="space-y-3">
              <div className="flex items-center gap-2">
                <Globe className="h-4 w-4 text-[var(--accent)]" />
                <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--muted)]">
                  Source URIs & Connection Limits
                </h2>
              </div>
              <div className="space-y-2">
                {(detail.uris ?? []).map((u, idx) => (
                  <div
                    key={`${u}-${idx}`}
                    className="flex items-center justify-between gap-2 rounded-xl border border-[var(--border)] bg-[var(--surface)] px-4 py-2.5"
                  >
                    <span className="truncate font-mono text-xs text-[var(--foreground)]">
                      {u}
                    </span>
                    <Button
                      isIconOnly
                      size="sm"
                      variant="ghost"
                      aria-label="Copy URI"
                      onPress={() => {
                        void navigator.clipboard.writeText(u);
                        toast.success("Copied URL");
                      }}
                    >
                      <Copy className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                ))}
              </div>
              <div className="gdl-card divide-y divide-[var(--separator)] text-xs">
                <div className="flex items-center justify-between px-4 py-3">
                  <span className="text-[var(--muted)]">Max Connections / Server (-x)</span>
                  <span className="font-mono tabular-nums">{detail.maxConnPerServer}</span>
                </div>
                <div className="flex items-center justify-between px-4 py-3">
                  <span className="text-[var(--muted)]">Parallel Segments (-s)</span>
                  <span className="font-mono tabular-nums">{detail.split}</span>
                </div>
                {taskOpts?.["min-split-size"] && (
                  <div className="flex items-center justify-between px-4 py-3">
                    <span className="text-[var(--muted)]">Min Split Size (-k)</span>
                    <span className="font-mono tabular-nums">{taskOpts["min-split-size"]}</span>
                  </div>
                )}
                {taskOpts?.["max-download-limit"] && taskOpts["max-download-limit"] !== "0" && (
                  <div className="flex items-center justify-between px-4 py-3">
                    <span className="text-[var(--muted)]">Max Download Limit</span>
                    <span className="font-mono tabular-nums">{taskOpts["max-download-limit"]}</span>
                  </div>
                )}
                {taskOpts?.["lowest-speed-limit"] && taskOpts["lowest-speed-limit"] !== "0" && (
                  <div className="flex items-center justify-between px-4 py-3">
                    <span className="text-[var(--muted)]">Lowest Speed Limit</span>
                    <span className="font-mono tabular-nums">{taskOpts["lowest-speed-limit"]}</span>
                  </div>
                )}
                {taskOpts?.["user-agent"] && (
                  <div className="flex items-center justify-between gap-3 px-4 py-3">
                    <span className="shrink-0 text-[var(--muted)]">User-Agent</span>
                    <span className="truncate font-mono text-[var(--foreground)]">
                      {taskOpts["user-agent"]}
                    </span>
                  </div>
                )}
                {taskOpts?.["referer"] && (
                  <div className="flex items-center justify-between gap-3 px-4 py-3">
                    <span className="shrink-0 text-[var(--muted)]">Referer</span>
                    <span className="truncate font-mono text-[var(--foreground)]">
                      {taskOpts["referer"]}
                    </span>
                  </div>
                )}
              </div>
            </section>
          )}

          {/* TAB 4: Per-Job Options */}
          {activeTab === "options" && (
            <section className="space-y-4">
              <div className="flex items-center gap-2">
                <Sliders className="h-4 w-4 text-[var(--accent)]" />
                <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--muted)]">
                  {isEditable
                    ? "Edit Download Parameters (Output Filename Locked)"
                    : "Per-Transfer Options (aria2.changeOption)"}
                </h2>
              </div>

              {isEditable ? (
                <div className="gdl-card space-y-4 p-5">
                  <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                    <TextField
                      fullWidth
                      variant="secondary"
                      value={detail.out || filename}
                      isDisabled
                      className="sm:col-span-2"
                    >
                      <Label
                        htmlFor="edit-out-locked"
                        className="inline-flex items-center gap-1.5 text-xs font-medium text-[var(--muted)]"
                      >
                        <Lock className="h-3 w-3" />
                        Output Filename (read-only)
                      </Label>
                      <Input
                        id="edit-out-locked"
                        className="font-mono text-xs opacity-75"
                      />
                    </TextField>

                    <div className="space-y-1.5 sm:col-span-2">
                      <Label
                        htmlFor="edit-uris"
                        className="text-xs font-medium text-[var(--foreground)]"
                      >
                        Source URIs / Mirrors (one per line)
                      </Label>
                      <TextArea
                        id="edit-uris"
                        fullWidth
                        variant="secondary"
                        rows={3}
                        value={editUris}
                        onChange={(e) => setEditUris(e.target.value)}
                        placeholder="https://example.org/file.iso"
                        className="resize-y font-mono text-xs leading-relaxed"
                      />
                    </div>

                    <Select
                      fullWidth
                      variant="secondary"
                      value={editCategory || "__none__"}
                      onChange={(val) =>
                        setEditCategory(
                          val == null || String(val) === "__none__" ? "" : String(val),
                        )
                      }
                      className="sm:col-span-2"
                    >
                      <div className="flex items-center justify-between">
                        <Label className="text-xs font-medium text-[var(--muted)]">
                          Category
                        </Label>
                        {categories.length === 0 && (
                          <Link
                            to="/settings/$section"
                            params={{ section: "categories" }}
                            className="text-[11px] font-medium text-[var(--accent)] hover:underline"
                          >
                            Create categories
                          </Link>
                        )}
                      </div>
                      <Select.Trigger className="text-xs">
                        <Select.Value />
                        <Select.Indicator />
                      </Select.Trigger>
                      <Select.Popover>
                        <ListBox>
                          <ListBox.Item
                            id="__none__"
                            textValue="None (uncategorized)"
                            className="text-xs"
                          >
                            None (uncategorized)
                            <ListBox.ItemIndicator />
                          </ListBox.Item>
                          {categories.map((cat) => (
                            <ListBox.Item
                              key={cat.name}
                              id={cat.name}
                              textValue={cat.name}
                              className="text-xs"
                            >
                              <span className="inline-flex items-center gap-2">
                                {cat.color && (
                                  <span
                                    className="h-2.5 w-2.5 shrink-0 rounded-full"
                                    style={{ backgroundColor: cat.color }}
                                  />
                                )}
                                <span>{cat.name}</span>
                              </span>
                              <ListBox.ItemIndicator />
                            </ListBox.Item>
                          ))}
                        </ListBox>
                      </Select.Popover>
                    </Select>

                    <TextField
                      fullWidth
                      variant="secondary"
                      value={editSplit}
                      onChange={setEditSplit}
                    >
                      <Label htmlFor="edit-split" className="text-xs font-medium text-[var(--muted)]">
                        Parallel Segments (-s)
                      </Label>
                      <Input
                        id="edit-split"
                        type="number"
                        min={1}
                        className="font-mono text-xs tabular-nums"
                      />
                    </TextField>

                    <TextField
                      fullWidth
                      variant="secondary"
                      value={editMaxConn}
                      onChange={setEditMaxConn}
                    >
                      <Label htmlFor="edit-max-conn" className="text-xs font-medium text-[var(--muted)]">
                        Max Connections / Server (-x)
                      </Label>
                      <Input
                        id="edit-max-conn"
                        type="number"
                        min={1}
                        className="font-mono text-xs tabular-nums"
                      />
                    </TextField>

                    <TextField
                      fullWidth
                      variant="secondary"
                      value={editMinSplit}
                      onChange={setEditMinSplit}
                    >
                      <Label htmlFor="edit-min-split" className="text-xs font-medium text-[var(--muted)]">
                        Min Split Size (-k)
                      </Label>
                      <Input
                        id="edit-min-split"
                        placeholder="1M"
                        className="font-mono text-xs"
                      />
                    </TextField>

                    <TextField
                      fullWidth
                      variant="secondary"
                      value={speedLimit}
                      onChange={setSpeedLimit}
                    >
                      <Label htmlFor="detail-speed-limit" className="text-xs font-medium text-[var(--muted)]">
                        Max Download Limit (0 = unlimited)
                      </Label>
                      <Input
                        id="detail-speed-limit"
                        placeholder="0"
                        className="font-mono text-xs"
                      />
                    </TextField>

                    <TextField
                      fullWidth
                      variant="secondary"
                      value={editLowestSpeed}
                      onChange={setEditLowestSpeed}
                    >
                      <Label htmlFor="edit-lowest-speed" className="text-xs font-medium text-[var(--muted)]">
                        Lowest Speed Limit
                      </Label>
                      <Input
                        id="edit-lowest-speed"
                        placeholder="0"
                        className="font-mono text-xs"
                      />
                    </TextField>

                    <TextField
                      fullWidth
                      variant="secondary"
                      value={editUserAgent}
                      onChange={setEditUserAgent}
                    >
                      <Label htmlFor="edit-user-agent" className="text-xs font-medium text-[var(--muted)]">
                        User-Agent
                      </Label>
                      <Input
                        id="edit-user-agent"
                        placeholder="gdl/1.0"
                        className="font-mono text-xs"
                      />
                    </TextField>

                    <TextField
                      fullWidth
                      variant="secondary"
                      value={editReferer}
                      onChange={setEditReferer}
                      className="sm:col-span-2"
                    >
                      <Label htmlFor="edit-referer" className="text-xs font-medium text-[var(--muted)]">
                        Referer
                      </Label>
                      <Input
                        id="edit-referer"
                        placeholder="https://example.org/"
                        className="font-mono text-xs"
                      />
                    </TextField>
                  </div>

                  <div className="flex flex-wrap items-center justify-end gap-2 border-t border-[var(--border)] pt-4">
                    <Button
                      size="sm"
                      variant="secondary"
                      isPending={editTask.isPending}
                      onPress={() => void handleSaveEdit(false)}
                    >
                      <Save className="h-3.5 w-3.5" />
                      Save Changes
                    </Button>
                    <Button
                      size="sm"
                      variant="primary"
                      isPending={editTask.isPending || unpause.isPending}
                      onPress={() => void handleSaveEdit(true)}
                    >
                      <Play className="h-3.5 w-3.5" />
                      Save &amp; Resume
                    </Button>
                  </div>
                </div>
              ) : (
                <>
                  <div className="rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/60 px-4 py-3 text-xs text-[var(--muted)]">
                    {detail.status === "active"
                      ? "Pause this download to edit source URIs, category, split, and HTTP parameters. Live speed cap can still be adjusted below."
                      : "Completed downloads cannot be edited."}
                  </div>

                  {detail.status === "active" && (
                    <div className="gdl-card space-y-3 p-4">
                      <TextField
                        fullWidth
                        variant="secondary"
                        value={speedLimit}
                        onChange={setSpeedLimit}
                      >
                        <Label htmlFor="detail-speed-limit" className="text-xs font-medium">
                          Max Download Limit (e.g. 20M, 500K, 0 = unlimited)
                        </Label>
                        <Input
                          id="detail-speed-limit"
                          placeholder="0"
                          className="font-mono text-xs"
                        />
                      </TextField>
                      <div className="flex justify-end">
                        <Button
                          size="sm"
                          variant="primary"
                          isPending={changeTaskOption.isPending}
                          onPress={handleSaveTaskOptions}
                        >
                          <Save className="h-3.5 w-3.5" />
                          Apply Option
                        </Button>
                      </div>
                    </div>
                  )}
                </>
              )}

              {taskOpts && Object.keys(taskOpts).length > 0 && (
                <div className="gdl-card divide-y divide-[var(--separator)] text-xs">
                  {Object.entries(taskOpts).map(([k, v]) => (
                    <div key={k} className="flex items-center justify-between gap-3 px-4 py-2.5">
                      <span className="font-mono text-[var(--muted)]">{k}</span>
                      <span className="truncate font-mono text-[var(--foreground)]">{v}</span>
                    </div>
                  ))}
                </div>
              )}
            </section>
          )}
        </>
      )}
    </div>
  );
}

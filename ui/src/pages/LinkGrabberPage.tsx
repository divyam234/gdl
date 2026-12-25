import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useStore } from "@tanstack/react-store";
import { Button, Checkbox, Chip, Input, TextArea } from "@heroui/react";
import {
  CheckCircle2,
  Download,
  FileUp,
  Link2,
  Play,
  Trash2,
  XCircle,
} from "lucide-react";
import { toast } from "sonner";
import { gdlRpc, type GrabbedItem } from "../lib/rpc";
import { formatBytes } from "../lib/format";
import { uiStore } from "../store/uiStore";

export function LinkGrabberPage() {
  const rpcUrl = useStore(uiStore, (s) => s.rpcUrl);
  const rpcSecret = useStore(uiStore, (s) => s.rpcSecret);
  const cfg = { url: rpcUrl, secret: rpcSecret };
  const qc = useQueryClient();

  const [rawText, setRawText] = useState("");
  const [pkgName, setPkgName] = useState("");
  const [excludeExts, setExcludeExts] = useState("");
  const fileInputRef = useRef<HTMLInputElement>(null);

  const { data: items = [] } = useQuery({
    queryKey: ["gdl", "linkgrabber", rpcUrl],
    queryFn: ({ signal }) => gdlRpc.listGrabbed(cfg, signal),
    refetchInterval: 3000,
  });

  const invalidate = () => {
    void qc.invalidateQueries({ queryKey: ["gdl", "linkgrabber"] });
    void qc.invalidateQueries({ queryKey: ["gdl", "active"] });
    void qc.invalidateQueries({ queryKey: ["gdl", "waiting"] });
  };

  const grabMut = useMutation({
    mutationFn: () =>
      gdlRpc.grabLinks(cfg, {
        text: rawText,
        packageName: pkgName.trim() || undefined,
        excludeExtensions: excludeExts
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean),
      }),
    onSuccess: (res) => {
      toast.success(`Staged ${res.added.length} link(s)`);
      setRawText("");
      invalidate();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const importMut = useMutation({
    mutationFn: (payload: { dataBase64: string; format: string }) =>
      gdlRpc.importContainer(cfg, payload),
    onSuccess: (res) => {
      toast.success(`Imported ${res.added.length} link(s) from .${res.format}`);
      invalidate();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const updateMut = useMutation({
    mutationFn: ({ id, patch }: { id: string; patch: Partial<GrabbedItem> }) =>
      gdlRpc.updateGrabbed(cfg, id, patch),
    onSuccess: () => invalidate(),
  });

  const confirmMut = useMutation({
    mutationFn: (paused: boolean) => gdlRpc.confirmGrabbed(cfg, { paused }),
    onSuccess: (res) => {
      toast.success(`Queued ${res.count} download(s)`);
      invalidate();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const clearMut = useMutation({
    mutationFn: () => gdlRpc.clearGrabbed(cfg),
    onSuccess: () => {
      toast.info("LinkGrabber cleared");
      invalidate();
    },
  });

  const handleContainerFile = async (file: File) => {
    const buf = await file.arrayBuffer();
    const bytes = new Uint8Array(buf);
    let bin = "";
    for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
    const ext = file.name.split(".").pop()?.toLowerCase() ?? "";
    importMut.mutate({ dataBase64: btoa(bin), format: ext });
  };

  const selectedCount = items.filter((i) => i.selected).length;
  const totalSelectedSize = items
    .filter((i) => i.selected)
    .reduce((acc, i) => acc + (i.size > 0 ? i.size : 0), 0);

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-bold tracking-tight flex items-center gap-2">
            <Link2 className="size-5 text-[var(--accent)]" />
            LinkGrabber
          </h1>
          <p className="text-xs text-[var(--muted)]">
            Stage URLs, verify online status &amp; sizes, import .dlc / .ccf / .rsdf containers, and apply Packagizer rules before queuing.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <input
            ref={fileInputRef}
            type="file"
            accept=".dlc,.ccf,.rsdf,.txt"
            className="hidden"
            onChange={(e) => {
              const f = e.target.files?.[0];
              if (f) void handleContainerFile(f);
              e.target.value = "";
            }}
          />
          <Button
            size="sm"
            variant="secondary"
            onPress={() => fileInputRef.current?.click()}
            isDisabled={importMut.isPending}
          >
            <FileUp className="size-3.5" />
            Import Container
          </Button>
          {items.length > 0 && (
            <Button
              size="sm"
              variant="ghost"
              onPress={() => clearMut.mutate()}
              isDisabled={clearMut.isPending}
            >
              <Trash2 className="size-3.5" />
              Clear
            </Button>
          )}
        </div>
      </div>

      {/* Paste / Probe box */}
      <div className="gdl-card space-y-3 p-4">
        <TextArea
          rows={3}
          value={rawText}
          onChange={(e) => setRawText(e.target.value)}
          placeholder="Paste one or more URLs, text containing links, or raw pastebin links..."
          className="w-full font-mono text-xs"
        />
        <div className="flex flex-wrap items-center gap-2">
          <Input
            value={pkgName}
            onChange={(e) => setPkgName(e.target.value)}
            placeholder="Optional package name"
            className="max-w-xs text-xs"
          />
          <Input
            value={excludeExts}
            onChange={(e) => setExcludeExts(e.target.value)}
            placeholder="Exclude extensions (e.g. tmp, nfo)"
            className="max-w-xs text-xs"
          />
          <Button
            size="sm"
            variant="primary"
            className="ml-auto"
            isDisabled={!rawText.trim() || grabMut.isPending}
            onPress={() => grabMut.mutate()}
          >
            <Download className="size-3.5" />
            {grabMut.isPending ? "Probing..." : "Analyze & Stage Links"}
          </Button>
        </div>
      </div>

      {/* Staged items */}
      <div className="gdl-card overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border)] px-4 py-3">
          <div className="flex items-center gap-2 text-xs">
            <span className="font-semibold">
              Staged ({items.length})
            </span>
            {selectedCount > 0 && (
              <Chip size="sm" variant="soft" color="accent">
                {selectedCount} selected · {formatBytes(totalSelectedSize)}
              </Chip>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button
              size="sm"
              variant="secondary"
              isDisabled={selectedCount === 0 || confirmMut.isPending}
              onPress={() => confirmMut.mutate(true)}
            >
              Add Paused
            </Button>
            <Button
              size="sm"
              variant="primary"
              isDisabled={selectedCount === 0 || confirmMut.isPending}
              onPress={() => confirmMut.mutate(false)}
            >
              <Play className="size-3.5" />
              Start {selectedCount} Download{selectedCount === 1 ? "" : "s"}
            </Button>
          </div>
        </div>

        {items.length === 0 ? (
          <div className="p-8 text-center text-xs text-[var(--muted)]">
            No links staged yet. Paste URLs above, import a .dlc/.ccf/.rsdf container, or send links via Click&apos;n&apos;Load.
          </div>
        ) : (
          <div className="divide-y divide-[var(--border)]">
            {items.map((item) => (
              <div
                key={item.id}
                className="flex flex-wrap items-center gap-3 px-4 py-2.5 text-xs hover:bg-[var(--surface-secondary)]/50"
              >
                <Checkbox
                  isSelected={item.selected}
                  aria-label={`Select ${item.filename}`}
                  onChange={(selected) =>
                    updateMut.mutate({
                      id: item.id,
                      patch: { selected },
                    })
                  }
                >
                  <Checkbox.Control>
                    <Checkbox.Indicator />
                  </Checkbox.Control>
                </Checkbox>
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    {item.online === "online" ? (
                      <CheckCircle2 className="size-3.5 shrink-0 text-[var(--success)]" />
                    ) : item.online === "offline" ? (
                      <XCircle className="size-3.5 shrink-0 text-[var(--danger)]" />
                    ) : (
                      <span className="size-2 shrink-0 rounded-full bg-[var(--muted)]" />
                    )}
                    <span className="truncate font-medium">{item.filename}</span>
                    {item.packageName && (
                      <Chip size="sm" variant="soft">
                        {item.packageName}
                      </Chip>
                    )}
                    {item.category && (
                      <Chip size="sm" variant="soft" color="accent">
                        {item.category}
                      </Chip>
                    )}
                  </div>
                  <div className="truncate font-mono text-[11px] text-[var(--muted)]">
                    {item.finalUrl || item.url}
                  </div>
                </div>
                <div className="shrink-0 font-mono text-[11px] text-[var(--muted)]">
                  {item.size > 0 ? formatBytes(item.size) : "—"}
                </div>
                <Button
                  size="sm"
                  isIconOnly
                  variant="ghost"
                  onPress={() =>
                    gdlRpc.removeGrabbed(cfg, [item.id]).then(invalidate)
                  }
                >
                  <Trash2 className="size-3.5" />
                </Button>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

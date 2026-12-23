import { useEffect, useRef, useState, type DragEvent } from "react";
import { Link } from "@tanstack/react-router";
import {
  Button,
  Disclosure,
  Input,
  Label,
  ListBox,
  Select,
  Switch,
  Tabs,
  TextArea,
  TextField,
} from "@heroui/react";
import {
  Download,
  FileUp,
  Layers,
  Link2,
  Magnet,
  Pause,
  Tag,
  X,
} from "lucide-react";
import { toast } from "sonner";
import {
  useCategories,
  useDownloadMutations,
  useGlobalOptions,
} from "../hooks/useGdl";
import { uiActions } from "../store/uiStore";

interface AddDownloadModalProps {
  open: boolean;
}

type ComposerMode = "urls" | "mirrors" | "file";

export function AddDownloadModal({ open }: AddDownloadModalProps) {
  const { data: globalOpts } = useGlobalOptions();
  const { data: categories = [] } = useCategories();
  const { addUri, addMetalink, addTorrent, pause } = useDownloadMutations();

  const [mode, setMode] = useState<ComposerMode>("urls");
  const [urisText, setUrisText] = useState("");
  const [pendingTorrent, setPendingTorrent] = useState<{
    name: string;
    size: number;
    base64: string;
  } | null>(null);
  const [dir, setDir] = useState("");
  const [out, setOut] = useState("");
  const [category, setCategory] = useState("");
  const [maxConn, setMaxConn] = useState("16");
  const [split, setSplit] = useState("16");
  const [checksum, setChecksum] = useState("");
  const [maxSpeed, setMaxSpeed] = useState("");
  const [maxUpload, setMaxUpload] = useState("");
  const [selectFile, setSelectFile] = useState("");
  const [seedRatio, setSeedRatio] = useState("");
  const [btSequential, setBtSequential] = useState(false);
  const [headers, setHeaders] = useState("");
  const [proxy, setProxy] = useState("");
  const [allocation, setAllocation] = useState("falloc");
  const [continueDl, setContinueDl] = useState(true);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [dragActive, setDragActive] = useState(false);

  const fileInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (globalOpts) {
      if (globalOpts["max-connection-per-server"]) {
        setMaxConn(globalOpts["max-connection-per-server"]);
      }
      if (globalOpts["split"]) {
        setSplit(globalOpts["split"]);
      }
      if (globalOpts["dir"] && !dir) {
        setDir(globalOpts["dir"]);
      }
      if (globalOpts["file-allocation"]) {
        setAllocation(globalOpts["file-allocation"]);
      }
      if (globalOpts["continue"] !== undefined) {
        setContinueDl(globalOpts["continue"] === "true");
      }
    }
  }, [globalOpts]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") uiActions.setAddModalOpen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open]);

  if (!open) return null;

  const isTorrentInput =
    Boolean(pendingTorrent) ||
    urisText
      .split(/\r?\n/)
      .some((l) => {
        const s = l.trim().toLowerCase();
        return s.startsWith("magnet:") || s.endsWith(".torrent");
      });

  const buildOptions = (): Record<string, string> => {
    const opts: Record<string, string> = {};
    if (dir.trim()) opts["dir"] = dir.trim();
    if (out.trim()) opts["out"] = out.trim();
    if (category.trim()) opts["category"] = category.trim();
    if (maxConn.trim()) opts["max-connection-per-server"] = maxConn.trim();
    if (split.trim()) opts["split"] = split.trim();
    if (checksum.trim()) opts["checksum"] = checksum.trim();
    if (maxSpeed.trim()) opts["max-download-limit"] = maxSpeed.trim();
    if (maxUpload.trim()) opts["max-upload-limit"] = maxUpload.trim();
    if (selectFile.trim()) opts["select-file"] = selectFile.trim();
    if (seedRatio.trim()) opts["seed-ratio"] = seedRatio.trim();
    if (btSequential) opts["bt-sequential"] = "true";
    if (proxy.trim()) opts["all-proxy"] = proxy.trim();
    if (headers.trim()) opts["header"] = headers.trim();
    if (allocation.trim()) opts["file-allocation"] = allocation.trim();
    opts["continue"] = continueDl ? "true" : "false";
    return opts;
  };

  const handleSubmit = async (startPaused = false) => {
    const opts = buildOptions();
    if (startPaused) {
      opts["pause"] = "true";
    }

    if (pendingTorrent) {
      try {
        const gid = await addTorrent.mutateAsync({
          base64: pendingTorrent.base64,
          options: opts,
        });
        if (startPaused) {
          await pause.mutateAsync(gid).catch(() => {});
        }
        setPendingTorrent(null);
        setOut("");
        setSelectFile("");
        setCategory("");
        uiActions.setAddModalOpen(false);
      } catch {
        // toast handled by mutation
      }
      return;
    }

    const lines = urisText
      .split(/\r?\n/)
      .map((l) => l.trim())
      .filter((l) => l && !l.startsWith("#"));

    if (lines.length === 0) {
      toast.error("Paste an HTTP/HTTPS URL, magnet link, or drop a .torrent file");
      return;
    }

    try {
      if (mode === "mirrors" || lines.length === 1) {
        const gid = await addUri.mutateAsync({ uris: lines, options: opts });
        if (startPaused) {
          await pause.mutateAsync(gid).catch(() => {});
        }
      } else {
        for (const line of lines) {
          const mirrors = line.split(/\t+/).map((s) => s.trim()).filter(Boolean);
          const gid = await addUri.mutateAsync({ uris: mirrors, options: opts });
          if (startPaused) {
            await pause.mutateAsync(gid).catch(() => {});
          }
        }
      }
      setUrisText("");
      setOut("");
      setChecksum("");
      setSelectFile("");
      setCategory("");
      uiActions.setAddModalOpen(false);
    } catch {
      // toast handled by mutation
    }
  };

  const readFileAsBase64 = async (file: File): Promise<string> => {
    const buf = await file.arrayBuffer();
    const bytes = new Uint8Array(buf);
    let binary = "";
    const chunk = 0x8000;
    for (let i = 0; i < bytes.length; i += chunk) {
      binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
    }
    return btoa(binary);
  };

  const handleFileUpload = async (file: File | undefined) => {
    if (!file) return;
    const lower = file.name.toLowerCase();
    if (lower.endsWith(".torrent")) {
      const b64 = await readFileAsBase64(file);
      setPendingTorrent({ name: file.name, size: file.size, base64: b64 });
      setMode("file");
      toast.success(`Loaded torrent: ${file.name}`);
      return;
    }
    if (lower.endsWith(".metalink") || lower.endsWith(".meta4")) {
      const b64 = await readFileAsBase64(file);
      await addMetalink.mutateAsync({ base64: b64, options: buildOptions() });
      uiActions.setAddModalOpen(false);
      return;
    }
    const text = await file.text();
    setUrisText((prev) => (prev.trim() ? `${prev.trim()}\n${text.trim()}` : text.trim()));
    setMode("urls");
    toast.success(`Loaded URLs from ${file.name}`);
  };

  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setDragActive(false);
    const file = e.dataTransfer.files?.[0];
    if (file) {
      void handleFileUpload(file);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-[2px]">
      <div
        className="w-full max-w-2xl overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--overlay)] shadow-2xl"
        role="dialog"
        aria-modal="true"
        aria-label="Add Download"
      >
        {/* Header with 3 Wireframe Modes */}
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--border)] px-6 py-4">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-[var(--accent)]/15 text-[var(--accent)]">
              <Download className="h-4 w-4" />
            </div>
            <div>
              <h2 className="text-base font-semibold text-[var(--foreground)]">
                Add Download
              </h2>
              <p className="text-xs text-[var(--muted)]">
                HTTP/HTTPS, mirrors, magnet links &amp; .torrent files
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            <Tabs
              className="gdl-tabs"
              selectedKey={mode}
              onSelectionChange={(key) => setMode(String(key) as ComposerMode)}
            >
              <Tabs.ListContainer>
                <Tabs.List aria-label="Composer mode">
                  <Tabs.Tab id="urls" className="text-xs">
                    URLs
                    <Tabs.Indicator />
                  </Tabs.Tab>
                  <Tabs.Tab id="mirrors" className="text-xs">
                    Mirrors
                    <Tabs.Indicator />
                  </Tabs.Tab>
                  <Tabs.Tab id="file" className="text-xs">
                    Torrent / File
                    <Tabs.Indicator />
                  </Tabs.Tab>
                </Tabs.List>
              </Tabs.ListContainer>
            </Tabs>

            <Button
              isIconOnly
              size="sm"
              variant="ghost"
              aria-label="Close modal"
              onPress={() => uiActions.setAddModalOpen(false)}
            >
              <X className="h-4 w-4" />
            </Button>
          </div>
        </div>

        <div className="max-h-[74vh] space-y-4 overflow-y-auto px-6 py-5">
          {/* File Dropzone mode or URI Textarea */}
          {mode === "file" ? (
            <div
              onDragOver={(e) => {
                e.preventDefault();
                setDragActive(true);
              }}
              onDragLeave={() => setDragActive(false)}
              onDrop={handleDrop}
              onClick={() => fileInputRef.current?.click()}
              role="button"
              tabIndex={0}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") {
                  e.preventDefault();
                  fileInputRef.current?.click();
                }
              }}
              className={`flex cursor-pointer flex-col items-center justify-center gap-2 rounded-xl border-2 border-dashed px-6 py-10 text-center transition-colors ${
                dragActive
                  ? "border-[var(--accent)] bg-[var(--accent)]/10"
                  : "border-[var(--border)] bg-[var(--surface-secondary)]/50 hover:border-[var(--accent)]/60"
              }`}
            >
              {pendingTorrent ? (
                <>
                  <Magnet className="h-7 w-7 text-[var(--accent)]" />
                  <div className="text-sm font-semibold text-[var(--foreground)]">
                    {pendingTorrent.name}
                  </div>
                  <div className="font-mono text-xs text-[var(--muted)]">
                    {(pendingTorrent.size / 1024).toFixed(1)} KiB · Ready to start
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    onPress={() => setPendingTorrent(null)}
                  >
                    <X className="h-3.5 w-3.5" />
                    Choose another file
                  </Button>
                </>
              ) : (
                <>
                  <FileUp className="h-7 w-7 text-[var(--accent)]" />
                  <div className="text-sm font-medium text-[var(--foreground)]">
                    Drop a .torrent, .metalink, .meta4, or aria2c -i URL list here
                  </div>
                  <div className="text-xs text-[var(--muted)]">
                    Or click to browse from your filesystem
                  </div>
                </>
              )}
            </div>
          ) : (
            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <Label
                  htmlFor="gdl-uris"
                  className="inline-flex items-center gap-1.5 text-xs font-medium text-[var(--foreground)]"
                >
                  {mode === "mirrors" ? (
                    <Layers className="h-3.5 w-3.5 text-[var(--accent)]" />
                  ) : (
                    <Link2 className="h-3.5 w-3.5 text-[var(--accent)]" />
                  )}
                  {mode === "mirrors"
                    ? "Mirror URIs for a single file (one mirror per line)"
                    : "Download URIs (one per line, or tab-separated mirrors)"}
                </Label>

                <Button
                  size="sm"
                  variant="secondary"
                  onPress={() => fileInputRef.current?.click()}
                >
                  <FileUp className="h-3.5 w-3.5 text-[var(--accent)]" />
                  Load file
                </Button>
              </div>

              <TextArea
                id="gdl-uris"
                fullWidth
                variant="secondary"
                rows={4}
                value={urisText}
                onChange={(e) => setUrisText(e.target.value)}
                placeholder={
                  mode === "mirrors"
                    ? "https://mirror1.example.org/ubuntu-24.04.iso\nhttps://mirror2.example.org/ubuntu-24.04.iso"
                    : "https://example.org/file1.iso\nmagnet:?xt=urn:btih:..."
                }
                className="resize-y font-mono text-xs leading-relaxed"
                autoFocus
              />
            </div>
          )}

          <input
            ref={fileInputRef}
            type="file"
            accept=".torrent,.metalink,.meta4,.txt,.list"
            className="hidden"
            onChange={(e) => {
              void handleFileUpload(e.target.files?.[0]);
              e.target.value = "";
            }}
          />

          {/* Core engine options */}
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <TextField fullWidth variant="secondary" value={dir} onChange={setDir}>
              <Label htmlFor="gdl-dir" className="text-xs font-medium text-[var(--muted)]">
                Output Directory (<code className="font-mono">-d</code>)
              </Label>
              <Input
                id="gdl-dir"
                placeholder="Default engine directory"
                className="font-mono text-xs"
              />
            </TextField>

            <TextField fullWidth variant="secondary" value={out} onChange={setOut}>
              <Label htmlFor="gdl-out" className="text-xs font-medium text-[var(--muted)]">
                Filename Override (<code className="font-mono">-o</code>)
              </Label>
              <Input
                id="gdl-out"
                placeholder="Auto-detect from URL / headers"
                className="font-mono text-xs"
              />
            </TextField>

            {categories.length > 0 ? (
              <Select
                fullWidth
                variant="secondary"
                value={category || "__none__"}
                onChange={(val) => {
                  const next = val == null || String(val) === "__none__" ? "" : String(val);
                  const prevCat = categories.find((c) => c.name === category);
                  const nextCat = categories.find((c) => c.name === next);
                  setCategory(next);
                  if (
                    nextCat?.dir &&
                    (!dir.trim() ||
                      dir.trim() === globalOpts?.["dir"] ||
                      (prevCat?.dir && dir.trim() === prevCat.dir))
                  ) {
                    setDir(nextCat.dir);
                  }
                }}
                className="sm:col-span-2"
              >
                <Label className="text-xs font-medium text-[var(--muted)]">
                  Category
                </Label>
                <Select.Trigger className="text-xs">
                  <Select.Value />
                  <Select.Indicator />
                </Select.Trigger>
                <Select.Popover>
                  <ListBox>
                    <ListBox.Item id="__none__" textValue="Auto (by file extension)" className="text-xs">
                      Auto (by file extension)
                      <ListBox.ItemIndicator />
                    </ListBox.Item>
                    {categories.map((cat) => (
                      <ListBox.Item key={cat.name} id={cat.name} textValue={cat.name} className="text-xs">
                        <span className="inline-flex items-center gap-2">
                          {cat.color && (
                            <span
                              className="h-2.5 w-2.5 shrink-0 rounded-full"
                              style={{ backgroundColor: cat.color }}
                            />
                          )}
                          <span>{cat.name}</span>
                          {cat.dir && (
                            <span className="font-mono text-[11px] text-[var(--muted)]">
                              ({cat.dir})
                            </span>
                          )}
                        </span>
                        <ListBox.ItemIndicator />
                      </ListBox.Item>
                    ))}
                  </ListBox>
                </Select.Popover>
              </Select>
            ) : (
              <div className="flex items-center justify-between rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/40 px-3.5 py-2 text-xs sm:col-span-2">
                <span className="inline-flex items-center gap-1.5 text-[var(--muted)]">
                  <Tag className="h-3.5 w-3.5" />
                  No categories configured
                </span>
                <Link
                  to="/settings/$section"
                  params={{ section: "categories" }}
                  onClick={() => uiActions.setAddModalOpen(false)}
                  className="font-medium text-[var(--accent)] hover:underline"
                >
                  Create in Settings
                </Link>
              </div>
            )}

            <TextField fullWidth variant="secondary" value={maxConn} onChange={setMaxConn}>
              <Label htmlFor="gdl-max-conn" className="text-xs font-medium text-[var(--muted)]">
                Connections / Server (<code className="font-mono">-x</code>, unrestricted)
              </Label>
              <Input
                id="gdl-max-conn"
                type="number"
                min={1}
                className="font-mono text-xs tabular-nums"
              />
            </TextField>

            <TextField fullWidth variant="secondary" value={split} onChange={setSplit}>
              <Label htmlFor="gdl-split" className="text-xs font-medium text-[var(--muted)]">
                Segments (<code className="font-mono">-s</code>)
              </Label>
              <Input
                id="gdl-split"
                type="number"
                min={1}
                className="font-mono text-xs tabular-nums"
              />
            </TextField>

            <TextField
              fullWidth
              variant="secondary"
              value={checksum}
              onChange={setChecksum}
              className="sm:col-span-2"
            >
              <Label htmlFor="gdl-checksum" className="text-xs font-medium text-[var(--muted)]">
                Checksum (<code className="font-mono">--checksum</code>, optional)
              </Label>
              <Input
                id="gdl-checksum"
                placeholder="sha-256=e3b0c44298fc1c14..."
                className="font-mono text-xs"
              />
            </TextField>
          </div>

          {isTorrentInput && (
            <div className="rounded-xl border border-[var(--accent)]/30 bg-[var(--accent)]/5 p-3.5 space-y-3">
              <div className="flex items-center gap-2 text-xs font-semibold text-[var(--foreground)]">
                <Magnet className="h-3.5 w-3.5 text-[var(--accent)]" />
                BitTorrent Options
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <TextField fullWidth variant="secondary" value={selectFile} onChange={setSelectFile}>
                  <Label className="text-xs font-medium text-[var(--muted)]">
                    Select Files (<code className="font-mono">--select-file</code>)
                  </Label>
                  <Input placeholder="e.g. 1,3-5 (all)" className="font-mono text-xs" />
                </TextField>
                <TextField fullWidth variant="secondary" value={seedRatio} onChange={setSeedRatio}>
                  <Label className="text-xs font-medium text-[var(--muted)]">
                    Seed Ratio (<code className="font-mono">--seed-ratio</code>)
                  </Label>
                  <Input placeholder="1.0 (0 = no seed)" className="font-mono text-xs" />
                </TextField>
                <TextField fullWidth variant="secondary" value={maxUpload} onChange={setMaxUpload}>
                  <Label className="text-xs font-medium text-[var(--muted)]">
                    Upload Limit
                  </Label>
                  <Input placeholder="0 (unlimited)" className="font-mono text-xs" />
                </TextField>
              </div>
              <div className="flex items-center justify-between">
                <span className="text-xs text-[var(--foreground)]">
                  Sequential piece download (<code className="font-mono">--bt-sequential</code>)
                </span>
                <Switch
                  isSelected={btSequential}
                  onChange={setBtSequential}
                  aria-label="Sequential download"
                />
              </div>
            </div>
          )}

          {/* Collapsible Advanced Options */}
          <Disclosure
            isExpanded={showAdvanced}
            onExpandedChange={setShowAdvanced}
            className="rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/40"
          >
            <Disclosure.Heading>
              <Disclosure.Trigger className="flex w-full items-center justify-between px-4 py-2.5 text-xs font-medium text-[var(--foreground)]">
                <span>Advanced: Headers, Proxy, Speed Limit, Resume (-c), Allocation</span>
                <Disclosure.Indicator />
              </Disclosure.Trigger>
            </Disclosure.Heading>

            <Disclosure.Content>
              <Disclosure.Body className="grid grid-cols-1 gap-3 border-t border-[var(--border)] p-4 sm:grid-cols-2">
                <TextField fullWidth variant="secondary" value={maxSpeed} onChange={setMaxSpeed}>
                  <Label className="text-xs font-medium text-[var(--muted)]">
                    Speed Limit (e.g. <code className="font-mono">50M</code>)
                  </Label>
                  <Input placeholder="0 (unlimited)" className="font-mono text-xs" />
                </TextField>

                <Select
                  fullWidth
                  variant="secondary"
                  value={allocation}
                  onChange={(val) => {
                    if (val != null) setAllocation(String(val));
                  }}
                >
                  <Label className="text-xs font-medium text-[var(--muted)]">
                    File Allocation
                  </Label>
                  <Select.Trigger className="font-mono text-xs">
                    <Select.Value />
                    <Select.Indicator />
                  </Select.Trigger>
                  <Select.Popover>
                    <ListBox>
                      <ListBox.Item id="falloc" textValue="falloc (fast sparse)" className="font-mono text-xs">
                        falloc (fast sparse)
                        <ListBox.ItemIndicator />
                      </ListBox.Item>
                      <ListBox.Item id="none" textValue="none" className="font-mono text-xs">
                        none
                        <ListBox.ItemIndicator />
                      </ListBox.Item>
                      <ListBox.Item id="prealloc" textValue="prealloc" className="font-mono text-xs">
                        prealloc
                        <ListBox.ItemIndicator />
                      </ListBox.Item>
                      <ListBox.Item id="trunc" textValue="trunc" className="font-mono text-xs">
                        trunc
                        <ListBox.ItemIndicator />
                      </ListBox.Item>
                    </ListBox>
                  </Select.Popover>
                </Select>

                <TextField fullWidth variant="secondary" value={proxy} onChange={setProxy}>
                  <Label className="text-xs font-medium text-[var(--muted)]">Proxy URL</Label>
                  <Input placeholder="http://127.0.0.1:8080" className="font-mono text-xs" />
                </TextField>

                <TextField fullWidth variant="secondary" value={headers} onChange={setHeaders}>
                  <Label className="text-xs font-medium text-[var(--muted)]">Custom Header</Label>
                  <Input placeholder="Authorization: Bearer ..." className="font-mono text-xs" />
                </TextField>

                <div className="flex items-center justify-between sm:col-span-2">
                  <span className="text-xs text-[var(--foreground)]">
                    Resume existing partial file (<code className="font-mono">-c</code>)
                  </span>
                  <Switch
                    isSelected={continueDl}
                    onChange={setContinueDl}
                    aria-label="Resume partial file"
                  />
                </div>
              </Disclosure.Body>
            </Disclosure.Content>
          </Disclosure>
        </div>

        {/* Footer CTAs: Cancel, Add Paused, Start Download */}
        <div className="flex flex-wrap items-center justify-end gap-2.5 border-t border-[var(--border)] bg-[var(--surface)] px-6 py-3.5">
          <Button
            size="sm"
            variant="ghost"
            onPress={() => uiActions.setAddModalOpen(false)}
          >
            Cancel
          </Button>
          <Button
            size="sm"
            variant="secondary"
            isPending={addUri.isPending || addMetalink.isPending || addTorrent.isPending}
            onPress={() => void handleSubmit(true)}
          >
            <Pause className="h-3.5 w-3.5" />
            Add Paused
          </Button>
          <Button
            size="sm"
            variant="primary"
            isPending={addUri.isPending || addMetalink.isPending || addTorrent.isPending}
            onPress={() => void handleSubmit(false)}
          >
            <Download className="h-3.5 w-3.5" />
            Start Download
          </Button>
        </div>
      </div>
    </div>
  );
}

import { useEffect, useRef, useState, type DragEvent } from "react";
import { Link } from "@tanstack/react-router";
import {
  Button,
  Checkbox,
  Disclosure,
  Input,
  Label,
  ListBox,
  Select,
  Spinner,
  Switch,
  Tabs,
  TextArea,
  TextField,
} from "@heroui/react";
import {
  Download,
  FileUp,
  Film,
  FolderTree,
  Info,
  Layers,
  Link2,
  ListVideo,
  Lock,
  Magnet,
  Pause,
  RefreshCw,
  Tag,
  X,
} from "lucide-react";
import { toast } from "sonner";
import {
  useCategories,
  useDownloadMutations,
  useGlobalOptions,
  useMediaStatus,
} from "../hooks/useGdl";
import { uiActions } from "../store/uiStore";
import { formatBytes } from "../lib/format";
import type { MediaInfo, PlaylistInfo, TorrentInspectResult } from "../lib/rpc";
import { buildSelectFileSpec, TorrentFileTree } from "./TorrentFileTree";

interface AddDownloadModalProps {
  open: boolean;
}

type ComposerMode = "urls" | "mirrors" | "file";

export function AddDownloadModal({ open }: AddDownloadModalProps) {
  const { data: globalOpts } = useGlobalOptions();
  const { data: categories = [] } = useCategories();
  const { data: mediaStatus } = useMediaStatus();
  const { addUri, addMetalink, addTorrent, inspectTorrent, inspectMedia, inspectPlaylist, addMedia, addPlaylist } = useDownloadMutations();

  const [mode, setMode] = useState<ComposerMode>("urls");
  const [urisText, setUrisText] = useState("");
  const [pendingTorrent, setPendingTorrent] = useState<{
    name: string;
    size: number;
    base64: string;
  } | null>(null);
  const [inspectedTorrent, setInspectedTorrent] = useState<TorrentInspectResult | null>(null);
  const [inspectedSource, setInspectedSource] = useState<string | null>(null);
  const [selectedFileIndices, setSelectedFileIndices] = useState<Set<number>>(() => new Set());
  const [inspectError, setInspectError] = useState<string | null>(null);
  const [inspectedMedia, setInspectedMedia] = useState<MediaInfo | null>(null);
  const [inspectedMediaUrl, setInspectedMediaUrl] = useState<string | null>(null);
  const [selectedFormatId, setSelectedFormatId] = useState<string>("");
  const [mediaInspectError, setMediaInspectError] = useState<string | null>(null);
  const [selectedSubLangs, setSelectedSubLangs] = useState<Set<string>>(() => new Set());
  const [downloadThumbnail, setDownloadThumbnail] = useState(false);
  const [inspectedPlaylist, setInspectedPlaylist] = useState<PlaylistInfo | null>(null);
  const [inspectedPlaylistUrl, setInspectedPlaylistUrl] = useState<string | null>(null);
  const [selectedPlaylistIndices, setSelectedPlaylistIndices] = useState<Set<number>>(() => new Set());
  const [playlistCreateSubdir, setPlaylistCreateSubdir] = useState(true);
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

  const parsedLines = urisText
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter((l) => l && !l.startsWith("#"));

  const singleTorrentUrl =
    !pendingTorrent &&
    parsedLines.length === 1 &&
    /^https?:\/\/.+\.torrent(\?.*)?$/i.test(parsedLines[0])
      ? parsedLines[0]
      : null;

  const isMagnetInput =
    !pendingTorrent &&
    parsedLines.some((l) => l.toLowerCase().startsWith("magnet:"));

  const isTorrentInput =
    Boolean(pendingTorrent) ||
    isMagnetInput ||
    parsedLines.some((l) => l.toLowerCase().endsWith(".torrent"));

  const activeInspection =
    inspectedTorrent &&
    ((pendingTorrent && inspectedSource === pendingTorrent.base64) ||
      (singleTorrentUrl && inspectedSource === singleTorrentUrl))
      ? inspectedTorrent
      : null;

  const singleHttpUrl =
    !pendingTorrent &&
    parsedLines.length === 1 &&
    !singleTorrentUrl &&
    /^https?:\/\//i.test(parsedLines[0])
      ? parsedLines[0]
      : null;

  const activeMedia =
    inspectedMedia && singleHttpUrl && inspectedMediaUrl === singleHttpUrl
      ? inspectedMedia
      : null;

  const selectedMediaFormat =
    activeMedia?.formats.find((f) => f.id === selectedFormatId) ??
    activeMedia?.formats[0] ??
    null;

  const activePlaylist =
    inspectedPlaylist && singleHttpUrl && inspectedPlaylistUrl === singleHttpUrl
      ? inspectedPlaylist
      : null;

  const runPlaylistInspect = async (targetUrl: string) => {
    setMediaInspectError(null);
    try {
      const pl = await inspectPlaylist.mutateAsync({ url: targetUrl });
      setInspectedPlaylist(pl);
      setInspectedPlaylistUrl(targetUrl);
      setInspectedMedia(null);
      setInspectedMediaUrl(null);
      setSelectedPlaylistIndices(new Set(pl.entries.map((e) => e.index)));
    } catch (err) {
      setInspectedPlaylist(null);
      setInspectedPlaylistUrl(null);
      setSelectedPlaylistIndices(new Set());
      setMediaInspectError(err instanceof Error ? err.message : "Failed to inspect playlist");
    }
  };

  const runMediaInspect = async (targetUrl: string) => {
    setMediaInspectError(null);
    try {
      const info = await inspectMedia.mutateAsync({ url: targetUrl });
      setInspectedMedia(info);
      setInspectedMediaUrl(targetUrl);
      setSelectedFormatId(info.formats[0]?.id ?? "");
      if (!out.trim() && info.filenameBase) {
        setOut(info.filenameBase);
      }
    } catch (err) {
      setInspectedMedia(null);
      setInspectedMediaUrl(null);
      setSelectedFormatId("");
      setMediaInspectError(err instanceof Error ? err.message : "Failed to inspect media");
    }
  };

  const runInspect = async (source: string) => {
    setInspectError(null);
    try {
      const meta = await inspectTorrent.mutateAsync(source);
      setInspectedTorrent(meta);
      setInspectedSource(source);
      setSelectedFileIndices(new Set(meta.files.map((f) => f.index)));
      setSelectFile("");
    } catch (err) {
      setInspectedTorrent(null);
      setInspectedSource(null);
      setSelectedFileIndices(new Set());
      setInspectError(err instanceof Error ? err.message : "Failed to inspect torrent");
    }
  };

  const clearPendingTorrent = () => {
    setPendingTorrent(null);
    setInspectedTorrent(null);
    setInspectedSource(null);
    setSelectedFileIndices(new Set());
    setInspectError(null);
  };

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
    if (activeInspection && activeInspection.files.length > 0) {
      if (selectedFileIndices.size > 0 && selectedFileIndices.size < activeInspection.files.length) {
        opts["select-file"] = buildSelectFileSpec(selectedFileIndices);
      }
    } else if (selectFile.trim()) {
      opts["select-file"] = selectFile.trim();
    }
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
    if (activeInspection && activeInspection.files.length > 0 && selectedFileIndices.size === 0) {
      toast.error("Select at least one file from the torrent before starting");
      return;
    }

    if (pendingTorrent) {
      try {
        await addTorrent.mutateAsync({
          base64: pendingTorrent.base64,
          options: opts,
        });
        clearPendingTorrent();
        setOut("");
        setSelectFile("");
        setCategory("");
        uiActions.setAddModalOpen(false);
      } catch {
        // toast handled by mutation
      }
      return;
    }

    if (activePlaylist) {
      const chosen = activePlaylist.entries.filter((e) => selectedPlaylistIndices.has(e.index));
      if (chosen.length === 0) {
        toast.error("Select at least one playlist item before starting");
        return;
      }
      try {
        await addPlaylist.mutateAsync({
          playlistTitle: activePlaylist.title,
          entries: chosen.map((e) => ({ url: e.url, title: e.title })),
          dir: dir.trim() || undefined,
          createSubdir: playlistCreateSubdir,
          category: category.trim() || undefined,
          downloadThumbnail,
          paused: startPaused,
        });
        setUrisText("");
        setOut("");
        setCategory("");
        setInspectedPlaylist(null);
        setInspectedPlaylistUrl(null);
        setSelectedPlaylistIndices(new Set());
        uiActions.setAddModalOpen(false);
      } catch {
        // toast handled by mutation
      }
      return;
    }

    if (activeMedia && selectedMediaFormat) {
      try {
        const chosenSubs = (activeMedia.subtitles ?? []).filter((s) =>
          selectedSubLangs.has(s.lang),
        );
        await addMedia.mutateAsync({
          url: activeMedia.webpageUrl,
          title: activeMedia.title,
          filename: out.trim() || activeMedia.filenameBase,
          dir: dir.trim() || undefined,
          category: category.trim() || undefined,
          formatId: selectedMediaFormat.id,
          format: selectedMediaFormat,
          subtitles: chosenSubs.length > 0 ? chosenSubs : undefined,
          downloadThumbnail,
          thumbnailUrl: activeMedia.thumbnail,
          paused: startPaused,
        });
        setUrisText("");
        setOut("");
        setCategory("");
        setInspectedMedia(null);
        setInspectedMediaUrl(null);
        setSelectedFormatId("");
        setSelectedSubLangs(new Set());
        setDownloadThumbnail(false);
        setMediaInspectError(null);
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
        await addUri.mutateAsync({ uris: lines, options: opts });
      } else {
        for (const line of lines) {
          const mirrors = line.split(/\t+/).map((s) => s.trim()).filter(Boolean);
          await addUri.mutateAsync({ uris: mirrors, options: opts });
        }
      }
      setUrisText("");
      setOut("");
      setChecksum("");
      setSelectFile("");
      setCategory("");
      setInspectedTorrent(null);
      setInspectedSource(null);
      setSelectedFileIndices(new Set());
      setInspectError(null);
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
      void runInspect(b64);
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
        className={`w-full ${activeInspection ? "max-w-3xl" : "max-w-2xl"} overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--overlay)] shadow-2xl transition-[max-width] duration-200`}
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
            pendingTorrent ? (
              <div className="space-y-3">
                {/* Compact loaded torrent header bar */}
                <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[var(--accent)]/35 bg-[var(--accent)]/6 px-4 py-3">
                  <div className="flex min-w-0 items-center gap-3">
                    <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[var(--accent)]/15 text-[var(--accent)]">
                      <FolderTree className="h-4 w-4" />
                    </div>
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="truncate text-sm font-semibold text-[var(--foreground)]">
                          {activeInspection?.name || pendingTorrent.name}
                        </span>
                        {activeInspection?.private && (
                          <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-[var(--warning)]/15 px-2 py-0.5 text-[10px] font-medium text-[var(--warning)]">
                            <Lock className="h-2.5 w-2.5" />
                            Private
                          </span>
                        )}
                      </div>
                      <div className="mt-0.5 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 font-mono text-[11px] text-[var(--muted)]">
                        {activeInspection ? (
                          <>
                            <span>{formatBytes(activeInspection.totalLength)}</span>
                            <span>·</span>
                            <span>
                              {activeInspection.files.length} file
                              {activeInspection.files.length === 1 ? "" : "s"}
                            </span>
                            <span>·</span>
                            <span>
                              {activeInspection.numPieces.toLocaleString()} ×{" "}
                              {formatBytes(activeInspection.pieceLength)}
                            </span>
                            <span>·</span>
                            <span title={activeInspection.infoHash}>
                              {activeInspection.infoHash.slice(0, 10)}…
                            </span>
                          </>
                        ) : (
                          <span>
                            {(pendingTorrent.size / 1024).toFixed(1)} KiB .torrent metadata
                          </span>
                        )}
                      </div>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <Button
                      size="sm"
                      variant="secondary"
                      onPress={() => fileInputRef.current?.click()}
                    >
                      <FileUp className="h-3.5 w-3.5" />
                      Replace
                    </Button>
                    <Button
                      isIconOnly
                      size="sm"
                      variant="ghost"
                      aria-label="Clear torrent file"
                      onPress={clearPendingTorrent}
                    >
                      <X className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                </div>

                {/* Inspection loading, error, or interactive React Aria Tree */}
                {inspectTorrent.isPending ? (
                  <div className="flex items-center justify-center gap-2.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] py-10 text-xs text-[var(--muted)]">
                    <Spinner size="sm" />
                    <span>Parsing torrent file hierarchy…</span>
                  </div>
                ) : inspectError ? (
                  <div className="flex items-center justify-between gap-3 rounded-xl border border-[var(--danger)]/40 bg-[var(--danger)]/10 px-4 py-3 text-xs text-[var(--danger)]">
                    <span className="truncate">{inspectError}</span>
                    <Button
                      size="sm"
                      variant="ghost"
                      onPress={() => void runInspect(pendingTorrent.base64)}
                    >
                      <RefreshCw className="h-3.5 w-3.5" />
                      Retry
                    </Button>
                  </div>
                ) : activeInspection && activeInspection.files.length > 0 ? (
                  <TorrentFileTree
                    files={activeInspection.files}
                    selectedIndices={selectedFileIndices}
                    onSelectionChange={setSelectedFileIndices}
                    mode="prestart"
                    maxHeightClass="max-h-[300px]"
                    ariaLabel={`Files in ${activeInspection.name}`}
                  />
                ) : null}
              </div>
            ) : (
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
                <FileUp className="h-7 w-7 text-[var(--accent)]" />
                <div className="text-sm font-medium text-[var(--foreground)]">
                  Drop a .torrent, .metalink, .meta4, or aria2c -i URL list here
                </div>
                <div className="text-xs text-[var(--muted)]">
                  .torrent files automatically open the interactive file tree before starting
                </div>
              </div>
            )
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

                <div className="flex items-center gap-1.5">
                  {singleTorrentUrl && (
                    <Button
                      size="sm"
                      variant="secondary"
                      isPending={inspectTorrent.isPending}
                      onPress={() => void runInspect(singleTorrentUrl)}
                    >
                      <FolderTree className="h-3.5 w-3.5 text-[var(--accent)]" />
                      {activeInspection ? "Re-inspect Files" : "Inspect Files"}
                    </Button>
                  )}
                  {mediaStatus?.enabled && mediaStatus.ytdlpFound && singleHttpUrl && (
                    <Button
                      size="sm"
                      variant="secondary"
                      isPending={inspectMedia.isPending}
                      onPress={() => void runMediaInspect(singleHttpUrl)}
                    >
                      <Film className="h-3.5 w-3.5 text-[var(--accent)]" />
                      {activeMedia ? "Re-inspect Media" : "Inspect Media"}
                    </Button>
                  )}
                  {mediaStatus?.enabled && mediaStatus.ytdlpFound && singleHttpUrl && (
                    <Button
                      size="sm"
                      variant="secondary"
                      isPending={inspectPlaylist.isPending}
                      onPress={() => void runPlaylistInspect(singleHttpUrl)}
                    >
                      <ListVideo className="h-3.5 w-3.5 text-[var(--accent)]" />
                      Playlist
                    </Button>
                  )}
                  <Button
                    size="sm"
                    variant="secondary"
                    onPress={() => fileInputRef.current?.click()}
                  >
                    <FileUp className="h-3.5 w-3.5 text-[var(--accent)]" />
                    Load file
                  </Button>
                </div>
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
              {singleTorrentUrl && activeInspection && activeInspection.files.length > 0 && (
                <div className="space-y-2 pt-1">
                  <div className="flex items-center justify-between gap-2 text-xs">
                    <span className="inline-flex items-center gap-1.5 font-semibold text-[var(--foreground)]">
                      <FolderTree className="h-3.5 w-3.5 text-[var(--accent)]" />
                      {activeInspection.name}
                    </span>
                    <Button
                      size="sm"
                      variant="ghost"
                      onPress={() => {
                        setInspectedTorrent(null);
                        setInspectedSource(null);
                        setSelectedFileIndices(new Set());
                      }}
                      className="h-6 min-w-0 px-2 text-[11px] text-[var(--muted)]"
                    >
                      Hide tree
                    </Button>
                  </div>
                  <TorrentFileTree
                    files={activeInspection.files}
                    selectedIndices={selectedFileIndices}
                    onSelectionChange={setSelectedFileIndices}
                    mode="prestart"
                    maxHeightClass="max-h-[280px]"
                    ariaLabel={`Files in ${activeInspection.name}`}
                  />
                </div>
              )}
              {mediaInspectError && (
                <div className="rounded-xl border border-[var(--danger)]/40 bg-[var(--danger)]/10 px-3.5 py-2.5 text-xs text-[var(--danger)]">
                  {mediaInspectError}
                </div>
              )}
              {activeMedia && (
                <div className="space-y-3 rounded-xl border border-[var(--accent)]/35 bg-[var(--accent)]/6 p-3.5">
                  <div className="flex items-start gap-3">
                    {activeMedia.thumbnail && (
                      <img
                        src={activeMedia.thumbnail}
                        alt=""
                        className="h-14 w-24 shrink-0 rounded-lg border border-[var(--border)] object-cover"
                      />
                    )}
                    <div className="min-w-0 flex-1">
                      <div className="line-clamp-2 text-xs font-semibold text-[var(--foreground)]">
                        {activeMedia.title}
                      </div>
                      <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px] text-[var(--muted)]">
                        {activeMedia.uploader && <span>{activeMedia.uploader}</span>}
                        {activeMedia.extractorKey && (
                          <span className="rounded bg-[var(--surface)] px-1.5 py-0.5 font-mono text-[10px]">
                            {activeMedia.extractorKey}
                          </span>
                        )}
                        {activeMedia.duration ? (
                          <span className="font-mono">
                            {Math.floor(activeMedia.duration / 60)}:
                            {String(Math.floor(activeMedia.duration % 60)).padStart(2, "0")}
                          </span>
                        ) : null}
                      </div>
                    </div>
                    <Button
                      size="sm"
                      variant="ghost"
                      onPress={() => {
                        setInspectedMedia(null);
                        setInspectedMediaUrl(null);
                        setSelectedFormatId("");
                      }}
                      className="h-6 min-w-0 px-2 text-[11px] text-[var(--muted)]"
                    >
                      Clear
                    </Button>
                  </div>

                  {activeMedia.formats.length > 0 ? (
                    <div className="space-y-1.5">
                      <Label
                        htmlFor="gdl-media-format"
                        className="text-[11px] font-medium text-[var(--muted)]"
                      >
                        Format (all video options include audio)
                      </Label>
                      <Select
                        fullWidth
                        variant="secondary"
                        aria-label="Media format"
                        value={selectedMediaFormat?.id ?? ""}
                        onChange={(val) => {
                          if (val != null) setSelectedFormatId(String(val));
                        }}
                      >
                        <Select.Trigger id="gdl-media-format" className="font-mono text-xs">
                          <Select.Value />
                          <Select.Indicator />
                        </Select.Trigger>
                        <Select.Popover>
                          <ListBox>
                            {activeMedia.formats.map((f) => (
                              <ListBox.Item
                                key={f.id}
                                id={f.id}
                                textValue={f.label}
                                className="font-mono text-xs"
                              >
                                {f.label}
                                <ListBox.ItemIndicator />
                              </ListBox.Item>
                            ))}
                          </ListBox>
                        </Select.Popover>
                      </Select>
                      {selectedMediaFormat?.needsMerge && (
                        <div className="text-[10px] text-[var(--muted)]">
                          Downloads video &amp; audio via gdl and auto-merges into{" "}
                          <code className="font-mono">.{selectedMediaFormat.ext}</code> (
                          {selectedMediaFormat.remuxEngine || "pure-go"})
                        </div>
                      )}
                    </div>
                  ) : (
                    <div className="text-xs text-[var(--warning)]">
                      No direct downloadable formats with audio were found for this URL.
                    </div>
                  )}
                  {activeMedia.subtitles && activeMedia.subtitles.length > 0 && (
                    <div className="space-y-1.5 border-t border-[var(--border)]/60 pt-2.5">
                      <div className="text-[11px] font-medium text-[var(--muted)]">
                        Sidecar Subtitles ({selectedSubLangs.size} selected)
                      </div>
                      <div className="flex max-h-20 flex-wrap gap-1.5 overflow-y-auto">
                        {activeMedia.subtitles.slice(0, 24).map((sub) => {
                          const checked = selectedSubLangs.has(sub.lang);
                          return (
                            <Button
                              key={`${sub.lang}-${sub.ext}`}
                              size="sm"
                              variant={checked ? "primary" : "outline"}
                              onPress={() =>
                                setSelectedSubLangs((prev) => {
                                  const next = new Set(prev);
                                  if (next.has(sub.lang)) next.delete(sub.lang);
                                  else next.add(sub.lang);
                                  return next;
                                })
                              }
                              className="h-6 min-w-0 px-2 font-mono text-[10px]"
                            >
                              {sub.lang}.{sub.ext}{sub.autoGenerated ? " (auto)" : ""}
                            </Button>
                          );
                        })}
                      </div>
                    </div>
                  )}
                  {activeMedia.thumbnail && (
                    <Checkbox
                      isSelected={downloadThumbnail}
                      onChange={setDownloadThumbnail}
                      className="text-[11px] text-[var(--muted)]"
                    >
                      <Checkbox.Control>
                        <Checkbox.Indicator />
                      </Checkbox.Control>
                      <Checkbox.Content>
                        <Label className="text-[11px] text-[var(--muted)]">
                          Save cover thumbnail alongside media file
                        </Label>
                      </Checkbox.Content>
                    </Checkbox>
                  )}
                </div>
              )}
              {activePlaylist && (
                <div className="space-y-2.5 rounded-xl border border-[var(--accent)]/35 bg-[var(--accent)]/6 p-3.5">
                  <div className="flex items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="truncate text-xs font-semibold text-[var(--foreground)]">
                        {activePlaylist.title} ({selectedPlaylistIndices.size}/{activePlaylist.entries.length} selected)
                      </div>
                      {activePlaylist.uploader && (
                        <div className="text-[11px] text-[var(--muted)]">{activePlaylist.uploader}</div>
                      )}
                    </div>
                    <div className="flex items-center gap-2 text-[11px]">
                      <Button
                        size="sm"
                        variant="ghost"
                        className="h-6 min-w-0 px-1.5 text-[11px] text-[var(--accent)]"
                        onPress={() =>
                          setSelectedPlaylistIndices(new Set(activePlaylist.entries.map((e) => e.index)))
                        }
                      >
                        All
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        className="h-6 min-w-0 px-1.5 text-[11px] text-[var(--muted)]"
                        onPress={() => setSelectedPlaylistIndices(new Set())}
                      >
                        None
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        className="h-6 min-w-0 px-1.5 text-[11px] text-[var(--muted)]"
                        onPress={() => {
                          setInspectedPlaylist(null);
                          setInspectedPlaylistUrl(null);
                        }}
                      >
                        Clear
                      </Button>
                    </div>
                  </div>
                  <div className="max-h-48 space-y-1 overflow-y-auto rounded-lg border border-[var(--border)] bg-[var(--surface)]/70 p-2">
                    {activePlaylist.entries.map((entry) => {
                      const checked = selectedPlaylistIndices.has(entry.index);
                      return (
                        <div
                          key={entry.index}
                          className="flex items-center gap-2 rounded px-1.5 py-1 text-xs hover:bg-[var(--surface-secondary)]/50"
                        >
                          <Checkbox
                            isSelected={checked}
                            aria-label={`Select playlist item ${entry.title}`}
                            onChange={() =>
                              setSelectedPlaylistIndices((prev) => {
                                const next = new Set(prev);
                                if (next.has(entry.index)) next.delete(entry.index);
                                else next.add(entry.index);
                                return next;
                              })
                            }
                          >
                            <Checkbox.Control>
                              <Checkbox.Indicator />
                            </Checkbox.Control>
                          </Checkbox>
                          <span className="w-6 shrink-0 font-mono text-[10px] text-[var(--muted)]">
                            #{entry.index}
                          </span>
                          <span className="min-w-0 flex-1 truncate text-[var(--foreground)]">
                            {entry.title}
                          </span>
                          {entry.duration ? (
                            <span className="shrink-0 font-mono text-[10px] text-[var(--muted)]">
                              {Math.floor(entry.duration / 60)}:{String(Math.floor(entry.duration % 60)).padStart(2, "0")}
                            </span>
                          ) : null}
                        </div>
                      );
                    })}
                  </div>
                  <Checkbox
                    isSelected={playlistCreateSubdir}
                    onChange={setPlaylistCreateSubdir}
                    className="text-[11px] text-[var(--muted)]"
                  >
                    <Checkbox.Control>
                      <Checkbox.Indicator />
                    </Checkbox.Control>
                    <Checkbox.Content>
                      <Label className="text-[11px] text-[var(--muted)]">
                        Download into subfolder named after playlist
                      </Label>
                    </Checkbox.Content>
                  </Checkbox>
                </div>
              )}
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
              {isMagnetInput && !activeInspection && (
                <div className="flex items-start gap-2 rounded-lg border border-[var(--border)] bg-[var(--surface)]/70 px-3 py-2 text-[11px] text-[var(--muted)]">
                  <Info className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
                  <span>
                    Magnet links fetch their file list from peers after starting. You can pass{" "}
                    <code className="font-mono text-[var(--foreground)]">--select-file</code> below
                    or use the interactive folder tree on the Download Detail page once metadata resolves.
                  </span>
                </div>
              )}
              <div
                className={`grid grid-cols-1 gap-3 ${
                  activeInspection ? "sm:grid-cols-2" : "sm:grid-cols-3"
                }`}
              >
                {!activeInspection && (
                  <TextField fullWidth variant="secondary" value={selectFile} onChange={setSelectFile}>
                    <Label className="text-xs font-medium text-[var(--muted)]">
                      Select Files (<code className="font-mono">--select-file</code>)
                    </Label>
                    <Input placeholder="e.g. 1,3-5 (all)" className="font-mono text-xs" />
                  </TextField>
                )}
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
                >
                  <Switch.Content>
                    <Switch.Control>
                      <Switch.Thumb />
                    </Switch.Control>
                  </Switch.Content>
                </Switch>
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
                  >
                    <Switch.Content>
                      <Switch.Control>
                        <Switch.Thumb />
                      </Switch.Control>
                    </Switch.Content>
                  </Switch>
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

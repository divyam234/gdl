import { useEffect, useMemo, useState } from "react";
import {
  Button as AriaButton,
  Collection,
  Tree,
  TreeItem,
  TreeItemContent,
  type Key,
} from "react-aria-components";
import {
  Check,
  ChevronRight,
  ChevronsDownUp,
  ChevronsUpDown,
  File,
  FileArchive,
  FileAudio,
  FileCode,
  FileImage,
  FileText,
  FileVideo,
  Folder,
  FolderOpen,
  Minus,
  Search,
  Subtitles,
  X,
} from "lucide-react";
import { formatBytes } from "../lib/format";

export interface TorrentTreeFileItem {
  index: number;
  path: string;
  relPath?: string;
  length: number;
  completedLength?: number;
  selected?: boolean;
}

interface TreeNode {
  id: string;
  name: string;
  fullPath: string;
  isFolder: boolean;
  fileIndex?: number;
  length: number;
  completedLength: number;
  fileCount: number;
  leafIndices: number[];
  children: TreeNode[];
}

export interface TorrentFileTreeProps {
  files: TorrentTreeFileItem[];
  selectedIndices: Set<number>;
  onSelectionChange: (next: Set<number>) => void;
  /** "prestart" omits per-file progress bars; "live" displays completion progress per file & folder. */
  mode?: "prestart" | "live";
  /** Optional max height class for the scrollable tree body (defaults to max-h-[340px]). */
  maxHeightClass?: string;
  /** Optional label for accessibility. */
  ariaLabel?: string;
  /** Optional download base directory stripped from full disk paths when relPath is absent. */
  baseDir?: string;
}

/** Converts a set or array of 1-based file indices into compact aria2c --select-file range syntax (e.g. "1-3,5,8-10"). */
export function buildSelectFileSpec(indices: Iterable<number>): string {
  const sorted = Array.from(new Set(indices)).sort((a, b) => a - b);
  if (sorted.length === 0) return "";
  const ranges: string[] = [];
  let start = sorted[0];
  let prev = sorted[0];
  for (let i = 1; i < sorted.length; i++) {
    if (sorted[i] === prev + 1) {
      prev = sorted[i];
    } else {
      ranges.push(start === prev ? `${start}` : `${start}-${prev}`);
      start = sorted[i];
      prev = sorted[i];
    }
  }
  ranges.push(start === prev ? `${start}` : `${start}-${prev}`);
  return ranges.join(",");
}

type FileCategory = "video" | "audio" | "subtitle" | "archive" | "image" | "doc" | "code" | "other";

const EXT_CATEGORY_MAP: Record<string, FileCategory> = {
  // Video
  mkv: "video",
  mp4: "video",
  avi: "video",
  mov: "video",
  wmv: "video",
  flv: "video",
  webm: "video",
  m4v: "video",
  ts: "video",
  m2ts: "video",
  // Audio
  mp3: "audio",
  flac: "audio",
  wav: "audio",
  aac: "audio",
  ogg: "audio",
  opus: "audio",
  m4a: "audio",
  alac: "audio",
  // Subtitles
  srt: "subtitle",
  ass: "subtitle",
  ssa: "subtitle",
  vtt: "subtitle",
  sub: "subtitle",
  idx: "subtitle",
  sup: "subtitle",
  // Archives & Disk images
  zip: "archive",
  rar: "archive",
  "7z": "archive",
  tar: "archive",
  gz: "archive",
  xz: "archive",
  bz2: "archive",
  zst: "archive",
  iso: "archive",
  img: "archive",
  // Images
  jpg: "image",
  jpeg: "image",
  png: "image",
  webp: "image",
  gif: "image",
  svg: "image",
  bmp: "image",
  avif: "image",
  // Docs
  pdf: "doc",
  txt: "doc",
  md: "doc",
  nfo: "doc",
  epub: "doc",
  docx: "doc",
  rtf: "doc",
  // Code
  json: "code",
  xml: "code",
  yaml: "code",
  yml: "code",
  sh: "code",
  py: "code",
  go: "code",
  js: "code",
  rs: "code",
};

function getFileCategory(name: string): FileCategory {
  const dot = name.lastIndexOf(".");
  if (dot < 0 || dot === name.length - 1) return "other";
  const ext = name.slice(dot + 1).toLowerCase();
  return EXT_CATEGORY_MAP[ext] ?? "other";
}

function FileTypeIcon({ name, dimmed }: { name: string; dimmed?: boolean }) {
  const cat = getFileCategory(name);
  const cls = `h-4 w-4 shrink-0 transition-opacity ${dimmed ? "opacity-45" : ""}`;
  switch (cat) {
    case "video":
      return <FileVideo className={`${cls} text-[var(--accent)]`} />;
    case "audio":
      return <FileAudio className={`${cls} text-[var(--success)]`} />;
    case "subtitle":
      return <Subtitles className={`${cls} text-[var(--warning)]`} />;
    case "archive":
      return <FileArchive className={`${cls} text-purple-400`} />;
    case "image":
      return <FileImage className={`${cls} text-pink-400`} />;
    case "doc":
      return <FileText className={`${cls} text-[var(--muted)]`} />;
    case "code":
      return <FileCode className={`${cls} text-sky-400`} />;
    default:
      return <File className={`${cls} text-[var(--muted)]`} />;
  }
}

const naturalCompare = (a: string, b: string) =>
  a.localeCompare(b, undefined, { numeric: true, sensitivity: "base" });

function resolveDisplayPath(file: TorrentTreeFileItem, baseDir?: string): string {
  if (file.relPath && file.relPath.trim()) {
    return file.relPath.replace(/\\/g, "/").replace(/^\/+/, "");
  }
  const normalized = file.path.replace(/\\/g, "/");
  if (baseDir && baseDir.trim()) {
    const cleanBase = baseDir.replace(/\\/g, "/").replace(/\/+$/, "");
    if (cleanBase && cleanBase !== ".") {
      const prefix = `${cleanBase}/`;
      if (normalized.startsWith(prefix)) {
        return normalized.slice(prefix.length);
      }
      const normNoSlash = normalized.replace(/^\/+/, "");
      const baseNoSlash = cleanBase.replace(/^\/+/, "");
      if (baseNoSlash && normNoSlash.startsWith(`${baseNoSlash}/`)) {
        return normNoSlash.slice(baseNoSlash.length + 1);
      }
    }
  }
  return normalized.replace(/^\/+/, "");
}

function buildFileTree(files: TorrentTreeFileItem[], baseDir?: string): {
  roots: TreeNode[];
  allFolderIds: string[];
} {
  const rootMap = new Map<string, TreeNode>();
  const allFolderIds: string[] = [];

  const getOrCreateFolder = (
    parentMap: Map<string, TreeNode>,
    name: string,
    fullPath: string,
  ): TreeNode => {
    const key = `dir:${fullPath}`;
    let existing = parentMap.get(key);
    if (!existing) {
      existing = {
        id: key,
        name,
        fullPath,
        isFolder: true,
        length: 0,
        completedLength: 0,
        fileCount: 0,
        leafIndices: [],
        children: [],
      };
      parentMap.set(key, existing);
      allFolderIds.push(key);
    }
    return existing;
  };

  // Track child maps per folder id for O(1) lookup while inserting.
  const childMaps = new Map<string, Map<string, TreeNode>>();

  for (const file of files) {
    const normalized = resolveDisplayPath(file, baseDir);
    const parts = normalized.split("/").filter(Boolean);
    if (parts.length === 0) {
      parts.push(`file-${file.index}`);
    }

    let currentMap = rootMap;
    let currentPath = "";

    for (let i = 0; i < parts.length - 1; i++) {
      const seg = parts[i];
      currentPath = currentPath ? `${currentPath}/${seg}` : seg;
      const folder = getOrCreateFolder(currentMap, seg, currentPath);
      let nextMap = childMaps.get(folder.id);
      if (!nextMap) {
        nextMap = new Map<string, TreeNode>();
        childMaps.set(folder.id, nextMap);
      }
      currentMap = nextMap;
    }

    const fileName = parts[parts.length - 1];
    const fileFullPath = currentPath ? `${currentPath}/${fileName}` : fileName;
    const leafId = `file:${file.index}`;
    currentMap.set(leafId, {
      id: leafId,
      name: fileName,
      fullPath: fileFullPath,
      isFolder: false,
      fileIndex: file.index,
      length: file.length,
      completedLength: file.completedLength ?? 0,
      fileCount: 1,
      leafIndices: [file.index],
      children: [],
    });
  }

  const finalize = (map: Map<string, TreeNode>): TreeNode[] => {
    const nodes = Array.from(map.values());
    for (const node of nodes) {
      if (node.isFolder) {
        const subMap = childMaps.get(node.id);
        node.children = subMap ? finalize(subMap) : [];
        let totalLen = 0;
        let totalDone = 0;
        let totalCount = 0;
        const leaves: number[] = [];
        for (const child of node.children) {
          totalLen += child.length;
          totalDone += child.completedLength;
          totalCount += child.fileCount;
          for (const idx of child.leafIndices) {
            leaves.push(idx);
          }
        }
        node.length = totalLen;
        node.completedLength = totalDone;
        node.fileCount = totalCount;
        node.leafIndices = leaves;
      }
    }
    nodes.sort((a, b) => {
      if (a.isFolder !== b.isFolder) return a.isFolder ? -1 : 1;
      return naturalCompare(a.name, b.name);
    });
    return nodes;
  };

  return { roots: finalize(rootMap), allFolderIds };
}

function filterTree(nodes: TreeNode[], query: string): { nodes: TreeNode[]; matchedFolderIds: string[] } {
  const q = query.trim().toLowerCase();
  if (!q) return { nodes, matchedFolderIds: [] };

  const matchedFolderIds: string[] = [];

  const visit = (list: TreeNode[]): TreeNode[] => {
    const out: TreeNode[] = [];
    for (const node of list) {
      const selfMatches =
        node.name.toLowerCase().includes(q) || node.fullPath.toLowerCase().includes(q);
      if (node.isFolder) {
        if (selfMatches) {
          matchedFolderIds.push(node.id);
          out.push(node);
        } else {
          const filteredChildren = visit(node.children);
          if (filteredChildren.length > 0) {
            matchedFolderIds.push(node.id);
            out.push({
              ...node,
              children: filteredChildren,
            });
          }
        }
      } else if (selfMatches) {
        out.push(node);
      }
    }
    return out;
  };

  return { nodes: visit(nodes), matchedFolderIds };
}

function TriStateCheckbox({
  state,
  onToggle,
  ariaLabel,
}: {
  state: "checked" | "indeterminate" | "unchecked";
  onToggle: () => void;
  ariaLabel: string;
}) {
  return (
    <button
      type="button"
      role="checkbox"
      aria-checked={state === "indeterminate" ? "mixed" : state === "checked"}
      aria-label={ariaLabel}
      onClick={(e) => {
        e.stopPropagation();
        onToggle();
      }}
      className={`flex h-4 w-4 shrink-0 items-center justify-center rounded-[5px] border transition-all focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--focus)] focus-visible:ring-offset-1 focus-visible:ring-offset-[var(--surface)] ${
        state === "unchecked"
          ? "border-[var(--field-border)] bg-[var(--field-background)] hover:border-[var(--accent)]"
          : "border-[var(--accent)] bg-[var(--accent)] text-[var(--accent-foreground)] shadow-[0_0_0_1px_var(--gdl-glow)]"
      }`}
    >
      {state === "checked" && <Check className="h-3 w-3 stroke-[3]" />}
      {state === "indeterminate" && <Minus className="h-3 w-3 stroke-[3]" />}
    </button>
  );
}

export function TorrentFileTree({
  files,
  selectedIndices,
  onSelectionChange,
  mode = "prestart",
  maxHeightClass = "max-h-[340px]",
  ariaLabel = "Torrent files",
  baseDir,
}: TorrentFileTreeProps) {
  const [search, setSearch] = useState("");
  const { roots, allFolderIds } = useMemo(
    () => buildFileTree(files, baseDir),
    [files, baseDir],
  );

  // Expand all folders by default on small/medium trees (<= 80 folders), or top-level folders on huge trees.
  const initialExpanded = useMemo(() => {
    if (allFolderIds.length <= 80) {
      return new Set<Key>(allFolderIds);
    }
    const topIds = roots.filter((r) => r.isFolder).map((r) => r.id);
    return new Set<Key>(topIds);
  }, [allFolderIds, roots]);

  const [expandedKeys, setExpandedKeys] = useState<Set<Key>>(initialExpanded);

  // Reset expansion state when the underlying torrent file list changes.
  useEffect(() => {
    setExpandedKeys(initialExpanded);
  }, [initialExpanded]);

  const { nodes: visibleRoots, matchedFolderIds } = useMemo(
    () => filterTree(roots, search),
    [roots, search],
  );

  const effectiveExpandedKeys = useMemo(() => {
    if (!search.trim()) return expandedKeys;
    const next = new Set<Key>(expandedKeys);
    for (const id of matchedFolderIds) next.add(id);
    return next;
  }, [expandedKeys, matchedFolderIds, search]);

  const totals = useMemo(() => {
    let totalBytes = 0;
    let selectedBytes = 0;
    let selectedCount = 0;
    const byCat: Record<FileCategory, number[]> = {
      video: [],
      audio: [],
      subtitle: [],
      archive: [],
      image: [],
      doc: [],
      code: [],
      other: [],
    };
    for (const f of files) {
      totalBytes += f.length;
      if (selectedIndices.has(f.index)) {
        selectedBytes += f.length;
        selectedCount++;
      }
      const displayPath = f.relPath || f.path;
      const name = displayPath.split(/[\\/]/).pop() ?? displayPath;
      byCat[getFileCategory(name)].push(f.index);
    }
    return { totalBytes, selectedBytes, selectedCount, byCat };
  }, [files, selectedIndices]);

  const allSelected = files.length > 0 && totals.selectedCount === files.length;
  const noneSelected = totals.selectedCount === 0;
  const selectedPct =
    totals.totalBytes > 0 ? Math.min(100, (totals.selectedBytes / totals.totalBytes) * 100) : 0;

  const toggleLeaf = (index: number) => {
    const next = new Set(selectedIndices);
    if (next.has(index)) next.delete(index);
    else next.add(index);
    onSelectionChange(next);
  };

  const toggleFolder = (leafIndices: number[]) => {
    const allIn = leafIndices.every((idx) => selectedIndices.has(idx));
    const next = new Set(selectedIndices);
    if (allIn) {
      for (const idx of leafIndices) next.delete(idx);
    } else {
      for (const idx of leafIndices) next.add(idx);
    }
    onSelectionChange(next);
  };

  const selectAll = () => {
    onSelectionChange(new Set(files.map((f) => f.index)));
  };

  const selectNone = () => {
    onSelectionChange(new Set());
  };

  const invertSelection = () => {
    const next = new Set<number>();
    for (const f of files) {
      if (!selectedIndices.has(f.index)) next.add(f.index);
    }
    onSelectionChange(next);
  };

  const selectCategory = (cat: FileCategory) => {
    const indices = totals.byCat[cat];
    if (indices.length === 0) return;
    // If the exact category is already selected, keep it intuitive by toggling all files of this category.
    const allCatSelected =
      indices.every((i) => selectedIndices.has(i)) && selectedIndices.size === indices.length;
    if (allCatSelected) {
      selectAll();
    } else {
      onSelectionChange(new Set(indices));
    }
  };

  const isAllExpanded =
    allFolderIds.length > 0 && allFolderIds.every((id) => effectiveExpandedKeys.has(id));

  const toggleExpandAll = () => {
    if (isAllExpanded) {
      setExpandedKeys(new Set());
    } else {
      setExpandedKeys(new Set(allFolderIds));
    }
  };

  const smartPresets = useMemo(() => {
    const presets: Array<{ key: FileCategory; label: string; count: number }> = [];
    if (totals.byCat.video.length > 0 && totals.byCat.video.length < files.length) {
      presets.push({ key: "video", label: "Video", count: totals.byCat.video.length });
    }
    if (totals.byCat.audio.length > 0 && totals.byCat.audio.length < files.length) {
      presets.push({ key: "audio", label: "Audio", count: totals.byCat.audio.length });
    }
    if (totals.byCat.subtitle.length > 0 && totals.byCat.subtitle.length < files.length) {
      presets.push({ key: "subtitle", label: "Subtitles", count: totals.byCat.subtitle.length });
    }
    if (totals.byCat.archive.length > 0 && totals.byCat.archive.length < files.length) {
      presets.push({ key: "archive", label: "Archives", count: totals.byCat.archive.length });
    }
    return presets;
  }, [totals.byCat, files.length]);

  const selectSpecPreview = useMemo(() => {
    if (allSelected || noneSelected) return "";
    return buildSelectFileSpec(selectedIndices);
  }, [allSelected, noneSelected, selectedIndices]);

  const renderNode = (node: TreeNode) => {
    const selectedLeafCount = node.isFolder
      ? node.leafIndices.reduce((acc, idx) => acc + (selectedIndices.has(idx) ? 1 : 0), 0)
      : selectedIndices.has(node.fileIndex!)
        ? 1
        : 0;

    const checkState: "checked" | "indeterminate" | "unchecked" = node.isFolder
      ? selectedLeafCount === 0
        ? "unchecked"
        : selectedLeafCount === node.leafIndices.length
          ? "checked"
          : "indeterminate"
      : selectedLeafCount === 1
        ? "checked"
        : "unchecked";

    const progressPct =
      mode === "live" && node.length > 0
        ? Math.min(100, (node.completedLength / node.length) * 100)
        : 0;

    return (
      <TreeItem
        key={node.id}
        id={node.id}
        textValue={node.name}
        hasChildItems={node.isFolder && node.children.length > 0}
        className={({ isFocusVisible }) =>
          `group outline-none transition-colors ${
            isFocusVisible ? "ring-2 ring-inset ring-[var(--focus)]" : ""
          }`
        }
      >
        <TreeItemContent>
          {({ isExpanded, hasChildItems, level }) => {
            const indentPx = Math.max(0, level - 1) * 18;
            return (
              <div
                onClick={() => {
                  if (!node.isFolder && node.fileIndex !== undefined) {
                    toggleLeaf(node.fileIndex);
                  }
                }}
                style={{ paddingLeft: `${indentPx + 10}px` }}
                className={`relative flex min-h-[36px] select-none items-center gap-2 border-b border-[var(--separator)]/60 pr-3 py-1.5 text-xs transition-colors ${
                  node.isFolder
                    ? "bg-[var(--surface-secondary)]/30 hover:bg-[var(--surface-secondary)]/70"
                    : "cursor-pointer hover:bg-[var(--surface-secondary)]/55"
                } ${checkState === "unchecked" ? "text-[var(--muted)]" : "text-[var(--foreground)]"}`}
              >
                {/* Vertical tree guide lines for nested depth */}
                {level > 1 &&
                  Array.from({ length: level - 1 }).map((_, depthIdx) => (
                    <span
                      key={depthIdx}
                      aria-hidden="true"
                      style={{ left: `${depthIdx * 18 + 18}px` }}
                      className="pointer-events-none absolute top-0 bottom-0 w-px bg-[var(--border)]/65"
                    />
                  ))}

                {/* Expand/collapse chevron button (React Aria slot="chevron") */}
                {hasChildItems ? (
                  <AriaButton
                    slot="chevron"
                    aria-label={isExpanded ? `Collapse ${node.name}` : `Expand ${node.name}`}
                    className="flex h-5 w-5 shrink-0 items-center justify-center rounded-md text-[var(--muted)] transition-colors hover:bg-[var(--surface-tertiary)] hover:text-[var(--foreground)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--focus)]"
                  >
                    <ChevronRight
                      className={`h-3.5 w-3.5 transition-transform duration-150 ${
                        isExpanded ? "rotate-90 text-[var(--foreground)]" : ""
                      }`}
                    />
                  </AriaButton>
                ) : (
                  <span className="h-5 w-5 shrink-0" aria-hidden="true" />
                )}

                {/* Tri-state checkbox */}
                <TriStateCheckbox
                  state={checkState}
                  onToggle={() =>
                    node.isFolder ? toggleFolder(node.leafIndices) : toggleLeaf(node.fileIndex!)
                  }
                  ariaLabel={`Select ${node.name}`}
                />

                {/* Folder or file-type icon */}
                {node.isFolder ? (
                  isExpanded ? (
                    <FolderOpen className="h-4 w-4 shrink-0 text-[var(--warning)]" />
                  ) : (
                    <Folder className="h-4 w-4 shrink-0 text-[var(--warning)]/85" />
                  )
                ) : (
                  <FileTypeIcon name={node.name} dimmed={checkState === "unchecked"} />
                )}

                {/* Name + optional index/count metadata */}
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span
                      className={`truncate ${
                        node.isFolder ? "font-semibold" : "font-normal"
                      } ${checkState === "unchecked" ? "line-through decoration-[var(--muted)]/40" : ""}`}
                      title={node.fullPath}
                    >
                      {node.name}
                    </span>
                    {node.isFolder ? (
                      <span className="shrink-0 rounded-full bg-[var(--surface-tertiary)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--muted)] tabular-nums">
                        {selectedLeafCount === node.fileCount
                          ? `${node.fileCount}`
                          : `${selectedLeafCount}/${node.fileCount}`}
                      </span>
                    ) : (
                      <span className="shrink-0 font-mono text-[10px] text-[var(--muted)]/70 tabular-nums">
                        #{node.fileIndex}
                      </span>
                    )}
                  </div>

                  {mode === "live" && (
                    <div className="mt-1 flex items-center gap-2">
                      <div className="h-1 flex-1 overflow-hidden rounded-full bg-[var(--surface-tertiary)]">
                        <div
                          className={`h-full rounded-full transition-all ${
                            progressPct >= 100 ? "bg-[var(--success)]" : "bg-[var(--accent)]"
                          }`}
                          style={{ width: `${progressPct}%` }}
                        />
                      </div>
                      <span className="w-8 shrink-0 text-right font-mono text-[10px] text-[var(--muted)] tabular-nums">
                        {progressPct.toFixed(0)}%
                      </span>
                    </div>
                  )}
                </div>

                {/* Right-aligned size / live completed size */}
                <div className="shrink-0 text-right font-mono text-[11px] text-[var(--muted)] tabular-nums">
                  {mode === "live" ? (
                    <span>
                      <span className="text-[var(--foreground)]">
                        {formatBytes(node.completedLength)}
                      </span>
                      <span className="opacity-60"> / </span>
                      <span>{formatBytes(node.length)}</span>
                    </span>
                  ) : (
                    <span className={checkState !== "unchecked" ? "text-[var(--foreground)]" : ""}>
                      {formatBytes(node.length)}
                    </span>
                  )}
                </div>
              </div>
            );
          }}
        </TreeItemContent>
        {node.isFolder && node.children.length > 0 && (
          <Collection items={node.children}>{renderNode}</Collection>
        )}
      </TreeItem>
    );
  };

  return (
    <div className="overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--surface)]">
      {/* Toolbar: Search + Quick Selection Pills + Expand/Collapse */}
      <div className="flex flex-wrap items-center gap-2 border-b border-[var(--separator)] bg-[var(--surface-secondary)]/55 px-3 py-2">
        <div className="relative min-w-[160px] flex-1">
          <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-[var(--muted)]" />
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Filter files or folders..."
            aria-label="Filter torrent files"
            className="gdl-input w-full py-1 pr-7 pl-8 text-xs"
          />
          {search && (
            <button
              type="button"
              onClick={() => setSearch("")}
              aria-label="Clear filter"
              className="absolute top-1/2 right-2 -translate-y-1/2 rounded p-0.5 text-[var(--muted)] hover:text-[var(--foreground)]"
            >
              <X className="h-3 w-3" />
            </button>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-1">
          <button
            type="button"
            onClick={selectAll}
            disabled={allSelected}
            className="rounded-md border border-[var(--border)] bg-[var(--surface)] px-2 py-1 text-[11px] font-medium text-[var(--foreground)] transition-colors hover:border-[var(--accent)] hover:text-[var(--accent)] disabled:opacity-45"
          >
            All
          </button>
          <button
            type="button"
            onClick={selectNone}
            disabled={noneSelected}
            className="rounded-md border border-[var(--border)] bg-[var(--surface)] px-2 py-1 text-[11px] font-medium text-[var(--foreground)] transition-colors hover:border-[var(--accent)] hover:text-[var(--accent)] disabled:opacity-45"
          >
            None
          </button>
          <button
            type="button"
            onClick={invertSelection}
            className="rounded-md border border-[var(--border)] bg-[var(--surface)] px-2 py-1 text-[11px] font-medium text-[var(--foreground)] transition-colors hover:border-[var(--accent)] hover:text-[var(--accent)]"
          >
            Invert
          </button>

          {smartPresets.map((preset) => (
            <button
              key={preset.key}
              type="button"
              onClick={() => selectCategory(preset.key)}
              className="rounded-md border border-[var(--border)] bg-[var(--surface)] px-2 py-1 text-[11px] font-medium text-[var(--muted)] transition-colors hover:border-[var(--accent)] hover:text-[var(--accent)]"
            >
              {preset.label} ({preset.count})
            </button>
          ))}

          {allFolderIds.length > 0 && (
            <button
              type="button"
              onClick={toggleExpandAll}
              title={isAllExpanded ? "Collapse all folders" : "Expand all folders"}
              aria-label={isAllExpanded ? "Collapse all folders" : "Expand all folders"}
              className="ml-0.5 flex h-6 w-6 items-center justify-center rounded-md border border-[var(--border)] bg-[var(--surface)] text-[var(--muted)] transition-colors hover:border-[var(--accent)] hover:text-[var(--foreground)]"
            >
              {isAllExpanded ? (
                <ChevronsDownUp className="h-3.5 w-3.5" />
              ) : (
                <ChevronsUpDown className="h-3.5 w-3.5" />
              )}
            </button>
          )}
        </div>
      </div>

      {/* Scrollable React Aria Tree */}
      <div className={`${maxHeightClass} overflow-y-auto`}>
        <Tree
          aria-label={ariaLabel}
          items={visibleRoots}
          expandedKeys={effectiveExpandedKeys}
          onExpandedChange={setExpandedKeys}
          renderEmptyState={() => (
            <div className="flex flex-col items-center justify-center gap-1 py-8 text-center text-xs text-[var(--muted)]">
              <span>No files match &ldquo;{search}&rdquo;</span>
              {search && (
                <button
                  type="button"
                  onClick={() => setSearch("")}
                  className="text-[var(--accent)] hover:underline"
                >
                  Clear filter
                </button>
              )}
            </div>
          )}
          className="outline-none"
        >
          {renderNode}
        </Tree>
      </div>

      {/* Footer Summary Bar */}
      <div className="space-y-1.5 border-t border-[var(--separator)] bg-[var(--surface-secondary)]/45 px-3 py-2 text-[11px]">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <span
              className={`font-medium ${
                noneSelected ? "text-[var(--danger)]" : "text-[var(--foreground)]"
              }`}
            >
              {totals.selectedCount} of {files.length} file{files.length === 1 ? "" : "s"} selected
            </span>
            {selectSpecPreview && (
              <span
                className="max-w-[180px] truncate rounded bg-[var(--surface-tertiary)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--muted)]"
                title={`--select-file=${selectSpecPreview}`}
              >
                --select-file={selectSpecPreview}
              </span>
            )}
          </div>
          <span className="font-mono text-[var(--muted)] tabular-nums">
            <strong className="font-semibold text-[var(--foreground)]">
              {formatBytes(totals.selectedBytes)}
            </strong>{" "}
            / {formatBytes(totals.totalBytes)}
          </span>
        </div>
        <div className="h-1 w-full overflow-hidden rounded-full bg-[var(--surface-tertiary)]">
          <div
            className={`h-full rounded-full transition-all duration-200 ${
              noneSelected ? "bg-[var(--danger)]" : "bg-[var(--accent)]"
            }`}
            style={{ width: `${selectedPct}%` }}
          />
        </div>
      </div>
    </div>
  );
}

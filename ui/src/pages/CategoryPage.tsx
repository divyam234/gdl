import { useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { useStore } from "@tanstack/react-store";
import { Button, Chip, Tabs } from "@heroui/react";
import { FolderOpen, Plus, Settings, Tag } from "lucide-react";
import { DownloadRow } from "../components/DownloadRow";
import {
  useActiveDownloads,
  useCategories,
  useDownloadMutations,
  useStoppedDownloads,
  useWaitingDownloads,
} from "../hooks/useGdl";
import { extractFilename, extractHost } from "../lib/format";
import { uiActions, uiStore } from "../store/uiStore";

type StatusTab = "all" | "active" | "waiting" | "stopped";

export function CategoryPage() {
  const { name } = useParams({ from: "/categories/$name" });
  const navigate = useNavigate();
  const [tab, setTab] = useState<StatusTab>("all");

  const { data: categories = [] } = useCategories();
  const { data: active = [] } = useActiveDownloads();
  const { data: waiting = [] } = useWaitingDownloads();
  const { data: stopped = [] } = useStoppedDownloads();
  const { pause, unpause } = useDownloadMutations();
  const searchQuery = useStore(uiStore, (s) => s.searchQuery);

  const category = useMemo(
    () => categories.find((c) => c.name === name),
    [categories, name],
  );

  const categoryColor = category?.color || "var(--accent)";

  const byStatus = useMemo(() => {
    const match = (cat?: string) => (cat || "") === name;
    const activeItems = active.filter((t) => match(t.category));
    const waitingItems = waiting.filter((t) => match(t.category));
    const stoppedItems = stopped.filter((t) => match(t.category));
    return {
      active: activeItems,
      waiting: waitingItems,
      stopped: stoppedItems,
      all: [...activeItems, ...waitingItems, ...stoppedItems],
    };
  }, [active, waiting, stopped, name]);

  const filtered = useMemo(() => {
    const list = byStatus[tab];
    const q = searchQuery.trim().toLowerCase();
    if (!q) return list;
    return list.filter((t) => {
      const f = t.files?.[0];
      const filename = extractFilename(f?.path || f?.uris?.[0]?.uri, t.gid).toLowerCase();
      const host = extractHost(f?.uris?.[0]?.uri).toLowerCase();
      return (
        filename.includes(q) ||
        host.includes(q) ||
        t.gid.toLowerCase().includes(q)
      );
    });
  }, [byStatus, tab, searchQuery]);


  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 space-y-1.5">
          <div className="flex flex-wrap items-center gap-2.5">
            <span
              className="size-3 shrink-0 rounded-full"
              style={{ backgroundColor: categoryColor }}
            />
            <h1 className="text-lg font-semibold text-[var(--foreground)]">
              {name}
            </h1>
            <Chip size="sm" variant="soft" color="default" className="font-mono text-[11px] tabular-nums">
              {byStatus.all.length} {byStatus.all.length === 1 ? "download" : "downloads"}
            </Chip>
          </div>

          {category ? (
            <div className="flex flex-wrap items-center gap-2 text-xs text-[var(--muted)]">
              {category.dir && (
                <span className="inline-flex items-center gap-1 font-mono">
                  <FolderOpen className="size-3.5 shrink-0" />
                  {category.dir}
                </span>
              )}
              {category.extensions && category.extensions.length > 0 && (
                <div className="flex flex-wrap items-center gap-1">
                  {category.extensions.map((ext) => (
                    <span
                      key={ext}
                      className="rounded border border-[var(--border)] bg-[var(--surface-secondary)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--muted)]"
                    >
                      .{ext}
                    </span>
                  ))}
                </div>
              )}
            </div>
          ) : (
            <p className="text-xs text-[var(--muted)]">
              Downloads assigned to the &ldquo;{name}&rdquo; category
            </p>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-2">
          <Link
            to="/settings/$section"
            params={{ section: "categories" }}
            className="inline-flex h-8 items-center gap-1.5 rounded-full border border-[var(--border)] bg-[var(--surface-secondary)] px-3 text-xs font-medium text-[var(--foreground)] transition-colors hover:border-[var(--accent)]/60"
          >
            <Settings className="size-3.5" />
            Manage
          </Link>
          <Button
            size="sm"
            variant="primary"
            onPress={() => uiActions.setAddModalOpen(true)}
          >
            <Plus className="h-3.5 w-3.5" />
            Add Download
          </Button>
        </div>
      </div>

      <Tabs
        className="gdl-tabs"
        selectedKey={tab}
        onSelectionChange={(key) => setTab(String(key) as StatusTab)}
      >
        <Tabs.ListContainer>
          <Tabs.List aria-label="Category status filter">
            <Tabs.Tab id="all">
              All ({byStatus.all.length})
              <Tabs.Indicator />
            </Tabs.Tab>
            <Tabs.Tab id="active">
              Active ({byStatus.active.length})
              <Tabs.Indicator />
            </Tabs.Tab>
            <Tabs.Tab id="waiting">
              Waiting ({byStatus.waiting.length})
              <Tabs.Indicator />
            </Tabs.Tab>
            <Tabs.Tab id="stopped">
              History ({byStatus.stopped.length})
              <Tabs.Indicator />
            </Tabs.Tab>
          </Tabs.List>
        </Tabs.ListContainer>
      </Tabs>

      {filtered.length === 0 ? (
        <div className="gdl-card flex flex-col items-center justify-center gap-3 px-6 py-16 text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--surface-secondary)] text-[var(--muted)]">
            <Tag className="h-6 w-6" />
          </div>
          <div>
            <p className="text-sm font-semibold text-[var(--foreground)]">
              {searchQuery
                ? `No matching downloads in ${name}`
                : `No downloads in ${name}`}
            </p>
            <p className="mt-1 text-xs text-[var(--muted)]">
              {searchQuery
                ? "Try clearing the search filter or switching status tabs."
                : category?.extensions && category.extensions.length > 0
                  ? `Files matching ${category.extensions.slice(0, 5).map((e) => `.${e}`).join(", ")}${category.extensions.length > 5 ? "…" : ""} are automatically sorted here.`
                  : "Assign this category when adding a download to see it here."}
            </p>
          </div>
          {!searchQuery && (
            <Button
              size="sm"
              variant="primary"
              onPress={() => uiActions.setAddModalOpen(true)}
            >
              <Plus className="h-4 w-4" />
              New Download
            </Button>
          )}
        </div>
      ) : (
        <div className="space-y-3">
          {filtered.map((task) => (
            <DownloadRow
              key={task.gid}
              task={task}
              categoryColor={categoryColor}
              onSelect={(gid) =>
                void navigate({ to: "/downloads/$gid", params: { gid } })
              }
              onPause={(gid) => pause.mutate(gid)}
              onResume={(gid) => unpause.mutate(gid)}
              onRemove={() => {
                const f = task.files?.[0];
                const isTorrent = Boolean(
                  task.isTorrent ||
                    task.infoHash ||
                    task.bittorrent ||
                    f?.uris?.[0]?.uri?.startsWith("magnet:"),
                );
                uiActions.openDeleteModal({
                  gid: task.gid,
                  filename:
                    task.bittorrent?.info?.name ||
                    extractFilename(f?.path || f?.uris?.[0]?.uri, task.gid),
                  status: task.status,
                  path: f?.path,
                  fileMissing: task.fileMissing,
                  isTorrent,
                });
              }}
            />
          ))}
        </div>
      )}
    </div>
  );
}

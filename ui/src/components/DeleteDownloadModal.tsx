import { useEffect, useState } from "react";
import { Button, Switch } from "@heroui/react";
import { AlertTriangle, Trash2, X } from "lucide-react";
import { useDownloadMutations } from "../hooks/useGdl";
import { uiActions, type DeleteModalTarget } from "../store/uiStore";

interface DeleteDownloadModalProps {
  target: DeleteModalTarget | null;
}

const INCOMPLETE_STATUSES = new Set(["active", "waiting", "paused", "error"]);

export function DeleteDownloadModal({ target }: DeleteDownloadModalProps) {
  const { deleteTask } = useDownloadMutations();
  const isIncomplete = target ? INCOMPLETE_STATUSES.has(target.status) : false;
  const isMissing = Boolean(target?.fileMissing);
  const isTorrent = Boolean(target?.isTorrent);
  const canToggleDeleteFiles = !isMissing || isTorrent;
  const [deleteFiles, setDeleteFiles] = useState(!isMissing && isIncomplete);

  useEffect(() => {
    if (target) {
      setDeleteFiles(!target.fileMissing && INCOMPLETE_STATUSES.has(target.status));
    }
  }, [target]);

  useEffect(() => {
    if (!target) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !deleteTask.isPending) {
        uiActions.closeDeleteModal();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [target, deleteTask.isPending]);

  if (!target) return null;

  const handleConfirm = () => {
    deleteTask.mutate(
      { gid: target.gid, deleteFiles: canToggleDeleteFiles ? deleteFiles : false },
      {
        onSuccess: () => {
          const cb = target.onDeleted;
          uiActions.closeDeleteModal();
          cb?.();
        },
      },
    );
  };

  const subtitle =
    target.status === "active"
      ? "Stop this active download and remove it from the queue."
      : target.status === "waiting" || target.status === "paused"
        ? "Remove this paused download from the queue."
        : "Remove this entry from download history.";

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-[2px]"
      onClick={() => {
        if (!deleteTask.isPending) uiActions.closeDeleteModal();
      }}
    >
      <div
        className="w-full max-w-md overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--overlay)] shadow-2xl"
        role="dialog"
        aria-modal="true"
        aria-label="Delete Download"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between gap-3 border-b border-[var(--border)] px-5 py-4">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-[var(--danger)]/15 text-[var(--danger)]">
              <Trash2 className="h-4 w-4" />
            </div>
            <div>
              <h2 className="text-base font-semibold text-[var(--foreground)]">
                Delete Download
              </h2>
              <p className="text-xs text-[var(--muted)]">{subtitle}</p>
            </div>
          </div>

          <Button
            isIconOnly
            size="sm"
            variant="ghost"
            aria-label="Close modal"
            isDisabled={deleteTask.isPending}
            onPress={() => uiActions.closeDeleteModal()}
          >
            <X className="h-4 w-4" />
          </Button>
        </div>

        <div className="space-y-4 px-5 py-4">
          <div className="rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/60 px-3.5 py-2.5">
            <p className="truncate text-sm font-medium text-[var(--foreground)]">
              {target.filename}
            </p>
            {target.path && (
              <p className="mt-0.5 truncate font-mono text-[11px] text-[var(--muted)]">
                {target.path}
              </p>
            )}
          </div>

          {isMissing && !isTorrent ? (
            <div className="flex items-start gap-2.5 rounded-xl border border-[var(--warning)]/35 bg-[var(--warning)]/10 px-3.5 py-3 text-xs text-[var(--warning)]">
              <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span>
                File is already missing from disk — only the database record will be removed.
              </span>
            </div>
          ) : (
            <div className="space-y-3">
              {isMissing && isTorrent && (
                <div className="flex items-start gap-2.5 rounded-xl border border-[var(--warning)]/35 bg-[var(--warning)]/10 px-3.5 py-3 text-xs text-[var(--warning)]">
                  <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                  <span>
                    One or more torrent files are already missing from disk. You can still remove
                    any remaining files and resume metadata below.
                  </span>
                </div>
              )}
              <div className="flex items-start justify-between gap-3 rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/35 px-3.5 py-3">
                <div className="min-w-0 space-y-0.5">
                  <p className="text-sm font-medium text-[var(--foreground)]">
                    {isMissing && isTorrent
                      ? "Also delete remaining torrent files & resume data from disk"
                      : isIncomplete
                        ? "Also delete partial file(s) from disk"
                        : "Also delete file from disk"}
                  </p>
                  <p className="text-xs text-[var(--muted)]">
                    {isTorrent
                      ? "Cleans up torrent payload files, empty folders, and .gdl.bt resume data."
                      : isIncomplete
                        ? "Cleans up incomplete data and .gdl resume checkpoint files."
                        : "Permanently deletes the downloaded file from disk."}
                  </p>
                </div>
                <Switch
                  isSelected={deleteFiles}
                  onChange={setDeleteFiles}
                  aria-label="Also delete file from disk"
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

          {canToggleDeleteFiles && deleteFiles && target.status === "complete" && (
            <div className="flex items-center gap-2 rounded-lg border border-[var(--danger)]/30 bg-[var(--danger)]/10 px-3 py-2 text-xs text-[var(--danger)]">
              <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
              <span>This permanently deletes the completed file and cannot be undone.</span>
            </div>
          )}
        </div>

        <div className="flex items-center justify-end gap-2 border-t border-[var(--border)] bg-[var(--surface-secondary)]/40 px-5 py-3">
          <Button
            size="sm"
            variant="ghost"
            isDisabled={deleteTask.isPending}
            onPress={() => uiActions.closeDeleteModal()}
          >
            Cancel
          </Button>
          <Button
            size="sm"
            variant="danger"
            isPending={deleteTask.isPending}
            onPress={handleConfirm}
          >
            <Trash2 className="h-3.5 w-3.5" />
            {canToggleDeleteFiles && deleteFiles ? "Delete & Clean Files" : "Delete"}
          </Button>
        </div>
      </div>
    </div>
  );
}

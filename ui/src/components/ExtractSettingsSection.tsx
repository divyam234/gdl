import { useEffect, useState } from "react";
import {
  Button,
  Chip,
  Input,
  Label,
  Switch,
  TextField,
} from "@heroui/react";
import {
  Archive,
  KeyRound,
  Plus,
  Save,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import { useDownloadMutations, useExtractConfig } from "../hooks/useGdl";

const SUPPORTED_FORMATS = [
  ".zip",
  ".tar",
  ".tar.gz / .tgz",
  ".tar.bz2 / .tbz2",
  ".tar.xz / .txz",
  ".tar.zst / .tzst",
  ".tar.lz4 / .tar.br",
  ".7z",
  ".rar (v4/v5 + multi-part)",
  ".gz / .bz2 / .xz / .zst / .lz4 / .br",
  ".001 split files",
];

export function ExtractSettingsSection() {
  const { data: cfg } = useExtractConfig();
  const { setExtractConfig } = useDownloadMutations();

  const [enabled, setEnabled] = useState(false);
  const [createSubdir, setCreateSubdir] = useState(true);
  const [deleteArchive, setDeleteArchive] = useState(false);
  const [overwrite, setOverwrite] = useState(false);
  const [passwords, setPasswords] = useState<string[]>([]);
  const [newPassword, setNewPassword] = useState("");

  useEffect(() => {
    if (!cfg) return;
    setEnabled(cfg.enabled);
    setCreateSubdir(cfg.createSubdir);
    setDeleteArchive(cfg.deleteArchive);
    setOverwrite(cfg.overwrite);
    setPasswords(cfg.passwords ?? []);
  }, [cfg]);

  const handleToggle = (
    field: "enabled" | "createSubdir" | "deleteArchive" | "overwrite",
    next: boolean,
  ) => {
    if (field === "enabled") setEnabled(next);
    if (field === "createSubdir") setCreateSubdir(next);
    if (field === "deleteArchive") setDeleteArchive(next);
    if (field === "overwrite") setOverwrite(next);
    setExtractConfig.mutate({ [field]: next });
  };

  const handleAddPassword = () => {
    const trimmed = newPassword.trim();
    if (!trimmed) return;
    if (passwords.includes(trimmed)) {
      setNewPassword("");
      return;
    }
    const next = [...passwords, trimmed];
    setPasswords(next);
    setNewPassword("");
    setExtractConfig.mutate({ passwords: next });
  };

  const handleRemovePassword = (pw: string) => {
    const next = passwords.filter((p) => p !== pw);
    setPasswords(next);
    setExtractConfig.mutate({ passwords: next });
  };

  const handleSaveAll = () => {
    setExtractConfig.mutate({
      enabled,
      createSubdir,
      deleteArchive,
      overwrite,
      passwords,
    });
  };

  return (
    <div className="space-y-4">
      <section className="gdl-card space-y-5 p-5">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <div className="flex items-center gap-2">
              <Archive className="h-4 w-4 text-[var(--accent)]" />
              <h2 className="text-sm font-semibold">Archive Auto-Extractor</h2>
              <Chip size="sm" variant="soft" color="accent">
                Pure-Go · Zero External Bins
              </Chip>
            </div>
            <p className="mt-0.5 text-xs text-[var(--muted)]">
              Automatically extract completed archives in pure Go with Zip-Slip path protection and multi-volume support.
            </p>
          </div>
        </div>

        {/* Supported Formats */}
        <div className="flex flex-wrap gap-1.5">
          {SUPPORTED_FORMATS.map((fmt) => (
            <span
              key={fmt}
              className="rounded-md border border-[var(--border)] bg-[var(--surface-secondary)]/50 px-2 py-0.5 font-mono text-[11px] text-[var(--foreground)]"
            >
              {fmt}
            </span>
          ))}
        </div>

        {/* Toggles */}
        <div className="space-y-2.5">
          <div className="flex items-center justify-between gap-4 rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/45 px-4 py-3">
            <div>
              <div className="text-xs font-semibold text-[var(--foreground)]">
                Auto-Extract on Download Complete
              </div>
              <p className="text-[11px] text-[var(--muted)]">
                Automatically unpack supported archives right after a download finishes
              </p>
            </div>
            <Switch
              isSelected={enabled}
              onChange={(v) => handleToggle("enabled", v)}
              aria-label="Auto-Extract on Download Complete"
            >
              <Switch.Content>
                <Switch.Control>
                  <Switch.Thumb />
                </Switch.Control>
              </Switch.Content>
            </Switch>
          </div>

          <div className="flex items-center justify-between gap-4 rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/30 px-4 py-3">
            <div>
              <div className="text-xs font-semibold text-[var(--foreground)]">
                Extract Into Subfolder
              </div>
              <p className="text-[11px] text-[var(--muted)]">
                Create a folder matching the archive name to keep your downloads directory tidy
              </p>
            </div>
            <Switch
              isSelected={createSubdir}
              onChange={(v) => handleToggle("createSubdir", v)}
              aria-label="Extract Into Subfolder"
            >
              <Switch.Content>
                <Switch.Control>
                  <Switch.Thumb />
                </Switch.Control>
              </Switch.Content>
            </Switch>
          </div>

          <div className="flex items-center justify-between gap-4 rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/30 px-4 py-3">
            <div>
              <div className="text-xs font-semibold text-[var(--foreground)]">
                Delete Archive After Verified Extraction
              </div>
              <p className="text-[11px] text-[var(--muted)]">
                Remove the original archive (and all multi-part volumes) only after extraction succeeds
              </p>
            </div>
            <Switch
              isSelected={deleteArchive}
              onChange={(v) => handleToggle("deleteArchive", v)}
              aria-label="Delete Archive After Verified Extraction"
            >
              <Switch.Content>
                <Switch.Control>
                  <Switch.Thumb />
                </Switch.Control>
              </Switch.Content>
            </Switch>
          </div>

          <div className="flex items-center justify-between gap-4 rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/30 px-4 py-3">
            <div>
              <div className="text-xs font-semibold text-[var(--foreground)]">
                Overwrite Existing Files
              </div>
              <p className="text-[11px] text-[var(--muted)]">
                Replace files at the destination path if they already exist (otherwise auto-rename)
              </p>
            </div>
            <Switch
              isSelected={overwrite}
              onChange={(v) => handleToggle("overwrite", v)}
              aria-label="Overwrite Existing Files"
            >
              <Switch.Content>
                <Switch.Control>
                  <Switch.Thumb />
                </Switch.Control>
              </Switch.Content>
            </Switch>
          </div>
        </div>

        <div className="flex items-center justify-between border-t border-[var(--border)] pt-4">
          <span className="inline-flex items-center gap-1.5 text-xs text-[var(--muted)]">
            <ShieldCheck className="h-3.5 w-3.5 text-[var(--success)]" />
            Zip-Slip &amp; path-traversal checks are always enforced
          </span>
          <Button
            size="sm"
            variant="primary"
            isPending={setExtractConfig.isPending}
            onPress={handleSaveAll}
          >
            <Save className="h-3.5 w-3.5" />
            Save Extractor Settings
          </Button>
        </div>
      </section>

      {/* Saved Password List */}
      <section className="gdl-card space-y-4 p-5">
        <div>
          <div className="flex items-center gap-2">
            <KeyRound className="h-4 w-4 text-[var(--accent)]" />
            <h3 className="text-sm font-semibold">Saved Archive Passwords</h3>
            <Chip size="sm" variant="soft" color="default">
              {passwords.length} saved
            </Chip>
          </div>
          <p className="mt-0.5 text-xs text-[var(--muted)]">
            Automatically tried in order when extracting password-protected ZIP, 7z, or RAR archives.
          </p>
        </div>

        <div className="flex items-end gap-2">
          <TextField
            fullWidth
            variant="secondary"
            value={newPassword}
            onChange={setNewPassword}
          >
            <Label htmlFor="extract-new-password" className="text-xs font-medium text-[var(--muted)]">
              Add Password
            </Label>
            <Input
              id="extract-new-password"
              placeholder="Enter archive password to auto-try…"
              className="font-mono text-xs"
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  handleAddPassword();
                }
              }}
            />
          </TextField>
          <Button
            size="sm"
            variant="primary"
            isDisabled={!newPassword.trim()}
            onPress={handleAddPassword}
          >
            <Plus className="h-3.5 w-3.5" />
            Add
          </Button>
        </div>

        {passwords.length === 0 ? (
          <div className="rounded-xl border border-dashed border-[var(--border)] px-4 py-6 text-center text-xs text-[var(--muted)]">
            No saved passwords yet. Add commonly used archive passwords above.
          </div>
        ) : (
          <div className="flex flex-wrap gap-2">
            {passwords.map((pw) => (
              <span
                key={pw}
                className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--surface-secondary)]/50 px-2.5 py-1 font-mono text-xs text-[var(--foreground)]"
              >
                <span>{pw}</span>
                <Button
                  size="sm"
                  isIconOnly
                  variant="ghost"
                  onPress={() => handleRemovePassword(pw)}
                  aria-label={`Remove password ${pw}`}
                  className="h-5 w-5 min-w-0 p-0 text-[var(--muted)] hover:text-[var(--danger)]"
                >
                  <Trash2 className="h-3 w-3" />
                </Button>
              </span>
            ))}
          </div>
        )}
      </section>
    </div>
  );
}

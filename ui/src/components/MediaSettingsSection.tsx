import { useEffect, useState } from "react";
import {
  Button,
  Chip,
  Input,
  Label,
  Spinner,
  Switch,
  TextField,
} from "@heroui/react";
import {
  CheckCircle2,
  Cpu,
  Download,
  Film,
  Globe,
  RefreshCw,
  Save,
  Search,
  Terminal,
  XCircle,
} from "lucide-react";
import {
  useDownloadMutations,
  useMediaExtractors,
  useMediaStatus,
} from "../hooks/useGdl";

export function MediaSettingsSection() {
  const { data: status, isLoading, refetch } = useMediaStatus();
  const { setMediaConfig, installYtdlp, installQuickJS } = useDownloadMutations();

  const [enabled, setEnabled] = useState(false);
  const [ytdlpPath, setYtdlpPath] = useState("");
  const [quickjsPath, setQuickjsPath] = useState("");
  const [defaultSplit, setDefaultSplit] = useState("4");
  const [showSites, setShowSites] = useState(false);
  const [siteQuery, setSiteQuery] = useState("");

  useEffect(() => {
    if (!status) return;
    setEnabled(status.enabled);
    setDefaultSplit(String(status.defaultSplit || 4));
  }, [status]);

  const { data: extractors, isLoading: extractorsLoading } = useMediaExtractors(
    siteQuery,
    Boolean(showSites && status?.ytdlpFound),
  );

  const handleToggleEnabled = (next: boolean) => {
    setEnabled(next);
    setMediaConfig.mutate({ enabled: next });
  };

  const handleSavePaths = () => {
    const splitNum = Math.max(1, Math.min(16, Number.parseInt(defaultSplit, 10) || 4));
    setMediaConfig.mutate({
      enabled,
      ytdlpPath: ytdlpPath.trim(),
      quickjsPath: quickjsPath.trim(),
      defaultSplit: splitNum,
    });
  };

  const activeRuntime = status?.jsRuntime || (status?.quickjsFound ? "quickjs" : "");
  const activeRuntimePath = status?.jsRuntimePath || status?.quickjsPath;
  const activeRuntimeVersion = status?.jsRuntimeVersion || status?.quickjsVersion;
  const activeRuntimeManaged = status?.jsRuntime
    ? Boolean(status.jsRuntimeManaged)
    : Boolean(status?.quickjsManaged);
  const runtimeFound = Boolean(activeRuntime);
  const runtimeDisplayName =
    activeRuntime === "bun"
      ? "Bun"
      : activeRuntime === "node"
        ? "Node.js"
        : activeRuntime === "deno"
          ? "Deno"
          : activeRuntime === "quickjs"
            ? "QuickJS-NG"
            : "";
  return (
    <div className="space-y-4">
      <section className="gdl-card space-y-5 p-5">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <div className="flex items-center gap-2">
              <Film className="h-4 w-4 text-[var(--accent)]" />
              <h2 className="text-sm font-semibold">Media Extractor (yt-dlp)</h2>
            </div>
            <p className="mt-0.5 text-xs text-[var(--muted)]">
              Uses <code className="font-mono">yt-dlp</code> only to extract direct stream URLs &amp; HTTP headers.
              <code className="font-mono"> gdl</code> performs the actual download and merges MP4/WebM streams in pure Go.
            </p>
          </div>
          <div className="flex items-center gap-2">
            <Button
              size="sm"
              variant="secondary"
              onPress={() => void refetch()}
              isPending={isLoading}
            >
              <RefreshCw className="h-3.5 w-3.5" />
              Recheck
            </Button>
          </div>
        </div>

        {/* Enable Toggle */}
        <div className="flex items-center justify-between gap-4 rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/45 px-4 py-3">
          <div>
            <div className="text-xs font-semibold text-[var(--foreground)]">
              Enable Media Extractor
            </div>
            <p className="text-[11px] text-[var(--muted)]">
              Allow inspecting YouTube &amp; 1,800+ supported sites in Add Download and the Browser Extension
            </p>
          </div>
          <Switch
            isSelected={enabled}
            onChange={handleToggleEnabled}
            aria-label="Enable Media Extractor"
          >
            <Switch.Content>
              <Switch.Control>
                <Switch.Thumb />
              </Switch.Control>
            </Switch.Content>
          </Switch>
        </div>

        {/* Binary Status Cards */}
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          {/* yt-dlp card */}
          <div className="flex flex-col justify-between gap-3 rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/30 p-4">
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 text-xs font-semibold">
                  <Terminal className="h-3.5 w-3.5 text-[var(--accent)]" />
                  yt-dlp Binary
                </span>
                {status?.ytdlpFound ? (
                  <Chip size="sm" variant="soft" color="success">
                    <CheckCircle2 className="mr-1 h-3 w-3" />
                    {status.ytdlpVersion || "Installed"}
                  </Chip>
                ) : (
                  <Chip size="sm" variant="soft" color="danger">
                    <XCircle className="mr-1 h-3 w-3" />
                    Not Installed
                  </Chip>
                )}
              </div>
              <p className="truncate font-mono text-[11px] text-[var(--muted)]" title={status?.ytdlpPath || status?.managedBinDir}>
                {status?.ytdlpFound
                  ? `${status.ytdlpPath} ${status.ytdlpManaged ? "(managed)" : "(system)"}`
                  : `Managed path: ${status?.managedBinDir || "~/.local/share/gdl/bin"}`}
              </p>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                size="sm"
                variant="primary"
                isPending={installYtdlp.isPending}
                onPress={() => installYtdlp.mutate()}
              >
                <Download className="h-3.5 w-3.5" />
                {status?.ytdlpFound ? "Update yt-dlp" : "Install yt-dlp"}
              </Button>
              <span className="text-[10px] text-[var(--muted)]">
                SHA-256 verified from GitHub
              </span>
            </div>
          </div>

          {/* JavaScript Runtime card (bun -> node -> deno -> QuickJS-NG fallback) */}
          <div className="flex flex-col justify-between gap-3 rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/30 p-4">
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 text-xs font-semibold">
                  <Cpu className="h-3.5 w-3.5 text-[var(--accent)]" />
                  JavaScript Runtime
                </span>
                {runtimeFound ? (
                  <Chip size="sm" variant="soft" color="success">
                    <CheckCircle2 className="mr-1 h-3 w-3" />
                    {runtimeDisplayName}
                    {activeRuntimeVersion ? ` · ${activeRuntimeVersion}` : ""}
                  </Chip>
                ) : (
                  <Chip size="sm" variant="soft" color="warning">
                    <XCircle className="mr-1 h-3 w-3" />
                    Not Installed
                  </Chip>
                )}
              </div>
              <p className="truncate font-mono text-[11px] text-[var(--muted)]" title={activeRuntimePath || status?.managedBinDir}>
                {runtimeFound
                  ? `${activeRuntimePath} ${activeRuntimeManaged ? "(managed)" : "(system)"}`
                  : `Managed path: ${status?.managedBinDir || "~/.local/share/gdl/bin"}`}
              </p>
              <p className="text-[11px] text-[var(--muted)]">
                {runtimeFound && activeRuntime !== "quickjs"
                  ? `Using detected ${runtimeDisplayName} for yt-dlp YouTube/EJS challenges (priority: bun → node → deno → QuickJS).`
                  : runtimeFound
                    ? "Using QuickJS-NG for yt-dlp YouTube/EJS challenges (fallback when bun, node, or deno are not installed)."
                    : "No bun, node, or deno found on PATH — install QuickJS-NG for yt-dlp YouTube/EJS challenges."}
              </p>
            </div>
            {!runtimeFound || activeRuntime === "quickjs" ? (
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  size="sm"
                  variant="primary"
                  isPending={installQuickJS.isPending}
                  onPress={() => installQuickJS.mutate()}
                >
                  <Download className="h-3.5 w-3.5" />
                  {status?.quickjsFound ? "Update QuickJS" : "Install QuickJS"}
                </Button>
                <span className="text-[10px] text-[var(--muted)]">
                  quickjs-ng release from GitHub
                </span>
              </div>
            ) : (
              <span className="text-[10px] text-[var(--muted)]">
                Auto-detected from PATH · QuickJS setup not required
              </span>
            )}
          </div>
        </div>

        {/* Custom Binary Override & Default Split */}
        <div className="grid grid-cols-1 gap-3 border-t border-[var(--separator)] pt-4 sm:grid-cols-3">
          <TextField fullWidth variant="secondary" value={ytdlpPath} onChange={setYtdlpPath}>
            <Label htmlFor="media-ytdlp-path" className="text-xs font-medium text-[var(--muted)]">
              Custom yt-dlp Path (optional)
            </Label>
            <Input
              id="media-ytdlp-path"
              placeholder="Auto-detect / managed"
              className="font-mono text-xs"
            />
          </TextField>

          <TextField fullWidth variant="secondary" value={quickjsPath} onChange={setQuickjsPath}>
            <Label htmlFor="media-quickjs-path" className="text-xs font-medium text-[var(--muted)]">
              Custom QuickJS Path (optional)
            </Label>
            <Input
              id="media-quickjs-path"
              placeholder="Auto-detect / managed"
              className="font-mono text-xs"
            />
          </TextField>

          <TextField fullWidth variant="secondary" value={defaultSplit} onChange={setDefaultSplit}>
            <Label htmlFor="media-default-split" className="text-xs font-medium text-[var(--muted)]">
              Media Stream Split (1–16)
            </Label>
            <Input
              id="media-default-split"
              type="number"
              min={1}
              max={16}
              placeholder="4"
              className="font-mono text-xs"
            />
          </TextField>
        </div>

        <div className="flex items-center justify-between border-t border-[var(--border)] pt-4">
          <span className="text-xs text-[var(--muted)]">
            Conservative split (default 4) avoids YouTube CDN 403 throttling
          </span>
          <Button
            size="sm"
            variant="primary"
            isPending={setMediaConfig.isPending}
            onPress={handleSavePaths}
          >
            <Save className="h-3.5 w-3.5" />
            Save Media Settings
          </Button>
        </div>
      </section>

      {/* Supported Sites Explorer */}
      <section className="gdl-card space-y-3 p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <div className="flex items-center gap-2">
              <Globe className="h-4 w-4 text-[var(--accent)]" />
              <h3 className="text-sm font-semibold">Supported Sites</h3>
              {extractors && (
                <Chip size="sm" variant="soft" color="accent">
                  {extractors.total.toLocaleString()} extractors
                </Chip>
              )}
            </div>
            <p className="mt-0.5 text-xs text-[var(--muted)]">
              Live list read directly from your installed <code className="font-mono">yt-dlp --list-extractors</code>
            </p>
          </div>
          <Button
            size="sm"
            variant="secondary"
            isDisabled={!status?.ytdlpFound}
            onPress={() => setShowSites((v) => !v)}
          >
            {showSites ? "Hide Sites" : "Browse Supported Sites"}
          </Button>
        </div>

        {showSites && status?.ytdlpFound && (
          <div className="space-y-3 pt-1">
            <div className="relative">
              <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--muted)]" />
              <Input
                fullWidth
                variant="secondary"
                value={siteQuery}
                onChange={(e) => setSiteQuery(e.target.value)}
                placeholder="Search sites (e.g. youtube, vimeo, twitch, reddit, soundcloud)…"
                className="pl-8 text-xs"
              />
            </div>

            {extractorsLoading ? (
              <div className="flex items-center justify-center gap-2 py-8 text-xs text-[var(--muted)]">
                <Spinner size="sm" />
                <span>Loading supported extractors…</span>
              </div>
            ) : extractors ? (
              <>
                <div className="text-[11px] text-[var(--muted)]">
                  Showing {extractors.items.length.toLocaleString()} of{" "}
                  {extractors.filtered.toLocaleString()} matching extractors
                  {extractors.filtered !== extractors.total
                    ? ` (${extractors.total.toLocaleString()} total)`
                    : ""}
                </div>
                <div className="max-h-72 overflow-y-auto rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/25 p-3">
                  {extractors.items.length === 0 ? (
                    <div className="py-6 text-center text-xs text-[var(--muted)]">
                      No extractors match &ldquo;{siteQuery}&rdquo;
                    </div>
                  ) : (
                    <div className="flex flex-wrap gap-1.5">
                      {extractors.items.map((name) => (
                        <span
                          key={name}
                          className="rounded-md border border-[var(--border)] bg-[var(--surface)] px-2 py-0.5 font-mono text-[11px] text-[var(--foreground)]"
                        >
                          {name}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              </>
            ) : null}
          </div>
        )}
      </section>
    </div>
  );
}

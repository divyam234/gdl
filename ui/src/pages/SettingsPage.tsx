import { useEffect, useRef, useState } from "react";
import { Link, Outlet, useParams, useRouterState } from "@tanstack/react-router";
import { useStore } from "@tanstack/react-store";
import {
  Button,
  ButtonGroup,
  Chip,
  Input,
  Label,
  ListBox,
  Select,
  TextField,
} from "@heroui/react";
import {
  Check,
  Archive,
  Cpu,
  Database,
  Download,
  Film,
  Gauge,
  Globe,
  HardDrive,
  Magnet,
  Moon,
  Palette,
  Plus,
  Save,
  Server,
  Sun,
  Tag,
  Trash2,
  Upload,
  Webhook,
  Wand2,
  KeyRound,
  Clock,
} from "lucide-react";
import { toast } from "sonner";
import {
  useCategories,
  useDownloadMutations,
  useGlobalOptions,
  useTelemetry,
} from "../hooks/useGdl";
import { parseAria2Conf } from "../lib/format";
import { PALETTES, uiActions, uiStore } from "../store/uiStore";
import { MediaSettingsSection } from "../components/MediaSettingsSection";
import { ExtractSettingsSection } from "../components/ExtractSettingsSection";
import { PackagizerSettingsSection } from "../components/PackagizerSettingsSection";
import { AccountsSettingsSection } from "../components/AccountsSettingsSection";
import { AutomationSettingsSection } from "../components/AutomationSettingsSection";

export type SettingsCategory =
  | "appearance"
  | "categories"
  | "engine"
  | "bittorrent"
  | "media"
  | "extract"
  | "packagizer"
  | "accounts"
  | "automation"
  | "bandwidth"
  | "network"
  | "rpc"
  | "hooks"
  | "disk";

const VALID_CATEGORIES = new Set<SettingsCategory>([
  "appearance",
  "categories",
  "engine",
  "bittorrent",
  "media",
  "extract",
  "packagizer",
  "accounts",
  "automation",
  "bandwidth",
  "network",
  "rpc",
  "hooks",
  "disk",
]);

const CATEGORY_COLOR_PRESETS = [
  "#60a5fa",
  "#34d399",
  "#fbbf24",
  "#f87171",
  "#a78bfa",
  "#2dd4bf",
  "#fb923c",
  "#f472b6",
];

export function isSettingsCategory(value: string): value is SettingsCategory {
  return VALID_CATEGORIES.has(value as SettingsCategory);
}

interface OptionField {
  key: string;
  label: string;
  placeholder: string;
  hint: string;
  choices?: string[];
}

const CATEGORY_FIELDS: Record<
  Exclude<SettingsCategory, "appearance" | "rpc" | "categories" | "media" | "extract" | "packagizer" | "accounts" | "automation">,
  OptionField[]
> = {
  engine: [
    {
      key: "max-connection-per-server",
      label: "Max Connections / Server (-x)",
      placeholder: "16",
      hint: "Unrestricted in gdl (no 16-connection cap)",
    },
    {
      key: "split",
      label: "Default Split (-s)",
      placeholder: "16",
      hint: "Parallel byte-range segments per transfer",
    },
    {
      key: "min-split-size",
      label: "Min Split Size (-k)",
      placeholder: "1M",
      hint: "Dynamic work-stealing activates above min split",
    },
    {
      key: "uri-selector",
      label: "URI Selector (--uri-selector)",
      placeholder: "adaptive",
      hint: "Hedges away from slow mirrors automatically",
      choices: ["adaptive", "feedback", "inorder"],
    },
  ],
  bittorrent: [
    {
      key: "listen-port",
      label: "BitTorrent Listen Port (--listen-port)",
      placeholder: "6881-6999",
      hint: "TCP/UDP port or range for incoming peer & DHT connections",
    },
    {
      key: "bt-max-peers",
      label: "Max Peers per Torrent (--bt-max-peers)",
      placeholder: "80",
      hint: "Maximum simultaneous connected peers per torrent (0 = unlimited)",
    },
    {
      key: "max-overall-upload-limit",
      label: "Global Upload Speed Limit",
      placeholder: "0",
      hint: "0 = unlimited, or e.g. 20M, 500K",
    },
    {
      key: "seed-ratio",
      label: "Seed Ratio (--seed-ratio)",
      placeholder: "1.0",
      hint: "Stop seeding once ratio is reached (0.0 = stop immediately)",
    },
    {
      key: "seed-time",
      label: "Seed Time in Minutes (--seed-time)",
      placeholder: "0",
      hint: "Minimum seeding duration in minutes (0 = disable time limit)",
    },
    {
      key: "enable-dht",
      label: "Distributed Hash Table (DHT)",
      placeholder: "true",
      hint: "BEP 5 trackerless peer discovery over UDP",
      choices: ["true", "false"],
    },
    {
      key: "enable-peer-exchange",
      label: "Peer Exchange (PEX)",
      placeholder: "true",
      hint: "BEP 11 swarm peer sharing between connected peers",
      choices: ["true", "false"],
    },
    {
      key: "bt-enable-lpd",
      label: "Local Peer Discovery (LPD)",
      placeholder: "true",
      hint: "BEP 14 multicast LAN peer discovery",
      choices: ["true", "false"],
    },
    {
      key: "bt-sequential",
      label: "Sequential Piece Download",
      placeholder: "false",
      hint: "Download pieces in order instead of rarest-first (streaming-friendly)",
      choices: ["false", "true"],
    },
  ],
  bandwidth: [
    {
      key: "max-concurrent-downloads",
      label: "Max Concurrent Downloads (-j)",
      placeholder: "5",
      hint: "Maximum simultaneous active transfers",
    },
    {
      key: "max-overall-download-limit",
      label: "Global Speed Limit",
      placeholder: "0",
      hint: "0 = unlimited, or e.g. 50M, 500K",
    },
    {
      key: "max-download-limit",
      label: "Per-Download Speed Limit",
      placeholder: "0",
      hint: "0 = unlimited, or e.g. 10M",
    },
    {
      key: "lowest-speed-limit",
      label: "Lowest Speed Limit",
      placeholder: "0",
      hint: "Close stalled connections below this speed",
    },
  ],
  network: [
    {
      key: "all-proxy",
      label: "HTTP / SOCKS Proxy",
      placeholder: "http://127.0.0.1:8080",
      hint: "Optional global proxy for all transfers",
    },
    {
      key: "user-agent",
      label: "User-Agent",
      placeholder: "gdl/1.0",
      hint: "HTTP User-Agent sent to remote servers",
    },
    {
      key: "connect-timeout",
      label: "Connect Timeout (sec)",
      placeholder: "30",
      hint: "TCP dial timeout in seconds",
    },
    {
      key: "max-tries",
      label: "Max Retries (-m)",
      placeholder: "5",
      hint: "Number of retries on transient failures (0 = infinite)",
    },
  ],
  hooks: [
    {
      key: "on-download-start",
      label: "On Download Start",
      placeholder: "/path/to/on-start.sh",
      hint: "Executed when a transfer enters active state",
    },
    {
      key: "on-download-complete",
      label: "On Download Complete",
      placeholder: "/path/to/on-complete.sh",
      hint: "Executed after completion and checksum verification",
    },
    {
      key: "on-download-error",
      label: "On Download Error",
      placeholder: "/path/to/on-error.sh",
      hint: "Executed when a transfer fails with an exit code",
    },
    {
      key: "on-download-pause",
      label: "On Download Pause",
      placeholder: "/path/to/on-pause.sh",
      hint: "Executed when a transfer is paused",
    },
  ],
  disk: [
    {
      key: "dir",
      label: "Default Download Directory (-d)",
      placeholder: "/home/user/Downloads",
      hint: "Destination directory when -d is omitted",
    },
    {
      key: "file-allocation",
      label: "File Allocation (--file-allocation)",
      placeholder: "falloc",
      hint: "Uses fallocate + serialized 256 KiB writes",
      choices: ["falloc", "none", "prealloc", "trunc"],
    },
    {
      key: "continue",
      label: "Resume Partial Files (-c)",
      placeholder: "true",
      hint: "Resume from .gdl / .aria2 control files",
      choices: ["true", "false"],
    },
    {
      key: "auto-file-renaming",
      label: "Auto File Renaming",
      placeholder: "true",
      hint: "Append .1, .2 if destination already exists",
      choices: ["true", "false"],
    },
  ],
};

const CATEGORIES: Array<{
  id: SettingsCategory;
  label: string;
  icon: typeof Palette;
}> = [
  { id: "appearance", label: "Appearance & Themes", icon: Palette },
  { id: "categories", label: "Categories", icon: Tag },
  { id: "engine", label: "Engine & Conns", icon: Cpu },
  { id: "bittorrent", label: "BitTorrent", icon: Magnet },
  { id: "media", label: "Media Extractor", icon: Film },
  { id: "extract", label: "Archive Extractor", icon: Archive },
  { id: "packagizer", label: "Packagizer Rules", icon: Wand2 },
  { id: "accounts", label: "Accounts & Debrid", icon: KeyRound },
  { id: "bandwidth", label: "Bandwidth & Queue", icon: Gauge },
  { id: "network", label: "Network, TLS & Proxy", icon: Globe },
  { id: "automation", label: "Scheduler, Hooks & Proxies", icon: Clock },
  { id: "rpc", label: "RPC & Auth", icon: Server },
  { id: "hooks", label: "Lifecycle Hooks", icon: Webhook },
  { id: "disk", label: "Resume & Disk", icon: HardDrive },
];

export function SettingsPage() {
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const { saveGlobalOptions, exportConfig } = useDownloadMutations();
  const importRef = useRef<HTMLInputElement>(null);

  const handleExportConf = async () => {
    try {
      const conf = await exportConfig.mutateAsync();
      const blob = new Blob([conf], { type: "text/plain;charset=utf-8" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = "aria2.conf";
      a.click();
      URL.revokeObjectURL(url);
      toast.success("Exported aria2.conf");
    } catch {
      // toast already shown
    }
  };

  const handleImportConf = async (file: File | undefined) => {
    if (!file) return;
    const text = await file.text();
    const parsed = parseAria2Conf(text);
    const count = Object.keys(parsed).length;
    if (count === 0) {
      toast.error("No valid key=value options found in file");
      return;
    }
    await saveGlobalOptions.mutateAsync(parsed);
    toast.success(`Imported ${count} options from ${file.name}`);
  };

  return (
    <div className="space-y-5">
      {/* Header with aria2.conf Import/Export */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-lg font-semibold text-[var(--foreground)]">
            Settings & Profiles
          </h1>
          <p className="text-xs text-[var(--muted)]">
            Customize themes, categories, engine defaults, lifecycle hooks, and aria2.conf profiles
          </p>
        </div>

        <div className="flex items-center gap-2">
          <Button
            size="sm"
            variant="secondary"
            onPress={() => importRef.current?.click()}
          >
            <Upload className="h-3.5 w-3.5" />
            Import aria2.conf
          </Button>
          <input
            ref={importRef}
            type="file"
            accept=".conf,.txt"
            className="hidden"
            onChange={(e) => {
              void handleImportConf(e.target.files?.[0]);
              e.target.value = "";
            }}
          />
          <Button
            size="sm"
            variant="secondary"
            isPending={exportConfig.isPending}
            onPress={() => void handleExportConf()}
          >
            <Download className="h-3.5 w-3.5" />
            Export aria2.conf
          </Button>
        </div>
      </div>

      {/* Categorized Layout (Wireframe Screen 6) */}
      <div className="grid grid-cols-1 gap-5 md:grid-cols-[220px_1fr]">
        {/* Left Category Rail */}
        <nav
          className="gdl-card flex flex-row gap-1 overflow-x-auto p-2 md:flex-col md:self-start"
          aria-label="Settings categories"
        >
          {CATEGORIES.map((cat) => {
            const Icon = cat.icon;
            const active = pathname === `/settings/${cat.id}`;
            return (
              <Link
                key={cat.id}
                to="/settings/$section"
                params={{ section: cat.id }}
                className={`flex shrink-0 items-center gap-2.5 rounded-xl px-3 py-2 text-xs font-medium transition-colors ${
                  active
                    ? "bg-[var(--accent)]/15 text-[var(--accent)]"
                    : "text-[var(--muted)] hover:bg-[var(--surface-secondary)] hover:text-[var(--foreground)]"
                }`}
              >
                <Icon className="h-4 w-4 shrink-0" />
                {cat.label}
              </Link>
            );
          })}
        </nav>

        {/* Right Form Pane (routed child) */}
        <div className="min-w-0">
          <Outlet />
        </div>
      </div>
    </div>
  );
}

export function SettingsSectionPage() {
  const { section } = useParams({ from: "/settings/$section" });
  const activeCat: SettingsCategory = isSettingsCategory(section)
    ? section
    : "appearance";

  const palette = useStore(uiStore, (s) => s.palette);
  const mode = useStore(uiStore, (s) => s.mode);
  const storedRpcUrl = useStore(uiStore, (s) => s.rpcUrl);
  const storedRpcSecret = useStore(uiStore, (s) => s.rpcSecret);

  const { data: globalOpts } = useGlobalOptions();
  const { data: categories = [] } = useCategories();
  const { data: telemetry } = useTelemetry();
  const { saveGlobalOptions, saveCategory, deleteCategory } = useDownloadMutations();

  const [rpcUrl, setRpcUrl] = useState(storedRpcUrl);
  const [rpcSecret, setRpcSecret] = useState(storedRpcSecret);
  const [formOpts, setFormOpts] = useState<Record<string, string>>({});
  const [catName, setCatName] = useState("");
  const [catDir, setCatDir] = useState("");
  const [catColor, setCatColor] = useState(CATEGORY_COLOR_PRESETS[0]!);
  const [catExts, setCatExts] = useState("");

  useEffect(() => {
    if (globalOpts) {
      setFormOpts((prev) => ({ ...prev, ...globalOpts }));
    }
  }, [globalOpts]);

  const handleSaveRpc = () => {
    uiActions.setRpcConfig(rpcUrl, rpcSecret);
    toast.success("RPC connection settings saved");
  };

  const handleSaveCategoryItem = () => {
    const name = catName.trim();
    if (!name) {
      toast.error("Category name is required");
      return;
    }
    const extensions = catExts
      .split(/[\s,;]+/)
      .map((s) => s.trim().replace(/^\*?\./, "").toLowerCase())
      .filter(Boolean);
    saveCategory.mutate(
      {
        name,
        dir: catDir.trim() || undefined,
        color: catColor.trim() || undefined,
        extensions: extensions.length > 0 ? extensions : undefined,
      },
      {
        onSuccess: () => {
          setCatName("");
          setCatDir("");
          setCatExts("");
        },
      },
    );
  };

  const handleSaveCategory = (cat: keyof typeof CATEGORY_FIELDS) => {
    const payload: Record<string, string> = {};
    for (const f of CATEGORY_FIELDS[cat]) {
      const val = formOpts[f.key];
      if (val !== undefined && val.trim() !== "") {
        payload[f.key] = val.trim();
      }
    }
    saveGlobalOptions.mutate(payload);
  };

  return (
    <>

          {activeCat === "appearance" && (
            <section className="gdl-card space-y-4 p-5">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <h2 className="text-sm font-semibold">Appearance & Custom Theme</h2>
                  <p className="text-xs text-[var(--muted)]">
                    4 bespoke token systems with full dark & light mode support
                  </p>
                </div>

                <ButtonGroup size="sm" variant="secondary">
                  <Button
                    variant={mode === "dark" ? "primary" : "secondary"}
                    onPress={() => uiActions.setMode("dark")}
                  >
                    <Moon className="h-3.5 w-3.5" />
                    Dark
                  </Button>
                  <Button
                    variant={mode === "light" ? "primary" : "secondary"}
                    onPress={() => uiActions.setMode("light")}
                  >
                    <Sun className="h-3.5 w-3.5" />
                    Light
                  </Button>
                </ButtonGroup>
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                {PALETTES.map((p) => {
                  const active = palette === p.id;
                  const swatches = mode === "dark" ? p.darkSwatches : p.lightSwatches;
                  return (
                    <Button
                      key={p.id}
                      variant="ghost"
                      onPress={() => uiActions.setPalette(p.id)}
                      className={`flex h-auto w-full flex-col items-stretch justify-start gap-3 whitespace-normal rounded-xl border p-4 text-left transition-all ${
                        active
                          ? "border-[var(--accent)] bg-[var(--accent)]/8 ring-1 ring-[var(--accent)]"
                          : "border-[var(--border)] bg-[var(--surface-secondary)]/40 hover:border-[var(--accent)]/50"
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex items-center gap-2">
                          <span className="text-sm font-semibold text-[var(--foreground)]">
                            {p.name}
                          </span>
                          {p.id === "obsidian" && (
                            <Chip size="sm" variant="soft" color="accent">
                              Default
                            </Chip>
                          )}
                        </div>
                        {active && <Check className="h-4 w-4 text-[var(--accent)]" />}
                      </div>
                      <p className="text-xs text-[var(--muted)]">{p.tagline}</p>
                      <div className="flex items-center gap-2">
                        {swatches.map((hex, idx) => (
                          <span
                            key={idx}
                            className="h-6 flex-1 rounded-md border border-black/15"
                            style={{ backgroundColor: hex }}
                            title={hex}
                          />
                        ))}
                      </div>
                    </Button>
                  );
                })}
              </div>
            </section>
          )}

          {activeCat === "categories" && (
            <section className="gdl-card space-y-5 p-5">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <h2 className="text-sm font-semibold">Download Categories</h2>
                  <p className="text-xs text-[var(--muted)]">
                    Organize downloads with optional default save directories and color accents
                  </p>
                </div>
                {telemetry?.persistenceMode && (
                  <Chip
                    size="sm"
                    variant="soft"
                    color={telemetry.persistenceMode === "sqlite" ? "success" : "warning"}
                    className="font-mono text-[11px]"
                  >
                    <span className="inline-flex items-center gap-1">
                      <Database className="h-3 w-3" />
                      {telemetry.persistenceMode === "sqlite"
                        ? "SQLite Persistent"
                        : "In-Memory (--no-persist)"}
                    </span>
                  </Chip>
                )}
              </div>

              <div className="rounded-xl border border-[var(--border)] bg-[var(--surface-secondary)]/40 p-4 space-y-3">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <TextField
                    fullWidth
                    variant="secondary"
                    value={catName}
                    onChange={setCatName}
                  >
                    <Label htmlFor="cat-name" className="text-xs font-medium text-[var(--muted)]">
                      Category Name
                    </Label>
                    <Input
                      id="cat-name"
                      placeholder="e.g. ISOs, Media, Archives"
                      className="text-xs"
                    />
                  </TextField>

                  <TextField
                    fullWidth
                    variant="secondary"
                    value={catDir}
                    onChange={setCatDir}
                  >
                    <Label htmlFor="cat-dir" className="text-xs font-medium text-[var(--muted)]">
                      Default Directory (optional)
                    </Label>
                    <Input
                      id="cat-dir"
                      placeholder="/downloads/isos"
                      className="font-mono text-xs"
                    />
                  </TextField>

                  <TextField
                    fullWidth
                    variant="secondary"
                    value={catExts}
                    onChange={setCatExts}
                    className="sm:col-span-2"
                  >
                    <Label htmlFor="cat-exts" className="text-xs font-medium text-[var(--muted)]">
                      Auto-match Extensions (comma or space separated)
                    </Label>
                    <Input
                      id="cat-exts"
                      placeholder="zip, rar, 7z, tar, gz"
                      className="font-mono text-xs"
                    />
                  </TextField>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="flex items-center gap-2">
                    <span className="text-xs font-medium text-[var(--muted)]">Accent:</span>
                    <div className="flex items-center gap-1.5">
                      {CATEGORY_COLOR_PRESETS.map((hex) => (
                        <Button
                          key={hex}
                          isIconOnly
                          variant="ghost"
                          onPress={() => setCatColor(hex)}
                          aria-label={`Select color ${hex}`}
                          className={`h-5 w-5 min-w-0 rounded-full border p-0 transition-transform ${
                            catColor === hex
                              ? "scale-110 ring-2 ring-[var(--accent)] ring-offset-1 ring-offset-[var(--surface)]"
                              : "border-black/20 hover:scale-105"
                          }`}
                          style={{ backgroundColor: hex }}
                        />
                      ))}
                    </div>
                  </div>

                  <Button
                    size="sm"
                    variant="primary"
                    isPending={saveCategory.isPending}
                    onPress={handleSaveCategoryItem}
                  >
                    <Plus className="h-3.5 w-3.5" />
                    Save Category
                  </Button>
                </div>
              </div>

              {categories.length === 0 ? (
                <div className="rounded-xl border border-dashed border-[var(--border)] px-4 py-8 text-center text-xs text-[var(--muted)]">
                  No categories yet. Create one above to assign default folders and filter queues.
                </div>
              ) : (
                <div className="divide-y divide-[var(--separator)] rounded-xl border border-[var(--border)]">
                  {categories.map((cat) => (
                    <div
                      key={cat.name}
                      className="flex items-start justify-between gap-3 px-4 py-3"
                    >
                      <div className="flex min-w-0 flex-1 items-start gap-2.5">
                        <span
                          className="mt-1 h-3 w-3 shrink-0 rounded-full"
                          style={{ backgroundColor: cat.color || "var(--accent)" }}
                        />
                        <div className="min-w-0 flex-1">
                          <div className="text-xs font-semibold text-[var(--foreground)]">
                            {cat.name}
                          </div>
                          <div className="truncate font-mono text-[11px] text-[var(--muted)]">
                            {cat.dir || "Uses default download directory"}
                          </div>
                          {cat.extensions && cat.extensions.length > 0 && (
                            <div className="mt-1 flex flex-wrap gap-1">
                              {cat.extensions.map((ext) => (
                                <span
                                  key={ext}
                                  className="rounded-md bg-[var(--surface-secondary)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--muted)]"
                                >
                                  .{ext}
                                </span>
                              ))}
                            </div>
                          )}
                        </div>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <Button
                          size="sm"
                          variant="ghost"
                          onPress={() => {
                            setCatName(cat.name);
                            setCatDir(cat.dir ?? "");
                            setCatExts((cat.extensions ?? []).join(", "));
                            if (cat.color) setCatColor(cat.color);
                          }}
                        >
                          Edit
                        </Button>
                        <Button
                          isIconOnly
                          size="sm"
                          variant="ghost"
                          aria-label={`Delete category ${cat.name}`}
                          onPress={() => deleteCategory.mutate(cat.name)}
                        >
                          <Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />
                        </Button>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </section>
          )}

          {activeCat === "rpc" && (
            <section className="gdl-card space-y-4 p-5">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <h2 className="text-sm font-semibold">JSON-RPC &amp; Authentication</h2>
                  <p className="text-xs text-[var(--muted)]">
                    Defaults to same-origin <code className="font-mono">/jsonrpc</code> when served by <code className="font-mono">gdl --enable-rpc</code>
                  </p>
                </div>
                {telemetry?.persistenceMode && (
                  <Chip
                    size="sm"
                    variant="soft"
                    color={telemetry.persistenceMode === "sqlite" ? "success" : "warning"}
                    className="font-mono text-[11px]"
                  >
                    <span className="inline-flex items-center gap-1">
                      <Database className="h-3 w-3" />
                      {telemetry.persistenceMode === "sqlite"
                        ? "SQLite Persistent"
                        : "In-Memory (--no-persist)"}
                    </span>
                  </Chip>
                )}
              </div>

              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <TextField fullWidth variant="secondary" value={rpcUrl} onChange={setRpcUrl}>
                  <Label htmlFor="rpc-url" className="text-xs font-medium text-[var(--muted)]">
                    RPC URL
                  </Label>
                  <Input id="rpc-url" placeholder="/jsonrpc" className="font-mono text-xs" />
                </TextField>

                <TextField fullWidth variant="secondary" value={rpcSecret} onChange={setRpcSecret}>
                  <Label htmlFor="rpc-secret" className="text-xs font-medium text-[var(--muted)]">
                    RPC Secret (<code className="font-mono">--rpc-secret</code>)
                  </Label>
                  <Input
                    id="rpc-secret"
                    type="password"
                    placeholder="Optional secret token"
                    className="font-mono text-xs"
                  />
                </TextField>
              </div>

              <div className="flex justify-end border-t border-[var(--border)] pt-4">
                <Button size="sm" variant="primary" onPress={handleSaveRpc}>
                  <Save className="h-3.5 w-3.5" />
                  Save Connection
                </Button>
              </div>
            </section>
          )}

          {activeCat === "media" && <MediaSettingsSection />}

          {activeCat === "extract" && <ExtractSettingsSection />}

          {activeCat === "packagizer" && <PackagizerSettingsSection />}

          {activeCat === "accounts" && <AccountsSettingsSection />}

          {activeCat === "automation" && <AutomationSettingsSection />}

          {activeCat !== "appearance" && activeCat !== "rpc" && activeCat !== "categories" && activeCat !== "media" && activeCat !== "extract" && activeCat !== "packagizer" && activeCat !== "accounts" && activeCat !== "automation" && (
            <section className="gdl-card space-y-4 p-5">
              <div>
                <h2 className="text-sm font-semibold">
                  {CATEGORIES.find((c) => c.id === activeCat)?.label}
                </h2>
                <p className="text-xs text-[var(--muted)]">
                  Changes apply live via <code className="font-mono">gdl.changeGlobalOption</code>
                </p>
              </div>

              <div className="divide-y divide-[var(--separator)]">
                {CATEGORY_FIELDS[activeCat].map((field) => (
                  <div
                    key={field.key}
                    className="flex flex-col gap-2 py-3.5 first:pt-0 sm:flex-row sm:items-center sm:justify-between"
                  >
                    <div className="min-w-0 pr-4">
                      <Label
                        htmlFor={`opt-${field.key}`}
                        className="block text-xs font-semibold text-[var(--foreground)]"
                      >
                        {field.label}
                      </Label>
                      <p className="mt-0.5 text-[11px] text-[var(--muted)]">
                        {field.hint}
                      </p>
                    </div>
                    <div className="w-full shrink-0 sm:w-56">
                      {field.choices ? (
                        <Select
                          fullWidth
                          variant="secondary"
                          aria-label={field.label}
                          value={formOpts[field.key] ?? field.placeholder}
                          onChange={(val) => {
                            if (val != null) {
                              setFormOpts((prev) => ({
                                ...prev,
                                [field.key]: String(val),
                              }));
                            }
                          }}
                        >
                          <Select.Trigger id={`opt-${field.key}`} className="font-mono text-xs">
                            <Select.Value />
                            <Select.Indicator />
                          </Select.Trigger>
                          <Select.Popover>
                            <ListBox>
                              {field.choices.map((c) => (
                                <ListBox.Item key={c} id={c} textValue={c} className="font-mono text-xs">
                                  {c}
                                  <ListBox.ItemIndicator />
                                </ListBox.Item>
                              ))}
                            </ListBox>
                          </Select.Popover>
                        </Select>
                      ) : (
                        <Input
                          id={`opt-${field.key}`}
                          fullWidth
                          variant="secondary"
                          aria-label={field.label}
                          value={formOpts[field.key] ?? ""}
                          onChange={(e) =>
                            setFormOpts((prev) => ({
                              ...prev,
                              [field.key]: e.target.value,
                            }))
                          }
                          placeholder={field.placeholder}
                          className="font-mono text-xs"
                        />
                      )}
                    </div>
                  </div>
                ))}
              </div>

              <div className="flex items-center justify-between border-t border-[var(--border)] pt-4">
                <span className="text-xs text-[var(--muted)]">
                  Changes apply live via gdl.changeGlobalOption
                </span>
                <Button
                  size="sm"
                  variant="primary"
                  isPending={saveGlobalOptions.isPending}
                  onPress={() => handleSaveCategory(activeCat)}
                >
                  <Save className="h-3.5 w-3.5" />
                  Apply Live
                </Button>
              </div>
            </section>
          )}
    </>
  );
}

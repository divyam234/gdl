import { Store } from "@tanstack/react-store";

export type PaletteId = "obsidian" | "pine" | "graphite" | "abyssal";
export type ThemeMode = "dark" | "light";

export interface PaletteMeta {
  id: PaletteId;
  name: string;
  tagline: string;
  darkSwatches: [string, string, string, string];
  lightSwatches: [string, string, string, string];
}

export const PALETTES: PaletteMeta[] = [
  {
    id: "obsidian",
    name: "Obsidian & Glacial Sky",
    tagline: "Crisp obsidian dark with cool glacial blue accents",
    darkSwatches: ["#0B0D11", "#12161D", "#60A5FA", "#34D399"],
    lightSwatches: ["#F4F6F9", "#FFFFFF", "#2563EB", "#059669"],
  },
  {
    id: "pine",
    name: "Midnight Pine & Brushed Copper",
    tagline: "Deep forest charcoal with phosphor emerald and warm copper",
    darkSwatches: ["#0A0F0D", "#111916", "#4ADE80", "#E59F52"],
    lightSwatches: ["#F3F7F4", "#FFFFFF", "#0F6A4A", "#B45309"],
  },
  {
    id: "graphite",
    name: "Graphite & Signal Iris",
    tagline: "Neutral studio graphite with crisp iris violet and sky",
    darkSwatches: ["#0C0C0F", "#141419", "#8B8DF8", "#38BDF8"],
    lightSwatches: ["#F6F6F9", "#FFFFFF", "#4F46E5", "#0284C7"],
  },
  {
    id: "abyssal",
    name: "Abyssal Slate & Sea Teal",
    tagline: "Deep maritime slate with luminous seafoam teal",
    darkSwatches: ["#071117", "#0D1B24", "#2DD4BF", "#7DD3FC"],
    lightSwatches: ["#F2F6F8", "#FFFFFF", "#0F766E", "#0369A1"],
  },
];

export interface SpeedSample {
  ts: number;
  speed: number;
  conns: number;
}

export interface EngineEvent {
  id: number;
  ts: string;
  tag: "QUEUE" | "STATE" | "OPT" | "RPC" | "MEM";
  message: string;
}

export interface DeleteModalTarget {
  gid: string;
  filename: string;
  status: string;
  path?: string;
  fileMissing?: boolean;
  isTorrent?: boolean;
  onDeleted?: () => void;
}

export interface UIState {
  palette: PaletteId;
  mode: ThemeMode;
  rpcUrl: string;
  rpcSecret: string;
  sidebarCollapsed: boolean;
  addModalOpen: boolean;
  deleteTarget: DeleteModalTarget | null;
  searchQuery: string;
  speedHistory: SpeedSample[];
  engineEvents: EngineEvent[];
}

const STORAGE_KEY = "gdl.ui.prefs.v1";
let eventSeq = 1;

function formatClock(d = new Date()): string {
  return d.toTimeString().slice(0, 8);
}

function loadPersisted(): Partial<
  Pick<UIState, "palette" | "mode" | "rpcUrl" | "rpcSecret" | "sidebarCollapsed">
> {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    const validPalettes: PaletteId[] = ["obsidian", "pine", "graphite", "abyssal"];
    const validModes: ThemeMode[] = ["dark", "light"];
    return {
      palette: validPalettes.includes(parsed.palette as PaletteId)
        ? (parsed.palette as PaletteId)
        : "obsidian",
      mode: validModes.includes(parsed.mode as ThemeMode)
        ? (parsed.mode as ThemeMode)
        : "dark",
      rpcUrl: typeof parsed.rpcUrl === "string" && parsed.rpcUrl.trim() ? parsed.rpcUrl : "/jsonrpc",
      rpcSecret: typeof parsed.rpcSecret === "string" ? parsed.rpcSecret : "",
      sidebarCollapsed: parsed.sidebarCollapsed === true,
    };
  } catch {
    return {};
  }
}

function savePersisted(state: UIState) {
  try {
    localStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({
        palette: state.palette,
        mode: state.mode,
        rpcUrl: state.rpcUrl,
        rpcSecret: state.rpcSecret,
        sidebarCollapsed: state.sidebarCollapsed,
      }),
    );
  } catch {
    // ignore storage quota errors
  }
}

export function applyThemeToDom(palette: PaletteId, mode: ThemeMode) {
  const root = document.documentElement;
  root.setAttribute("data-palette", palette);
  root.setAttribute("data-theme", mode);
  root.classList.toggle("dark", mode === "dark");
  root.classList.toggle("light", mode === "light");
}

const initial = loadPersisted();

export const uiStore = new Store<UIState>({
  palette: initial.palette ?? "obsidian",
  mode: initial.mode ?? "dark",
  rpcUrl: initial.rpcUrl ?? "/jsonrpc",
  rpcSecret: initial.rpcSecret ?? "",
  sidebarCollapsed: initial.sidebarCollapsed ?? false,
  addModalOpen: false,
  deleteTarget: null,
  searchQuery: "",
  speedHistory: [],
  engineEvents: [
    {
      id: eventSeq++,
      ts: formatClock(),
      tag: "RPC",
      message: `Connected to ${initial.rpcUrl ?? "/jsonrpc"}`,
    },
  ],
});

applyThemeToDom(uiStore.state.palette, uiStore.state.mode);

export const uiActions = {
  setPalette(palette: PaletteId) {
    uiStore.setState((prev) => {
      const next = { ...prev, palette };
      applyThemeToDom(next.palette, next.mode);
      savePersisted(next);
      return next;
    });
  },
  setMode(mode: ThemeMode) {
    uiStore.setState((prev) => {
      const next = { ...prev, mode };
      applyThemeToDom(next.palette, next.mode);
      savePersisted(next);
      return next;
    });
  },
  toggleMode() {
    uiActions.setMode(uiStore.state.mode === "dark" ? "light" : "dark");
  },
  setSidebarCollapsed(sidebarCollapsed: boolean) {
    uiStore.setState((prev) => {
      const next = { ...prev, sidebarCollapsed };
      savePersisted(next);
      return next;
    });
  },
  toggleSidebar() {
    uiActions.setSidebarCollapsed(!uiStore.state.sidebarCollapsed);
  },
  setRpcConfig(rpcUrl: string, rpcSecret: string) {
    uiStore.setState((prev) => {
      const next = { ...prev, rpcUrl: rpcUrl.trim() || "/jsonrpc", rpcSecret };
      savePersisted(next);
      return next;
    });
    uiActions.pushEngineEvent("RPC", `Endpoint updated to ${rpcUrl.trim() || "/jsonrpc"}`);
  },
  setAddModalOpen(open: boolean) {
    uiStore.setState((prev) => ({ ...prev, addModalOpen: open }));
  },
  openDeleteModal(target: DeleteModalTarget) {
    uiStore.setState((prev) => ({ ...prev, deleteTarget: target }));
  },
  closeDeleteModal() {
    uiStore.setState((prev) => ({ ...prev, deleteTarget: null }));
  },
  setSearchQuery(searchQuery: string) {
    uiStore.setState((prev) => ({ ...prev, searchQuery }));
  },
  pushSpeedSample(speed: number, conns: number) {
    uiStore.setState((prev) => {
      const sample: SpeedSample = { ts: Date.now(), speed, conns };
      const nextHistory = [...prev.speedHistory, sample].slice(-60);
      return { ...prev, speedHistory: nextHistory };
    });
  },
  pushEngineEvent(tag: EngineEvent["tag"], message: string) {
    uiStore.setState((prev) => {
      const nextEvents: EngineEvent[] = [
        { id: eventSeq++, ts: formatClock(), tag, message },
        ...prev.engineEvents,
      ].slice(0, 40);
      return { ...prev, engineEvents: nextEvents };
    });
  },
};

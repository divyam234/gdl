import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link, useRouterState } from "@tanstack/react-router";
import { useStore } from "@tanstack/react-store";
import {
  Button,
  Chip,
  cn,
  Disclosure,
  Kbd,
  Modal,
  SearchField,
  Separator,
  Tooltip,
} from "@heroui/react";
import {
  Activity,
  ChevronLeft,
  ChevronRight,
  Clock,
  Cpu,
  Database,
  Download,
  History,
  Link2,
  Menu,
  Moon,
  Plus,
  Settings,
  Sun,
  Tag,
  X,
  Zap,
} from "lucide-react";
import { useCategories, useTelemetry } from "../hooks/useGdl";
import { formatBytes, formatSpeed } from "../lib/format";
import { PALETTES, uiActions, uiStore } from "../store/uiStore";
import { AddDownloadModal } from "./AddDownloadModal";
import { DeleteDownloadModal } from "./DeleteDownloadModal";

const DESKTOP_BREAKPOINT = 1024;

interface AppShellProps {
  children: ReactNode;
}

interface SidebarProps {
  collapsed: boolean;
  mobile?: boolean;
  onNavigate?: () => void;
  onClose?: () => void;
}

function Sidebar({ collapsed, mobile, onNavigate, onClose }: SidebarProps) {
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const palette = useStore(uiStore, (s) => s.palette);
  const mode = useStore(uiStore, (s) => s.mode);
  const { data: telemetry, isError: rpcOffline } = useTelemetry();
  const { data: categories = [] } = useCategories();
  const [categoriesOpen, setCategoriesOpen] = useState(true);

  const isCompact = collapsed && !mobile;
  const activeCategoryName = pathname.startsWith("/categories/")
    ? decodeURIComponent(pathname.slice("/categories/".length))
    : null;

  const navItems = [
    {
      to: "/" as const,
      label: "Active",
      icon: Download,
      badge: telemetry?.numActive ?? 0,
    },
    {
      to: "/waiting" as const,
      label: "Waiting",
      icon: Clock,
      badge: telemetry?.numWaiting ?? 0,
    },
    {
      to: "/history" as const,
      label: "History",
      icon: History,
      badge: telemetry?.numStopped ?? 0,
    },
    {
      to: "/linkgrabber" as const,
      label: "LinkGrabber",
      icon: Link2,
      badge: null,
    },
    {
      to: "/telemetry" as const,
      label: "Telemetry",
      icon: Activity,
      badge: null,
    },
    {
      to: "/settings" as const,
      label: "Settings",
      icon: Settings,
      badge: null,
    },
  ];

  return (
    <aside
      className={cn(
        "flex h-full shrink-0 flex-col overflow-hidden border-r border-[var(--border)] bg-[var(--surface)]",
        !mobile && "transition-[width] duration-200 ease-out",
        mobile ? "w-[min(19rem,86vw)] shadow-2xl" : collapsed ? "w-16" : "w-64",
      )}
    >
      {/* Brand Header */}
      <div
        className={cn(
          "flex h-16 shrink-0 items-center",
          isCompact ? "justify-center px-3" : "justify-between gap-2 px-4",
        )}
      >
        <Link
          to="/"
          onClick={() => onNavigate?.()}
          className="flex min-w-0 items-center gap-2.5 transition-opacity hover:opacity-85"
        >
          <div className="flex size-9 shrink-0 items-center justify-center rounded-xl bg-[var(--accent)] text-[var(--accent-foreground)] shadow-sm">
            <Zap className="size-4" />
          </div>
          <div
            className={cn(
              "min-w-0 overflow-hidden whitespace-nowrap transition-[max-width,opacity] duration-200",
              isCompact ? "max-w-0 opacity-0" : "max-w-40 flex-1 opacity-100",
            )}
          >
            <div className="text-sm font-bold tracking-tight">gdl</div>
            <div className="text-[11px] text-[var(--muted)]">
              HTTP &amp; BitTorrent Engine
            </div>
          </div>
        </Link>

        {!isCompact && (
          <div className="flex shrink-0 items-center gap-1.5">
            <span
              title={rpcOffline ? "RPC Offline" : "RPC Connected"}
              className={cn(
                "size-2.5 rounded-full",
                rpcOffline ? "bg-[var(--danger)]" : "bg-[var(--success)]",
              )}
            />
            {mobile && onClose && (
              <Button
                isIconOnly
                size="sm"
                variant="ghost"
                className="size-9 rounded-xl"
                onPress={onClose}
                aria-label="Close navigation"
              >
                <X className="size-4" />
              </Button>
            )}
          </div>
        )}
      </div>

      <Separator className="mx-3 w-auto" />

      {/* Primary CTA */}
      <div className={cn("shrink-0 py-3", isCompact ? "px-3" : "px-3.5")}>
        {isCompact ? (
          <Tooltip delay={200}>
            <Button
              isIconOnly
              variant="primary"
              aria-label="New Download"
              className="h-10 w-full rounded-full"
              onPress={() => uiActions.setAddModalOpen(true)}
            >
              <Plus className="size-4" />
            </Button>
            <Tooltip.Content placement="right">New Download (N)</Tooltip.Content>
          </Tooltip>
        ) : (
          <Button
            variant="primary"
            className="h-10 w-full justify-center rounded-full font-medium"
            onPress={() => {
              onNavigate?.();
              uiActions.setAddModalOpen(true);
            }}
          >
            <Plus className="size-4 shrink-0" />
            <span className="whitespace-nowrap">New Download</span>
            {!mobile && (
              <Kbd className="ml-auto bg-black/15 text-[10px] text-current">N</Kbd>
            )}
          </Button>
        )}
      </div>

      {/* Navigation */}
      <nav
        className="flex-1 space-y-1 overflow-y-auto px-3 pb-3"
        aria-label="Main navigation"
      >
        {navItems.map((item) => {
          const Icon = item.icon;
          const active =
            item.to === "/"
              ? pathname === "/"
              : pathname === item.to || pathname.startsWith(`${item.to}/`);

          if (isCompact) {
            return (
              <Tooltip key={item.to} delay={200}>
                <Link
                  to={item.to}
                  aria-label={item.label}
                  aria-current={active ? "page" : undefined}
                  onClick={() => onNavigate?.()}
                  className={cn(
                    "relative flex h-10 w-full items-center justify-center rounded-full transition-colors",
                    active
                      ? "bg-[var(--accent)]/14 text-[var(--accent)]"
                      : "text-[var(--muted)] hover:bg-[var(--surface-secondary)] hover:text-[var(--foreground)]",
                  )}
                >
                  <Icon className="size-4 shrink-0" />
                  {item.badge !== null && item.badge > 0 && (
                    <span className="absolute top-1.5 right-2 size-1.5 rounded-full bg-[var(--accent)]" />
                  )}
                </Link>
                <Tooltip.Content placement="right">
                  {item.label}
                  {item.badge !== null && item.badge > 0 ? ` (${item.badge})` : ""}
                </Tooltip.Content>
              </Tooltip>
            );
          }

          return (
            <Link
              key={item.to}
              to={item.to}
              aria-current={active ? "page" : undefined}
              onClick={() => onNavigate?.()}
              className={cn(
                "flex h-10 items-center justify-between rounded-full px-3 text-sm font-medium transition-colors",
                active
                  ? "bg-[var(--accent)]/14 text-[var(--accent)]"
                  : "text-[var(--muted)] hover:bg-[var(--surface-secondary)] hover:text-[var(--foreground)]",
              )}
            >
              <span className="flex min-w-0 items-center gap-2.5">
                <Icon className="size-4 shrink-0" />
                <span className="truncate whitespace-nowrap">{item.label}</span>
              </span>
              {item.badge !== null && item.badge > 0 && (
                <span
                  className={cn(
                    "shrink-0 rounded-full px-2 py-0.5 font-mono text-[11px] tabular-nums",
                    active
                      ? "bg-[var(--accent)] text-[var(--accent-foreground)]"
                      : "bg-[var(--surface-secondary)] text-[var(--muted)]",
                  )}
                >
                  {item.badge}
                </span>
              )}
            </Link>
          );
        })}

        {categories.length > 0 &&
          (isCompact ? (
            <Tooltip delay={200}>
              <button
                type="button"
                aria-label="Categories"
                onClick={() => {
                  uiActions.setSidebarCollapsed(false);
                  setCategoriesOpen(true);
                }}
                className={cn(
                  "relative flex h-10 w-full items-center justify-center rounded-full transition-colors",
                  activeCategoryName !== null
                    ? "bg-[var(--accent)]/14 text-[var(--accent)]"
                    : "text-[var(--muted)] hover:bg-[var(--surface-secondary)] hover:text-[var(--foreground)]",
                )}
              >
                <Tag className="size-4 shrink-0" />
                {activeCategoryName !== null && (
                  <span className="absolute top-1.5 right-2 size-1.5 rounded-full bg-[var(--accent)]" />
                )}
              </button>
              <Tooltip.Content placement="right">
                {activeCategoryName !== null
                  ? `Categories · ${activeCategoryName}`
                  : `Categories (${categories.length})`}
              </Tooltip.Content>
            </Tooltip>
          ) : (
            <Disclosure
              isExpanded={categoriesOpen}
              onExpandedChange={setCategoriesOpen}
              className="min-w-0 pt-1"
            >
              <Disclosure.Heading>
                <Disclosure.Trigger
                  className={cn(
                    "flex h-10 w-full items-center justify-start gap-2.5 rounded-full px-3 text-sm font-medium transition-colors",
                    activeCategoryName !== null
                      ? "bg-[var(--accent)]/14 text-[var(--accent)]"
                      : "text-[var(--muted)] hover:bg-[var(--surface-secondary)] hover:text-[var(--foreground)]",
                  )}
                >
                  <Tag className="size-4 shrink-0" />
                  <span className="flex-1 truncate whitespace-nowrap text-left">
                    Categories
                  </span>
                  <Disclosure.Indicator className="size-4 shrink-0" />
                </Disclosure.Trigger>
              </Disclosure.Heading>
              <Disclosure.Content>
                <Disclosure.Body className="ml-5 mt-1 space-y-0.5 border-l border-[var(--border)] pl-2">
                  {categories.map((cat) => {
                    const activeCat = activeCategoryName === cat.name;
                    return (
                      <Link
                        key={cat.name}
                        to="/categories/$name"
                        params={{ name: cat.name }}
                        aria-current={activeCat ? "page" : undefined}
                        onClick={() => onNavigate?.()}
                        className={cn(
                          "flex h-8 w-full items-center gap-2 rounded-lg px-2.5 text-left text-xs transition-colors",
                          activeCat
                            ? "bg-[var(--accent)]/12 font-medium text-[var(--accent)]"
                            : "text-[var(--muted)] hover:bg-[var(--surface-secondary)] hover:text-[var(--foreground)]",
                        )}
                      >
                        <span
                          className="size-2 shrink-0 rounded-full"
                          style={{ backgroundColor: cat.color || "var(--accent)" }}
                        />
                        <span className="truncate">{cat.name}</span>
                      </Link>
                    );
                  })}
                </Disclosure.Body>
              </Disclosure.Content>
            </Disclosure>
          ))}
      </nav>

      {/* Live Engine Footnote + Quick Palette Bar */}
      <div
        className={cn(
          "mt-auto shrink-0 border-t border-[var(--border)]",
          isCompact ? "flex flex-col items-center gap-2 px-2 py-3" : "space-y-3 p-3.5",
        )}
      >
        {isCompact ? (
          <>
            <Tooltip delay={200}>
              <Button
                isIconOnly
                size="sm"
                variant="ghost"
                className="size-9 rounded-full"
                aria-label="Toggle dark or light mode"
                onPress={() => uiActions.toggleMode()}
              >
                {mode === "dark" ? (
                  <Sun className="size-4 text-[var(--muted)]" />
                ) : (
                  <Moon className="size-4 text-[var(--muted)]" />
                )}
              </Button>
              <Tooltip.Content placement="right">
                {mode === "dark" ? "Switch to Light Mode" : "Switch to Dark Mode"}
              </Tooltip.Content>
            </Tooltip>
            <Tooltip delay={200}>
              <span
                className={cn(
                  "size-2.5 rounded-full",
                  rpcOffline ? "bg-[var(--danger)]" : "bg-[var(--success)]",
                )}
              />
              <Tooltip.Content placement="right">
                {rpcOffline ? "RPC Offline" : "RPC Connected"}
              </Tooltip.Content>
            </Tooltip>
          </>
        ) : (
          <>
            <div className="gdl-card-subtle space-y-1.5 p-3 text-xs">
              <Link
                to="/telemetry"
                onClick={() => onNavigate?.()}
                className="flex items-center justify-between text-[var(--muted)] transition-colors hover:text-[var(--foreground)]"
              >
                <span className="inline-flex items-center gap-1.5">
                  <Cpu className="size-3.5 text-[var(--accent)]" />
                  Engine RSS
                </span>
                <span className="font-mono text-[var(--foreground)] tabular-nums">
                  {telemetry ? formatBytes(telemetry.rssBytes) : "—"}
                </span>
              </Link>
              <Link
                to="/telemetry"
                onClick={() => onNavigate?.()}
                className="flex items-center justify-between text-[var(--muted)] transition-colors hover:text-[var(--foreground)]"
              >
                <span>Throughput</span>
                <span className="font-mono font-semibold text-[var(--accent)] tabular-nums">
                  ↓ {telemetry ? formatSpeed(telemetry.downloadSpeed) : "0 B/s"}
                  {(telemetry?.uploadSpeed ?? 0) > 0 && (
                    <span className="ml-1.5 text-[var(--success)]">
                      ↑ {formatSpeed(telemetry?.uploadSpeed ?? 0)}
                    </span>
                  )}
                </span>
              </Link>
              {telemetry?.persistenceMode && (
                <Link
                  to="/settings/$section"
                  params={{ section: "categories" }}
                  onClick={() => onNavigate?.()}
                  className="flex items-center justify-between text-[var(--muted)] transition-colors hover:text-[var(--foreground)]"
                >
                  <span className="inline-flex items-center gap-1.5">
                    <Database className="size-3.5 text-[var(--accent)]" />
                    Storage
                  </span>
                  <span className="font-mono text-[var(--foreground)]">
                    {telemetry.persistenceMode === "sqlite" ? "SQLite" : "In-Memory"}
                  </span>
                </Link>
              )}
            </div>

            <div className="flex items-center justify-between">
              <div
                className="flex items-center gap-1.5"
                role="group"
                aria-label="Color palette"
              >
                {PALETTES.map((p) => {
                  const swatches = mode === "dark" ? p.darkSwatches : p.lightSwatches;
                  const isSelected = palette === p.id;
                  return (
                    <button
                      key={p.id}
                      type="button"
                      title={p.name}
                      onClick={() => uiActions.setPalette(p.id)}
                      className={cn(
                        "size-5 rounded-full border-2 transition-transform hover:scale-110",
                        isSelected
                          ? "scale-110 border-[var(--foreground)]"
                          : "border-transparent",
                      )}
                      style={{ backgroundColor: swatches[2] }}
                      aria-label={`Select ${p.name} theme`}
                    />
                  );
                })}
              </div>

              <Button
                isIconOnly
                size="sm"
                variant="ghost"
                aria-label="Toggle dark or light mode"
                onPress={() => uiActions.toggleMode()}
              >
                {mode === "dark" ? (
                  <Sun className="size-4 text-[var(--muted)]" />
                ) : (
                  <Moon className="size-4 text-[var(--muted)]" />
                )}
              </Button>
            </div>
          </>
        )}
      </div>
    </aside>
  );
}

export function AppShell({ children }: AppShellProps) {
  const sidebarCollapsed = useStore(uiStore, (s) => s.sidebarCollapsed);
  const addModalOpen = useStore(uiStore, (s) => s.addModalOpen);
  const deleteTarget = useStore(uiStore, (s) => s.deleteTarget);
  const searchQuery = useStore(uiStore, (s) => s.searchQuery);

  const { data: telemetry, isError: rpcOffline } = useTelemetry();
  const searchRef = useRef<HTMLInputElement>(null);

  const [desktop, setDesktop] = useState(() =>
    typeof window === "undefined" ? true : window.innerWidth >= DESKTOP_BREAKPOINT,
  );
  const [mobileOpen, setMobileOpen] = useState(false);

  useEffect(() => {
    const media = window.matchMedia(`(min-width: ${DESKTOP_BREAKPOINT}px)`);
    const update = () => {
      setDesktop(media.matches);
      if (media.matches) setMobileOpen(false);
    };
    update();
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, []);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      const target = e.target as HTMLElement | null;
      const tag = target?.tagName;
      const isTyping =
        tag === "INPUT" ||
        tag === "TEXTAREA" ||
        tag === "SELECT" ||
        Boolean(target?.isContentEditable);
      if (isTyping) return;

      if (e.key === "n" || e.key === "N") {
        e.preventDefault();
        uiActions.setAddModalOpen(true);
      } else if (e.key === "/") {
        e.preventDefault();
        searchRef.current?.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  return (
    <div className="flex h-dvh w-full overflow-hidden bg-[var(--background)] text-[var(--foreground)]">
      {/* Desktop Collapsible Sidebar */}
      {desktop && <Sidebar collapsed={sidebarCollapsed} />}

      {/* Mobile Overlay Navigation Drawer (Stash-style) */}
      {!desktop && (
        <Modal.Backdrop
          isOpen={mobileOpen}
          onOpenChange={setMobileOpen}
          isDismissable
        >
          <Modal.Container
            size="sm"
            className="mr-auto h-dvh max-h-dvh rounded-none p-0"
          >
            <Modal.Dialog
              aria-label="Navigation"
              className="h-full rounded-none bg-transparent p-0 shadow-none motion-reduce:transition-none"
            >
              <Modal.Body className="h-full p-0">
                <Sidebar
                  collapsed={false}
                  mobile
                  onNavigate={() => setMobileOpen(false)}
                  onClose={() => setMobileOpen(false)}
                />
              </Modal.Body>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      )}

      {/* Main Content Area */}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
        {/* Top Header Bar */}
        <header className="flex h-16 shrink-0 items-center justify-between gap-2.5 border-b border-[var(--border)] bg-[var(--surface)]/90 px-3 backdrop-blur-md sm:px-5">
          <div className="flex min-w-0 flex-1 items-center gap-2.5">
            <Button
              isIconOnly
              variant="ghost"
              size="sm"
              className="size-9 shrink-0 rounded-xl"
              onPress={
                desktop
                  ? () => uiActions.toggleSidebar()
                  : () => setMobileOpen(true)
              }
              aria-label={
                desktop
                  ? sidebarCollapsed
                    ? "Expand sidebar"
                    : "Collapse sidebar"
                  : "Open navigation"
              }
            >
              {desktop ? (
                sidebarCollapsed ? (
                  <ChevronRight className="size-4" />
                ) : (
                  <ChevronLeft className="size-4" />
                )
              ) : (
                <Menu className="size-4" />
              )}
            </Button>

            {/* Search filter */}
            <SearchField
              value={searchQuery}
              onChange={(val) => uiActions.setSearchQuery(val)}
              aria-label="Filter downloads"
              variant="secondary"
              className="min-w-0 max-w-md flex-1"
            >
              <SearchField.Group className="min-w-0 w-full">
                <SearchField.SearchIcon />
                <SearchField.Input
                  ref={searchRef}
                  placeholder="Filter downloads by filename, host, category, or GID... (/)"
                  className="min-w-0 w-full text-xs"
                />
                <SearchField.ClearButton />
              </SearchField.Group>
            </SearchField>
          </div>

          {/* Right status + mobile actions */}
          <div className="flex shrink-0 items-center gap-2">
            {rpcOffline ? (
              <Chip size="sm" variant="soft" color="danger">
                RPC Disconnected
              </Chip>
            ) : (
              <div className="hidden items-center gap-1.5 sm:flex">
                <Chip
                  size="sm"
                  variant="soft"
                  color="accent"
                  className="font-mono tabular-nums"
                >
                  ↓ {formatSpeed(telemetry?.downloadSpeed ?? 0)}
                </Chip>
                {(telemetry?.uploadSpeed ?? 0) > 0 && (
                  <Chip
                    size="sm"
                    variant="soft"
                    color="success"
                    className="font-mono tabular-nums"
                  >
                    ↑ {formatSpeed(telemetry?.uploadSpeed ?? 0)}
                  </Chip>
                )}
              </div>
            )}

            {!desktop && (
              <Button
                size="sm"
                variant="primary"
                onPress={() => uiActions.setAddModalOpen(true)}
              >
                <Plus className="size-4" />
                Add
              </Button>
            )}
          </div>
        </header>

        <main className="min-h-0 min-w-0 flex-1 overflow-y-auto">
          <div className="mx-auto w-full max-w-6xl p-4 lg:p-6">{children}</div>
        </main>
      </div>

      {/* Global Overlays */}
      <AddDownloadModal open={addModalOpen} />
      <DeleteDownloadModal target={deleteTarget} />
    </div>
  );
}

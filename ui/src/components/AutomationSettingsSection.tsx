import { useEffect, useState } from "react";
import { useStore } from "@tanstack/react-store";
import { Button, Chip, Input, Label, TextField } from "@heroui/react";
import { Clock, Globe, Play, Plus, Trash2, Webhook } from "lucide-react";
import { toast } from "sonner";
import {
  gdlRpc,
  type EventHook,
  type ProxyEntry,
  type ScheduleRule,
} from "../lib/rpc";
import { uiStore } from "../store/uiStore";

const DAY_LABELS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

export function AutomationSettingsSection() {
  const rpcUrl = useStore(uiStore, (s) => s.rpcUrl);
  const rpcSecret = useStore(uiStore, (s) => s.rpcSecret);
  const cfg = { url: rpcUrl, secret: rpcSecret };

  const [rules, setRules] = useState<ScheduleRule[]>([]);
  const [hooks, setHooks] = useState<EventHook[]>([]);
  const [proxies, setProxies] = useState<ProxyEntry[]>([]);

  // Schedule form
  const [ruleName, setRuleName] = useState("");
  const [startTime, setStartTime] = useState("23:00");
  const [endTime, setEndTime] = useState("07:00");
  const [action, setAction] = useState<"limit" | "pause" | "resume">("limit");
  const [dlLimitMB, setDlLimitMB] = useState("5");
  const [ruleDays, setRuleDays] = useState<number[]>([]);

  // Hook form
  const [hookName, setHookName] = useState("");
  const [hookEvent, setHookEvent] = useState<EventHook["event"]>("onTaskComplete");
  const [hookType, setHookType] = useState<"webhook" | "command">("webhook");
  const [hookUrl, setHookUrl] = useState("");
  const [hookCmd, setHookCmd] = useState("");

  // Proxy form
  const [pxName, setPxName] = useState("");
  const [pxUrl, setPxUrl] = useState("");
  const [pxUser, setPxUser] = useState("");
  const [pxPass, setPxPass] = useState("");
  const [pxDomains, setPxDomains] = useState("");

  const refresh = async () => {
    try {
      const [r, h, p] = await Promise.all([
        gdlRpc.listScheduleRules(cfg),
        gdlRpc.listEventHooks(cfg),
        gdlRpc.listProxies(cfg),
      ]);
      setRules(r ?? []);
      setHooks(h ?? []);
      setProxies(p ?? []);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to load automation settings");
    }
  };

  useEffect(() => {
    void refresh();
  }, [rpcUrl, rpcSecret]);

  const toggleDay = (d: number) => {
    setRuleDays((prev) => (prev.includes(d) ? prev.filter((x) => x !== d) : [...prev, d].sort()));
  };

  const handleSaveRule = async () => {
    if (!ruleName.trim()) {
      toast.error("Schedule rule name is required");
      return;
    }
    try {
      const mb = Math.max(0, Number(dlLimitMB) || 0);
      await gdlRpc.saveScheduleRule(cfg, {
        id: "",
        name: ruleName.trim(),
        enabled: true,
        days: ruleDays.length > 0 ? ruleDays : undefined,
        startTime,
        endTime,
        action,
        downloadLimit: action === "limit" ? Math.round(mb * 1024 * 1024) : 0,
        uploadLimit: 0,
        priority: 10,
      });
      setRuleName("");
      toast.success("Schedule rule saved");
      await refresh();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to save rule");
    }
  };

  const handleSaveHook = async () => {
    if (!hookName.trim()) {
      toast.error("Hook name is required");
      return;
    }
    try {
      await gdlRpc.saveEventHook(cfg, {
        id: "",
        name: hookName.trim(),
        enabled: true,
        event: hookEvent,
        type: hookType,
        url: hookType === "webhook" ? hookUrl.trim() : undefined,
        command: hookType === "command" ? hookCmd.trim() : undefined,
        timeoutSec: 15,
      });
      setHookName("");
      setHookUrl("");
      setHookCmd("");
      toast.success("Event hook saved");
      await refresh();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to save hook");
    }
  };

  const handleSaveProxy = async () => {
    if (!pxName.trim() || !pxUrl.trim()) {
      toast.error("Proxy name and URL are required");
      return;
    }
    try {
      const domains = pxDomains
        .split(/[\s,;]+/)
        .map((s) => s.trim())
        .filter(Boolean);
      await gdlRpc.saveProxy(cfg, {
        id: "",
        name: pxName.trim(),
        url: pxUrl.trim(),
        username: pxUser.trim() || undefined,
        password: pxPass.trim() || undefined,
        domains: domains.length > 0 ? domains : undefined,
        enabled: true,
        failCount: 0,
        healthy: true,
      });
      setPxName("");
      setPxUrl("");
      setPxUser("");
      setPxPass("");
      setPxDomains("");
      toast.success("Proxy saved");
      await refresh();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to save proxy");
    }
  };

  return (
    <div className="space-y-5">
      {/* 1. Bandwidth & Queue Scheduler */}
      <section className="gdl-card space-y-4 p-5">
        <div className="flex items-center gap-2">
          <Clock className="h-4 w-4 text-[var(--accent)]" />
          <div>
            <h2 className="text-sm font-semibold">Bandwidth &amp; Queue Scheduler</h2>
            <p className="text-xs text-[var(--muted)]">
              Automatically throttle speed or pause/resume downloads on a schedule (supports overnight windows like 23:00–07:00).
            </p>
          </div>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <TextField fullWidth variant="secondary" value={ruleName} onChange={setRuleName}>
            <Label className="text-xs text-[var(--muted)]">Rule Name</Label>
            <Input placeholder="Work Hours Cap" className="text-xs" />
          </TextField>
          <TextField fullWidth variant="secondary" value={startTime} onChange={setStartTime}>
            <Label className="text-xs text-[var(--muted)]">Start (HH:MM)</Label>
            <Input placeholder="09:00" className="font-mono text-xs" />
          </TextField>
          <TextField fullWidth variant="secondary" value={endTime} onChange={setEndTime}>
            <Label className="text-xs text-[var(--muted)]">End (HH:MM)</Label>
            <Input placeholder="17:00" className="font-mono text-xs" />
          </TextField>
          <div className="space-y-1">
            <label className="block text-xs font-medium text-[var(--muted)]">Action</label>
            <select
              value={action}
              onChange={(e) => setAction(e.target.value as "limit" | "pause" | "resume")}
              className="w-full rounded-lg border border-[var(--border)] bg-[var(--surface-secondary)] px-3 py-2 text-xs text-[var(--foreground)]"
            >
              <option value="limit">Speed Limit (MB/s)</option>
              <option value="pause">Pause Queue</option>
              <option value="resume">Resume Queue</option>
            </select>
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-1.5">
            {DAY_LABELS.map((lbl, idx) => (
              <button
                key={lbl}
                type="button"
                onClick={() => toggleDay(idx)}
                className={`rounded-md px-2 py-1 text-[11px] font-medium transition ${
                  ruleDays.includes(idx)
                    ? "bg-[var(--accent)] text-[var(--accent-foreground)]"
                    : "border border-[var(--border)] text-[var(--muted)] hover:text-[var(--foreground)]"
                }`}
              >
                {lbl}
              </button>
            ))}
            {action === "limit" && (
              <div className="ml-2 flex items-center gap-1.5">
                <span className="text-xs text-[var(--muted)]">Limit (MB/s):</span>
                <input
                  value={dlLimitMB}
                  onChange={(e) => setDlLimitMB(e.target.value)}
                  className="w-20 rounded-md border border-[var(--border)] bg-[var(--surface-secondary)] px-2 py-1 font-mono text-xs"
                />
              </div>
            )}
          </div>
          <Button size="sm" variant="primary" onPress={handleSaveRule}>
            <Plus className="h-3.5 w-3.5" /> Add Schedule Rule
          </Button>
        </div>

        {rules.length > 0 && (
          <div className="divide-y divide-[var(--separator)] border-t border-[var(--border)] pt-2">
            {rules.map((r) => (
              <div key={r.id} className="flex items-center justify-between py-2.5 text-xs">
                <div>
                  <span className="font-semibold">{r.name}</span>{" "}
                  <span className="font-mono text-[var(--muted)]">
                    {r.startTime}–{r.endTime}
                  </span>{" "}
                  <Chip size="sm" variant="soft">
                    {r.action === "limit"
                      ? `${(r.downloadLimit / (1024 * 1024)).toFixed(1)} MB/s`
                      : r.action}
                  </Chip>
                </div>
                <Button
                  size="sm"
                  variant="ghost"
                  isIconOnly
                  aria-label="Delete rule"
                  onPress={async () => {
                    await gdlRpc.deleteScheduleRule(cfg, r.id);
                    toast.success("Rule deleted");
                    await refresh();
                  }}
                >
                  <Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />
                </Button>
              </div>
            ))}
          </div>
        )}
      </section>

      {/* 2. Event Hooks & Webhooks */}
      <section className="gdl-card space-y-4 p-5">
        <div className="flex items-center gap-2">
          <Webhook className="h-4 w-4 text-[var(--accent)]" />
          <div>
            <h2 className="text-sm font-semibold">Event Hooks &amp; Webhooks</h2>
            <p className="text-xs text-[var(--muted)]">
              Send JSON HTTP webhooks or run shell commands on download, package, extract, error, or queue-empty events.
            </p>
          </div>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <TextField fullWidth variant="secondary" value={hookName} onChange={setHookName}>
            <Label className="text-xs text-[var(--muted)]">Hook Name</Label>
            <Input placeholder="Discord / Pushover" className="text-xs" />
          </TextField>
          <div className="space-y-1">
            <label className="block text-xs font-medium text-[var(--muted)]">Event</label>
            <select
              value={hookEvent}
              onChange={(e) => setHookEvent(e.target.value as EventHook["event"])}
              className="w-full rounded-lg border border-[var(--border)] bg-[var(--surface-secondary)] px-3 py-2 text-xs text-[var(--foreground)]"
            >
              <option value="onTaskComplete">onTaskComplete</option>
              <option value="onPackageComplete">onPackageComplete</option>
              <option value="onExtractComplete">onExtractComplete</option>
              <option value="onError">onError</option>
              <option value="onQueueEmpty">onQueueEmpty</option>
            </select>
          </div>
          <div className="space-y-1">
            <label className="block text-xs font-medium text-[var(--muted)]">Type</label>
            <select
              value={hookType}
              onChange={(e) => setHookType(e.target.value as "webhook" | "command")}
              className="w-full rounded-lg border border-[var(--border)] bg-[var(--surface-secondary)] px-3 py-2 text-xs text-[var(--foreground)]"
            >
              <option value="webhook">HTTP Webhook (POST JSON)</option>
              <option value="command">Shell Command</option>
            </select>
          </div>
          {hookType === "webhook" ? (
            <TextField fullWidth variant="secondary" value={hookUrl} onChange={setHookUrl}>
              <Label className="text-xs text-[var(--muted)]">Webhook URL</Label>
              <Input placeholder="https://hooks.example.com/..." className="font-mono text-xs" />
            </TextField>
          ) : (
            <TextField fullWidth variant="secondary" value={hookCmd} onChange={setHookCmd}>
              <Label className="text-xs text-[var(--muted)]">Command Path</Label>
              <Input placeholder="/usr/local/bin/notify.sh" className="font-mono text-xs" />
            </TextField>
          )}
        </div>

        <div className="flex justify-end">
          <Button size="sm" variant="primary" onPress={handleSaveHook}>
            <Plus className="h-3.5 w-3.5" /> Add Event Hook
          </Button>
        </div>

        {hooks.length > 0 && (
          <div className="divide-y divide-[var(--separator)] border-t border-[var(--border)] pt-2">
            {hooks.map((h) => (
              <div key={h.id} className="flex items-center justify-between py-2.5 text-xs">
                <div className="min-w-0 truncate">
                  <span className="font-semibold">{h.name}</span>{" "}
                  <Chip size="sm" variant="soft">{h.event}</Chip>{" "}
                  <span className="font-mono text-[var(--muted)]">
                    {h.type === "webhook" ? h.url : h.command}
                  </span>
                </div>
                <div className="flex items-center gap-1">
                  <Button
                    size="sm"
                    variant="secondary"
                    onPress={async () => {
                      try {
                        await gdlRpc.testEventHook(cfg, h.id);
                        toast.success(`Tested "${h.name}" successfully`);
                      } catch (err) {
                        toast.error(err instanceof Error ? err.message : "Test failed");
                      }
                    }}
                  >
                    <Play className="h-3 w-3" /> Test
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    isIconOnly
                    aria-label="Delete hook"
                    onPress={async () => {
                      await gdlRpc.deleteEventHook(cfg, h.id);
                      toast.success("Hook deleted");
                      await refresh();
                    }}
                  >
                    <Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />
                  </Button>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      {/* 3. Proxy Pools & Domain Routing */}
      <section className="gdl-card space-y-4 p-5">
        <div className="flex items-center gap-2">
          <Globe className="h-4 w-4 text-[var(--accent)]" />
          <div>
            <h2 className="text-sm font-semibold">Proxy Pool &amp; Domain Routing</h2>
            <p className="text-xs text-[var(--muted)]">
              Named HTTP/HTTPS/SOCKS5 proxies with per-domain matching, round-robin rotation, and automatic failover.
            </p>
          </div>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-5">
          <TextField fullWidth variant="secondary" value={pxName} onChange={setPxName}>
            <Label className="text-xs text-[var(--muted)]">Name</Label>
            <Input placeholder="EU SOCKS5" className="text-xs" />
          </TextField>
          <TextField fullWidth variant="secondary" value={pxUrl} onChange={setPxUrl}>
            <Label className="text-xs text-[var(--muted)]">Proxy URL</Label>
            <Input placeholder="socks5://127.0.0.1:1080" className="font-mono text-xs" />
          </TextField>
          <TextField fullWidth variant="secondary" value={pxUser} onChange={setPxUser}>
            <Label className="text-xs text-[var(--muted)]">Username</Label>
            <Input placeholder="Optional" className="text-xs" />
          </TextField>
          <TextField fullWidth variant="secondary" value={pxPass} onChange={setPxPass}>
            <Label className="text-xs text-[var(--muted)]">Password</Label>
            <Input type="password" placeholder="Optional" className="text-xs" />
          </TextField>
          <TextField fullWidth variant="secondary" value={pxDomains} onChange={setPxDomains}>
            <Label className="text-xs text-[var(--muted)]">Domains (optional)</Label>
            <Input placeholder="*.mega.nz, gofile.io" className="font-mono text-xs" />
          </TextField>
        </div>

        <div className="flex justify-end">
          <Button size="sm" variant="primary" onPress={handleSaveProxy}>
            <Plus className="h-3.5 w-3.5" /> Add Proxy
          </Button>
        </div>

        {proxies.length > 0 && (
          <div className="divide-y divide-[var(--separator)] border-t border-[var(--border)] pt-2">
            {proxies.map((p) => (
              <div key={p.id} className="flex items-center justify-between py-2.5 text-xs">
                <div className="min-w-0 truncate">
                  <span className="font-semibold">{p.name}</span>{" "}
                  <span className="font-mono text-[var(--muted)]">{p.url}</span>{" "}
                  <Chip size="sm" variant="soft" color={p.healthy ? "success" : "danger"}>
                    {p.healthy ? "Healthy" : `Failing (${p.failCount})`}
                  </Chip>
                  {p.domains && p.domains.length > 0 && (
                    <span className="ml-2 font-mono text-[11px] text-[var(--muted)]">
                      [{p.domains.join(", ")}]
                    </span>
                  )}
                </div>
                <Button
                  size="sm"
                  variant="ghost"
                  isIconOnly
                  aria-label="Delete proxy"
                  onPress={async () => {
                    await gdlRpc.deleteProxy(cfg, p.id);
                    toast.success("Proxy deleted");
                    await refresh();
                  }}
                >
                  <Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />
                </Button>
              </div>
            ))}
          </div>
        )}
      </section>
    </div>
  );
}

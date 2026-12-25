import React, { useEffect, useState } from "react";
import {
  CheckCircle2,
  Filter,
  Palette,
  Plus,
  Save,
  Server,
  Trash2,
  XCircle,
} from "lucide-react";
import { getSettings, saveSettings } from "../../lib/storage";
import { applyTheme } from "../../lib/theme";
import type {
  ExtensionSettings,
  RuntimeMessage,
  ServerProfile,
  ThemeMode,
} from "../../lib/types";

type Section = "servers" | "rules" | "appearance";

function sendMsg<T = unknown>(msg: RuntimeMessage): Promise<T> {
  return browser.runtime.sendMessage(msg) as Promise<T>;
}

function parseList(text: string): string[] {
  return text
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean);
}

export function App() {
  const [settings, setSettings] = useState<ExtensionSettings | null>(null);
  const [section, setSection] = useState<Section>("servers");
  const [selectedProfileId, setSelectedProfileId] = useState<string>("");
  const [saving, setSaving] = useState(false);
  const [savedBanner, setSavedBanner] = useState(false);
  const [testResult, setTestResult] = useState<{
    ok: boolean;
    message: string;
  } | null>(null);

  const [excludedDomainsText, setExcludedDomainsText] = useState("");
  const [excludedExtText, setExcludedExtText] = useState("");
  const [includedExtText, setIncludedExtText] = useState("");

  useEffect(() => {
    void getSettings().then((cfg) => {
      setSettings(cfg);
      setSelectedProfileId(cfg.activeProfileId);
      setExcludedDomainsText(cfg.interception.excludedDomains.join(", "));
      setExcludedExtText(cfg.interception.excludedExtensions.join(", "));
      setIncludedExtText(cfg.interception.includedExtensions.join(", "));
      applyTheme(cfg.theme);
    });
  }, []);

  if (!settings) {
    return (
      <div className="min-h-screen flex items-center justify-center text-sm" style={{ color: "var(--muted)" }}>
        Loading settings…
      </div>
    );
  }

  const editingProfile =
    settings.profiles.find((p) => p.id === selectedProfileId) ?? settings.profiles[0];

  const updateProfile = (patch: Partial<ServerProfile>) => {
    setTestResult(null);
    setSettings({
      ...settings,
      profiles: settings.profiles.map((p) =>
        p.id === editingProfile.id ? { ...p, ...patch } : p,
      ),
    });
  };

  const handleAddProfile = () => {
    const id = `profile-${Date.now()}`;
    const next: ServerProfile = {
      id,
      name: `Remote gdl ${settings.profiles.length}`,
      rpcUrl: "http://127.0.0.1:6800/jsonrpc",
      webUiUrl: "http://127.0.0.1:6800/",
      secret: "",
      username: "",
      password: "",
    };
    setSettings({
      ...settings,
      profiles: [...settings.profiles, next],
    });
    setSelectedProfileId(id);
    setTestResult(null);
  };

  const handleDeleteProfile = (id: string) => {
    if (settings.profiles.length <= 1) return;
    const remaining = settings.profiles.filter((p) => p.id !== id);
    const nextActive =
      settings.activeProfileId === id ? remaining[0].id : settings.activeProfileId;
    setSettings({
      ...settings,
      profiles: remaining,
      activeProfileId: nextActive,
    });
    setSelectedProfileId(remaining[0].id);
  };

  const handleTest = async () => {
    setTestResult(null);
    const res = await sendMsg<{
      ok: boolean;
      version?: string;
      categoriesCount?: number;
      error?: string;
    }>({ type: "TEST_CONNECTION", profile: editingProfile });
    if (res.ok) {
      setTestResult({
        ok: true,
        message: `Connected to gdl ${res.version ?? ""} (${res.categoriesCount ?? 0} categories)`,
      });
    } else {
      setTestResult({ ok: false, message: res.error ?? "Connection failed" });
    }
  };

  const handleSave = async () => {
    setSaving(true);
    const next: ExtensionSettings = {
      ...settings,
      interception: {
        ...settings.interception,
        excludedDomains: parseList(excludedDomainsText),
        excludedExtensions: parseList(excludedExtText),
        includedExtensions: parseList(includedExtText),
      },
    };
    await saveSettings(next);
    setSettings(next);
    applyTheme(next.theme);
    await sendMsg({ type: "REFRESH_MENUS" });
    setSaving(false);
    setSavedBanner(true);
    window.setTimeout(() => setSavedBanner(false), 2200);
  };

  return (
    <div className="min-h-screen" style={{ backgroundColor: "var(--bg)", color: "var(--fg)" }}>
      <div className="max-w-4xl mx-auto px-6 py-8">
        {/* Top bar */}
        <div className="flex items-center justify-between pb-6 border-b" style={{ borderColor: "var(--border)" }}>
          <div className="flex items-center gap-3">
            <div
              className="w-9 h-9 rounded-xl flex items-center justify-center font-bold text-sm"
              style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
            >
              gdl
            </div>
            <div>
              <h1 className="text-lg font-semibold">gdl Extension Settings</h1>
              <p className="text-xs" style={{ color: "var(--muted)" }}>
                Configure daemon connections, smart capture rules, and appearance.
              </p>
            </div>
          </div>

          <div className="flex items-center gap-3">
            {savedBanner && (
              <span className="text-xs font-medium" style={{ color: "var(--success)" }}>
                Saved
              </span>
            )}
            <button
              type="button"
              onClick={() => void handleSave()}
              disabled={saving}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg text-xs font-semibold cursor-pointer disabled:opacity-50"
              style={{ backgroundColor: "var(--accent)", color: "var(--accent-fg)" }}
            >
              <Save className="w-3.5 h-3.5" />
              Save Changes
            </button>
          </div>
        </div>

        {/* Body */}
        <div className="grid grid-cols-1 md:grid-cols-[210px_1fr] gap-6 pt-6">
          {/* Sidebar */}
          <nav className="space-y-1">
            {(
              [
                ["servers", "Servers & RPC", Server],
                ["rules", "Capture Rules", Filter],
                ["appearance", "Appearance", Palette],
              ] as const
            ).map(([key, label, Icon]) => {
              const active = section === key;
              return (
                <button
                  key={key}
                  type="button"
                  onClick={() => setSection(key)}
                  className="w-full flex items-center gap-2.5 px-3 py-2 rounded-lg text-xs font-medium transition-colors cursor-pointer text-left"
                  style={{
                    backgroundColor: active ? "var(--surface-2)" : "transparent",
                    color: active ? "var(--fg)" : "var(--muted)",
                  }}
                >
                  <Icon className="w-4 h-4" />
                  {label}
                </button>
              );
            })}
          </nav>

          {/* Main Panel */}
          <div
            className="rounded-xl border p-5 space-y-5"
            style={{ backgroundColor: "var(--surface)", borderColor: "var(--border)" }}
          >
            {section === "servers" && (
              <>
                <div className="flex items-center justify-between gap-2 flex-wrap">
                  <div className="flex items-center gap-1.5 flex-wrap">
                    {settings.profiles.map((p) => {
                      const selected = p.id === editingProfile.id;
                      const isActive = p.id === settings.activeProfileId;
                      return (
                        <button
                          key={p.id}
                          type="button"
                          onClick={() => {
                            setSelectedProfileId(p.id);
                            setTestResult(null);
                          }}
                          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium border cursor-pointer"
                          style={{
                            backgroundColor: selected ? "var(--surface-3)" : "transparent",
                            borderColor: selected ? "var(--accent)" : "var(--border)",
                            color: selected ? "var(--fg)" : "var(--muted)",
                          }}
                        >
                          {p.name}
                          {isActive && (
                            <span
                              className="w-1.5 h-1.5 rounded-full"
                              style={{ backgroundColor: "var(--success)" }}
                              title="Active profile"
                            />
                          )}
                        </button>
                      );
                    })}
                    <button
                      type="button"
                      onClick={handleAddProfile}
                      className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs border cursor-pointer"
                      style={{ borderColor: "var(--border)", color: "var(--muted)" }}
                    >
                      <Plus className="w-3.5 h-3.5" />
                      Add
                    </button>
                  </div>

                  <div className="flex items-center gap-2">
                    {settings.activeProfileId !== editingProfile.id && (
                      <button
                        type="button"
                        onClick={() =>
                          setSettings({ ...settings, activeProfileId: editingProfile.id })
                        }
                        className="px-2.5 py-1.5 rounded-lg text-xs font-medium border cursor-pointer"
                        style={{ borderColor: "var(--accent)", color: "var(--accent)" }}
                      >
                        Set as Active
                      </button>
                    )}
                    {settings.profiles.length > 1 && (
                      <button
                        type="button"
                        onClick={() => handleDeleteProfile(editingProfile.id)}
                        className="p-1.5 rounded-lg border cursor-pointer"
                        style={{ borderColor: "var(--border)", color: "var(--danger)" }}
                        title="Delete profile"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    )}
                  </div>
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                  <label className="space-y-1.5 block">
                    <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                      Profile Name
                    </span>
                    <input
                      type="text"
                      value={editingProfile.name}
                      onChange={(e) => updateProfile({ name: e.target.value })}
                      className="w-full rounded-lg border px-3 py-2 text-xs outline-none"
                      style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                    />
                  </label>

                  <label className="space-y-1.5 block">
                    <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                      RPC Secret Token (optional)
                    </span>
                    <input
                      type="password"
                      value={editingProfile.secret}
                      onChange={(e) => updateProfile({ secret: e.target.value })}
                      placeholder="Matches --rpc-secret"
                      className="w-full rounded-lg border px-3 py-2 text-xs outline-none"
                      style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                    />
                  </label>

                  <label className="space-y-1.5 block sm:col-span-2">
                    <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                      JSON-RPC Endpoint URL
                    </span>
                    <input
                      type="url"
                      value={editingProfile.rpcUrl}
                      onChange={(e) => updateProfile({ rpcUrl: e.target.value })}
                      placeholder="http://127.0.0.1:6800/jsonrpc"
                      className="w-full rounded-lg border px-3 py-2 text-xs font-mono-num outline-none"
                      style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                    />
                  </label>

                  <label className="space-y-1.5 block sm:col-span-2">
                    <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                      Web UI URL
                    </span>
                    <input
                      type="url"
                      value={editingProfile.webUiUrl}
                      onChange={(e) => updateProfile({ webUiUrl: e.target.value })}
                      placeholder="http://127.0.0.1:6800/"
                      className="w-full rounded-lg border px-3 py-2 text-xs font-mono-num outline-none"
                      style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                    />
                  </label>

                  <label className="space-y-1.5 block">
                    <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                      Basic Auth Username (optional)
                    </span>
                    <input
                      type="text"
                      value={editingProfile.username ?? ""}
                      onChange={(e) => updateProfile({ username: e.target.value })}
                      className="w-full rounded-lg border px-3 py-2 text-xs outline-none"
                      style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                    />
                  </label>

                  <label className="space-y-1.5 block">
                    <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                      Basic Auth Password (optional)
                    </span>
                    <input
                      type="password"
                      value={editingProfile.password ?? ""}
                      onChange={(e) => updateProfile({ password: e.target.value })}
                      className="w-full rounded-lg border px-3 py-2 text-xs outline-none"
                      style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                    />
                  </label>
                </div>

                <div className="flex items-center gap-3 pt-1">
                  <button
                    type="button"
                    onClick={() => void handleTest()}
                    className="px-3.5 py-2 rounded-lg text-xs font-medium border cursor-pointer"
                    style={{ borderColor: "var(--border)", backgroundColor: "var(--surface-2)" }}
                  >
                    Test Connection
                  </button>
                  {testResult && (
                    <span
                      className="inline-flex items-center gap-1.5 text-xs font-medium"
                      style={{ color: testResult.ok ? "var(--success)" : "var(--danger)" }}
                    >
                      {testResult.ok ? (
                        <CheckCircle2 className="w-4 h-4" />
                      ) : (
                        <XCircle className="w-4 h-4" />
                      )}
                      {testResult.message}
                    </span>
                  )}
                </div>
              </>
            )}

            {section === "rules" && (
              <div className="space-y-5">
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                  <label className="space-y-1.5 block">
                    <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                      Capture Mode
                    </span>
                    <select
                      value={settings.interception.mode}
                      onChange={(e) =>
                        setSettings({
                          ...settings,
                          interception: {
                            ...settings.interception,
                            mode: e.target.value as "instant" | "prompt",
                          },
                        })
                      }
                      className="w-full rounded-lg border px-3 py-2 text-xs outline-none"
                      style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                    >
                      <option value="instant">Instant handoff (silent + toast)</option>
                      <option value="prompt">Ask before capture (pick category / folder)</option>
                    </select>
                  </label>

                  <label className="space-y-1.5 block">
                    <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                      Minimum File Size (MB)
                    </span>
                    <input
                      type="number"
                      min={0}
                      max={10240}
                      value={settings.interception.minFileSizeMB}
                      onChange={(e) =>
                        setSettings({
                          ...settings,
                          interception: {
                            ...settings.interception,
                            minFileSizeMB: Math.max(0, Number(e.target.value) || 0),
                          },
                        })
                      }
                      className="w-full rounded-lg border px-3 py-2 text-xs font-mono-num outline-none"
                      style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                    />
                  </label>

                  <label className="space-y-1.5 block">
                    <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                      Default Split / Connections (-x)
                    </span>
                    <input
                      type="number"
                      min={1}
                      max={64}
                      value={settings.defaultSplit}
                      onChange={(e) =>
                        setSettings({
                          ...settings,
                          defaultSplit: Math.max(1, Math.min(64, Number(e.target.value) || 16)),
                        })
                      }
                      className="w-full rounded-lg border px-3 py-2 text-xs font-mono-num outline-none"
                      style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                    />
                  </label>
                </div>

                <div className="space-y-2.5">
                  {[
                    {
                      label: "Enable automatic download interception",
                      checked: settings.interception.enabled,
                      onChange: (checked: boolean) =>
                        setSettings({
                          ...settings,
                          interception: { ...settings.interception, enabled: checked },
                        }),
                    },
                    {
                      label: "Always capture .torrent files (ignore minimum size)",
                      checked: settings.interception.alwaysCaptureTorrents,
                      onChange: (checked: boolean) =>
                        setSettings({
                          ...settings,
                          interception: {
                            ...settings.interception,
                            alwaysCaptureTorrents: checked,
                          },
                        }),
                    },
                    {
                      label: "Forward browser cookies & Referer for authenticated downloads",
                      checked: settings.interception.forwardCookies,
                      onChange: (checked: boolean) =>
                        setSettings({
                          ...settings,
                          interception: { ...settings.interception, forwardCookies: checked },
                        }),
                    },
                  ].map((item) => (
                    <label key={item.label} className="flex items-center gap-2.5 text-xs cursor-pointer">
                      <input
                        type="checkbox"
                        checked={item.checked}
                        onChange={(e) => item.onChange(e.target.checked)}
                        className="accent-blue-500"
                      />
                      <span>{item.label}</span>
                    </label>
                  ))}
                </div>

                <label className="space-y-1.5 block">
                  <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                    Excluded Domains (comma or newline separated)
                  </span>
                  <textarea
                    rows={2}
                    value={excludedDomainsText}
                    onChange={(e) => setExcludedDomainsText(e.target.value)}
                    placeholder="localhost, 127.0.0.1, bank.example.com"
                    className="w-full rounded-lg border px-3 py-2 text-xs font-mono-num outline-none"
                    style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                  />
                </label>

                <label className="space-y-1.5 block">
                  <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                    Ignored File Extensions (let browser handle)
                  </span>
                  <textarea
                    rows={2}
                    value={excludedExtText}
                    onChange={(e) => setExcludedExtText(e.target.value)}
                    placeholder="html, pdf, json, txt"
                    className="w-full rounded-lg border px-3 py-2 text-xs font-mono-num outline-none"
                    style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                  />
                </label>

                <label className="space-y-1.5 block">
                  <span className="text-xs font-medium" style={{ color: "var(--muted)" }}>
                    Always-Capture Extensions (bypass min size, optional)
                  </span>
                  <textarea
                    rows={2}
                    value={includedExtText}
                    onChange={(e) => setIncludedExtText(e.target.value)}
                    placeholder="iso, zip, tar, gz, zst, mkv, dmg"
                    className="w-full rounded-lg border px-3 py-2 text-xs font-mono-num outline-none"
                    style={{ backgroundColor: "var(--field)", borderColor: "var(--border)", color: "var(--fg)" }}
                  />
                </label>
              </div>
            )}

            {section === "appearance" && (
              <div className="space-y-5">
                <div className="space-y-2">
                  <span className="text-xs font-medium block" style={{ color: "var(--muted)" }}>
                    Theme
                  </span>
                  <div className="inline-flex gap-2">
                    {(["system", "dark", "light"] as ThemeMode[]).map((mode) => {
                      const active = settings.theme === mode;
                      return (
                        <button
                          key={mode}
                          type="button"
                          onClick={() => {
                            setSettings({ ...settings, theme: mode });
                            applyTheme(mode);
                          }}
                          className="px-3.5 py-1.5 rounded-lg text-xs font-medium border capitalize cursor-pointer"
                          style={{
                            backgroundColor: active ? "var(--surface-3)" : "transparent",
                            borderColor: active ? "var(--accent)" : "var(--border)",
                            color: active ? "var(--fg)" : "var(--muted)",
                          }}
                        >
                          {mode}
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div className="space-y-2.5">
                  <label className="flex items-center gap-2.5 text-xs cursor-pointer">
                    <input
                      type="checkbox"
                      checked={settings.showBadge}
                      onChange={(e) =>
                        setSettings({ ...settings, showBadge: e.target.checked })
                      }
                      className="accent-blue-500"
                    />
                    <span>Show active transfer count on toolbar icon badge</span>
                  </label>

                  <label className="flex items-center gap-2.5 text-xs cursor-pointer">
                    <input
                      type="checkbox"
                      checked={settings.showNotifications}
                      onChange={(e) =>
                        setSettings({ ...settings, showNotifications: e.target.checked })
                      }
                      className="accent-blue-500"
                    />
                    <span>Show desktop notification when downloads are sent to gdl</span>
                  </label>

                  <label className="flex items-center gap-2.5 text-xs cursor-pointer">
                    <input
                      type="checkbox"
                      checked={settings.youtubeButton}
                      onChange={(e) =>
                        setSettings({ ...settings, youtubeButton: e.target.checked })
                      }
                      className="accent-blue-500"
                    />
                    <span>Show gdl download button &amp; format picker on YouTube video pages</span>
                  </label>
                </div>
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

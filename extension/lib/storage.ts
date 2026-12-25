import type { ExtensionSettings, ServerProfile } from "./types";

const SETTINGS_KEY = "gdl_extension_settings_v1";

export const DEFAULT_PROFILE: ServerProfile = {
  id: "local-default",
  name: "Local gdl",
  rpcUrl: "http://127.0.0.1:6800/jsonrpc",
  webUiUrl: "http://127.0.0.1:6800/",
  secret: "",
  username: "",
  password: "",
};

export const DEFAULT_SETTINGS: ExtensionSettings = {
  profiles: [DEFAULT_PROFILE],
  activeProfileId: DEFAULT_PROFILE.id,
  interception: {
    enabled: true,
    mode: "instant",
    pausedUntil: null,
    minFileSizeMB: 5,
    alwaysCaptureTorrents: true,
    forwardCookies: true,
    excludedDomains: ["localhost", "127.0.0.1"],
    excludedExtensions: ["html", "htm", "php", "asp", "aspx", "jsp", "json", "xml", "txt", "pdf"],
    includedExtensions: [],
  },
  theme: "system",
  showBadge: true,
  showNotifications: true,
  defaultSplit: 16,
  youtubeButton: true,
};

export async function getSettings(): Promise<ExtensionSettings> {
  const raw = await browser.storage.local.get(SETTINGS_KEY);
  const saved = raw[SETTINGS_KEY] as Partial<ExtensionSettings> | undefined;
  if (!saved) return structuredClone(DEFAULT_SETTINGS);

  const profiles =
    Array.isArray(saved.profiles) && saved.profiles.length > 0
      ? saved.profiles
      : [DEFAULT_PROFILE];

  const activeProfileId = profiles.some((p) => p.id === saved.activeProfileId)
    ? (saved.activeProfileId as string)
    : profiles[0].id;

  return {
    ...DEFAULT_SETTINGS,
    ...saved,
    profiles,
    activeProfileId,
    interception: {
      ...DEFAULT_SETTINGS.interception,
      ...(saved.interception ?? {}),
    },
  };
}

export async function saveSettings(next: ExtensionSettings): Promise<void> {
  await browser.storage.local.set({ [SETTINGS_KEY]: next });
}

export async function updateSettings(
  updater: (current: ExtensionSettings) => ExtensionSettings,
): Promise<ExtensionSettings> {
  const current = await getSettings();
  const next = updater(current);
  await saveSettings(next);
  return next;
}

export function getActiveProfile(settings: ExtensionSettings): ServerProfile {
  return (
    settings.profiles.find((p) => p.id === settings.activeProfileId) ??
    settings.profiles[0] ??
    DEFAULT_PROFILE
  );
}

export function isCaptureActive(settings: ExtensionSettings, now = Date.now()): boolean {
  if (!settings.interception.enabled) return false;
  if (settings.interception.pausedUntil && settings.interception.pausedUntil > now) {
    return false;
  }
  return true;
}

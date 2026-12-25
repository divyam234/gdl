export interface Aria2Uri {
  uri: string;
  status: string;
}

export interface Aria2File {
  index: string;
  path: string;
  length: string;
  completedLength: string;
  selected: string;
  uris: Aria2Uri[];
}

export interface Aria2TaskStatus {
  gid: string;
  status: "active" | "waiting" | "paused" | "error" | "complete" | "removed";
  totalLength: string;
  completedLength: string;
  uploadLength: string;
  downloadSpeed: string;
  uploadSpeed: string;
  connections: string;
  dir: string;
  category?: string;
  packageId?: string;
  packageName?: string;
  files?: Aria2File[];
  errorCode?: string;
  errorMessage?: string;
  isTorrent?: boolean;
  infoHash?: string;
  numSeeders?: string;
  seeder?: string;
  bittorrent?: {
    info?: { name?: string };
  };
}

export interface Aria2GlobalStat {
  downloadSpeed: string;
  uploadSpeed: string;
  numActive: string;
  numWaiting: string;
  numStopped: string;
  numStoppedTotal: string;
}

export interface Aria2Version {
  version: string;
  enabledFeatures: string[];
}

export interface GdlCategory {
  name: string;
  dir?: string;
  color?: string;
  extensions?: string[];
}

export interface ServerProfile {
  id: string;
  name: string;
  rpcUrl: string;
  webUiUrl: string;
  secret: string;
  username?: string;
  password?: string;
}

export type CaptureMode = "instant" | "prompt";
export type ThemeMode = "system" | "dark" | "light";

export interface InterceptionSettings {
  enabled: boolean;
  mode: CaptureMode;
  pausedUntil: number | null;
  minFileSizeMB: number;
  alwaysCaptureTorrents: boolean;
  forwardCookies: boolean;
  excludedDomains: string[];
  excludedExtensions: string[];
  includedExtensions: string[];
}

export interface ExtensionSettings {
  profiles: ServerProfile[];
  activeProfileId: string;
  interception: InterceptionSettings;
  theme: ThemeMode;
  showBadge: boolean;
  showNotifications: boolean;
  defaultSplit: number;
  youtubeButton: boolean;
}

export interface PendingCapture {
  id: string;
  url: string;
  filename: string;
  referer?: string;
  mime?: string;
  fileSize?: number;
  cookieStoreId?: string;
  authorization?: string;
  origin?: string;
  cookieHeader?: string;
  userAgent?: string;
  suggestedCategory?: string;
  createdAt: number;
}

export interface ExtractedLink {
  url: string;
  filename: string;
  ext: string;
  kind: "archive" | "video" | "audio" | "image" | "torrent" | "document" | "other";
  text: string;
}

export interface QueueSnapshot {
  online: boolean;
  version?: string;
  error?: string;
  stat?: Aria2GlobalStat;
  active: Aria2TaskStatus[];
  waiting: Aria2TaskStatus[];
  stopped: Aria2TaskStatus[];
  categories: GdlCategory[];
}

export interface MediaStatus {
  enabled: boolean;
  ytdlpFound: boolean;
  ytdlpPath?: string;
  ytdlpVersion?: string;
  ytdlpManaged: boolean;
  defaultSplit: number;
}

export interface MediaTrackSpec {
  formatId: string;
  url: string;
  ext: string;
  filesize?: number;
  headers?: Record<string, string>;
}

export interface MediaFormatOption {
  id: string;
  label: string;
  kind: "video+audio" | "audio";
  ext: string;
  width?: number;
  height?: number;
  fps?: number;
  vcodec?: string;
  acodec?: string;
  filesize?: number;
  filesizeApprox?: boolean;
  needsMerge: boolean;
  remuxEngine?: string;
  videoTrack?: MediaTrackSpec;
  audioTrack?: MediaTrackSpec;
}

export interface MediaInfo {
  id: string;
  title: string;
  uploader?: string;
  duration?: number;
  thumbnail?: string;
  webpageUrl: string;
  extractor?: string;
  extractorKey?: string;
  filenameBase: string;
  formats: MediaFormatOption[];
}

export interface AddMediaPayload {
  url?: string;
  title?: string;
  filename?: string;
  dir?: string;
  category?: string;
  formatId?: string;
  format?: MediaFormatOption;
  cookies?: string;
  userAgent?: string;
  split?: number;
  paused?: boolean;
}

export interface AddMediaResult {
  gid: string;
  videoGid?: string;
  audioGid?: string;
  merged: boolean;
  remuxEngine?: string;
  filename: string;
}

export interface MediaExtractorListResult {
  total: number;
  filtered: number;
  items: string[];
}

export interface GrabbedItem {
  id: string;
  url: string;
  filename: string;
  packageName: string;
  dir?: string;
  category?: string;
  split?: number;
  size?: number;
  status: string;
  selected: boolean;
}

export interface GrabLinksPayload {
  text?: string;
  urls?: string[];
  packageName?: string;
  dir?: string;
  category?: string;
}

export interface GrabLinksResult {
  added: GrabbedItem[];
  total: number;
}

export interface PlaylistEntry {
  index: number;
  id: string;
  title: string;
  url: string;
  duration?: number;
  thumbnail?: string;
  uploader?: string;
  channel?: string;
}

export interface PlaylistInfo {
  id: string;
  title: string;
  uploader?: string;
  channel?: string;
  webpageUrl: string;
  extractor?: string;
  isPlaylist: boolean;
  entries: PlaylistEntry[];
}

export interface AddPlaylistPayload {
  playlistTitle?: string;
  entries: Array<{ url: string; title?: string }>;
  dir?: string;
  createSubdir?: boolean;
  category?: string;
  formatId?: string;
  cookies?: string;
  userAgent?: string;
  headers?: Record<string, string>;
  split?: number;
  paused?: boolean;
}

export interface AddPlaylistResult {
  queued: AddMediaResult[];
  failed: Array<{ url: string; title?: string; error: string }>;
  dir: string;
}

export type RuntimeMessage =
  | { type: "GET_SNAPSHOT" }
  | { type: "TEST_CONNECTION"; profile: ServerProfile }
  | {
      type: "ADD_URI";
      url: string;
      options?: Record<string, string>;
      cookieStoreId?: string;
    }
  | {
      type: "ADD_BATCH";
      items: Array<{ url: string; filename?: string }>;
      category?: string;
      dir?: string;
      split?: number;
      referer?: string;
    }
  | {
      type: "TASK_ACTION";
      action: "pause" | "unpause" | "remove" | "retry" | "pauseAll" | "unpauseAll" | "purge";
      gid?: string;
    }
  | { type: "GET_PENDING_CAPTURE"; id: string }
  | {
      type: "RESOLVE_CAPTURE";
      id: string;
      action: "gdl" | "browser" | "cancel";
      overrides?: {
        filename?: string;
        dir?: string;
        category?: string;
        split?: number;
      };
    }
  | { type: "GET_BATCH_SESSION"; id: string }
  | { type: "SET_CAPTURE_ENABLED"; enabled: boolean; pauseMinutes?: number | null }
  | { type: "REFRESH_MENUS" }
  | { type: "OPEN_BATCH_FOR_ACTIVE_TAB" }
  | { type: "GET_MEDIA_STATUS" }
  | { type: "GET_MEDIA_EXTRACTORS"; ytdlpVersion?: string }
  | { type: "INSPECT_MEDIA"; url: string; cookieStoreId?: string }
  | { type: "ADD_MEDIA"; payload: AddMediaPayload; cookieStoreId?: string }
  | { type: "GRAB_LINKS"; payload: GrabLinksPayload }
  | { type: "INSPECT_PLAYLIST"; url: string; cookieStoreId?: string }
  | { type: "ADD_PLAYLIST"; payload: AddPlaylistPayload; cookieStoreId?: string };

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
  fileMissing?: boolean;
  isTorrent?: boolean;
  infoHash?: string;
  numSeeders?: string;
  seeder?: string;
  bitfield?: string;
  numPieces?: string;
  pieceLength?: string;
  bittorrent?: {
    info?: { name?: string };
    comment?: string;
    creationDate?: number;
    announceList?: string[][];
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

export interface GdlTelemetry {
  downloadSpeed: number;
  uploadSpeed?: number;
  numActive: number;
  numWaiting: number;
  numStopped: number;
  memAllocBytes: number;
  memSysBytes: number;
  rssBytes: number;
  goroutines: number;
  gomaxprocs: number;
  numCPU: number;
  uptimeSec: number;
  hostConnections: Record<string, number>;
  totalConns: number;
  persistenceMode?: "sqlite" | "memory";
}

export interface SegmentBlock {
  index: number;
  start: number;
  end: number;
  status: "completed" | "active" | "pending";
}

export interface MirrorStats {
  URI?: string;
  uri?: string;
  ActiveConns?: number;
  activeConns?: number;
  EWMA?: number;
  ewma?: number;
  BytesDone?: number;
  bytesDone?: number;
  Failures?: number;
  failures?: number;
  Cooldown?: boolean;
  cooldown?: boolean;
}

export interface TorrentFileProgress {
  index: number;
  path: string;
  relPath?: string;
  length: number;
  completedLength: number;
  selected: boolean;
}

export interface TorrentInspectFile {
  index: number;
  path: string;
  length: number;
}

export interface TorrentInspectResult {
  name: string;
  infoHash: string;
  totalLength: number;
  pieceLength: number;
  numPieces: number;
  isMultiFile: boolean;
  private: boolean;
  comment?: string;
  createdBy?: string;
  creationDate?: number;
  trackers?: string[];
  files: TorrentInspectFile[];
}

export interface TorrentPeerInfo {
  peerId: string;
  ip: string;
  port: string;
  bitfield?: string;
  amChoking: boolean;
  peerChoking: boolean;
  downloadSpeed: number;
  uploadSpeed: number;
  seeder: boolean;
  client?: string;
}

export interface TorrentTrackerStatus {
  url: string;
  status: string;
  seeders: number;
  leechers: number;
  peers: number;
  lastError?: string;
  nextAnnounce?: number;
}

export interface GdlTaskDetail {
  gid: string;
  status: string;
  uris: string[];
  dir: string;
  effectiveDir?: string;
  out: string;
  outPath: string;
  totalLength: number;
  completedLength: number;
  downloadSpeed: number;
  connections: number;
  split: number;
  maxConnPerServer: number;
  category?: string;
  minSplitSize?: number;
  rateLimit?: number;
  uploadLimit?: number;
  lowestSpeedLimit?: number;
  userAgent?: string;
  referer?: string;
  checksum: string;
  errorMessage?: string;
  resumed: boolean;
  fileMissing?: boolean;
  segments: SegmentBlock[];
  mirrors: MirrorStats[];
  isTorrent?: boolean;
  infoHash?: string;
  uploadLength?: number;
  uploadSpeed?: number;
  numSeeders?: number;
  seeder?: boolean;
  bitfield?: string;
  numPieces?: number;
  pieceLength?: number;
  selectFile?: string;
  seedRatio?: number;
  seedTime?: number;
  btSequential?: boolean;
  torrentFiles?: TorrentFileProgress[];
  peers?: TorrentPeerInfo[];
  trackers?: TorrentTrackerStatus[];
}

export interface GdlCategory {
  name: string;
  dir?: string;
  color?: string;
  extensions?: string[];
}

export interface GdlTaskEditPayload {
  uris?: string[];
  category?: string;
  split?: number;
  maxConnectionPerServer?: number;
  minSplitSize?: string;
  maxDownloadLimit?: string;
  maxUploadLimit?: string;
  lowestSpeedLimit?: string;
  userAgent?: string;
  referer?: string;
  seedRatio?: string;
  seedTime?: string;
  btSequential?: boolean;
}
export interface MediaStatus {
  enabled: boolean;
  ytdlpFound: boolean;
  ytdlpPath?: string;
  ytdlpVersion?: string;
  ytdlpManaged: boolean;
  quickjsFound: boolean;
  quickjsPath?: string;
  quickjsVersion?: string;
  quickjsManaged: boolean;
  jsRuntime?: string;
  jsRuntimePath?: string;
  jsRuntimeVersion?: string;
  jsRuntimeManaged?: boolean;
  managedBinDir: string;
  pureGoRemux: string[];
  defaultSplit: number;
}

export interface MediaConfigPatch {
  enabled?: boolean;
  ytdlpPath?: string;
  quickjsPath?: string;
  defaultSplit?: number;
}

export interface MediaInstallResponse {
  install: {
    path: string;
    version: string;
    asset: string;
    sha256: string;
    updated: boolean;
  };
  status: MediaStatus;
}

export interface MediaExtractorListResult {
  total: number;
  filtered: number;
  items: string[];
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
  tbr?: number;
  abr?: number;
  needsMerge: boolean;
  remuxEngine?: string;
  videoTrack?: MediaTrackSpec;
  audioTrack?: MediaTrackSpec;
}

export interface MediaSubtitleTrack {
  lang: string;
  name?: string;
  ext: string;
  url: string;
  autoGenerated?: boolean;
}

export interface MediaInfo {
  id: string;
  title: string;
  uploader?: string;
  channel?: string;
  duration?: number;
  thumbnail?: string;
  webpageUrl: string;
  extractor?: string;
  extractorKey?: string;
  isLive?: boolean;
  filenameBase: string;
  formats: MediaFormatOption[];
  subtitles?: MediaSubtitleTrack[];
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

export interface AddMediaPayload {
  url?: string;
  title?: string;
  filename?: string;
  dir?: string;
  category?: string;
  formatId?: string;
  format?: MediaFormatOption;
  subtitles?: MediaSubtitleTrack[];
  subtitleLangs?: string[];
  downloadThumbnail?: boolean;
  thumbnailUrl?: string;
  cookies?: string;
  userAgent?: string;
  headers?: Record<string, string>;
  split?: number;
  paused?: boolean;
}

export interface AddPlaylistPayload {
  playlistTitle?: string;
  entries: Array<{ url: string; title?: string }>;
  dir?: string;
  createSubdir?: boolean;
  category?: string;
  formatId?: string;
  subtitleLangs?: string[];
  downloadThumbnail?: boolean;
  cookies?: string;
  userAgent?: string;
  headers?: Record<string, string>;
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
  subtitles?: string[];
  thumbnail?: string;
}

export interface AddPlaylistResult {
  queued: AddMediaResult[];
  failed: Array<{ url: string; title?: string; error: string }>;
  dir: string;
}

export interface ExtractConfig {
  enabled: boolean;
  createSubdir: boolean;
  deleteArchive: boolean;
  overwrite: boolean;
  passwords: string[];
}

export interface ExtractConfigPatch {
  enabled?: boolean;
  createSubdir?: boolean;
  deleteArchive?: boolean;
  overwrite?: boolean;
  passwords?: string[];
}

export interface ExtractTaskPayload {
  gid?: string;
  path?: string;
  destDir?: string;
  createSubdir?: boolean;
  deleteArchive?: boolean;
  overwrite?: boolean;
  password?: string;
}

export interface ExtractResult {
  archivePath: string;
  format: string;
  destDir: string;
  filesExtracted: number;
  totalBytes: number;
  archiveParts: string[];
  deletedArchive: boolean;
  passwordUsed: boolean;
  durationMs: number;
}
export interface GrabbedItem {
  id: string;
  url: string;
  finalUrl?: string;
  sourceUrl?: string;
  filename: string;
  size: number;
  online: "online" | "offline" | "unknown";
  statusCode?: number;
  packageName: string;
  dir?: string;
  category?: string;
  split?: number;
  selected: boolean;
  error?: string;
  addedAt: number;
}

export interface PackagizerRule {
  id?: string;
  name: string;
  enabled: boolean;
  priority: number;
  urlPattern?: string;
  sourceUrlPattern?: string;
  filenamePattern?: string;
  minSize?: number;
  maxSize?: number;
  setDir?: string;
  setPackageName?: string;
  setCategory?: string;
  setFilename?: string;
  setSplit?: number;
  autoExtract?: boolean;
}

export interface HosterInfo {
  name: string;
  domains: string[];
}

export interface HosterAccount {
  id?: string;
  provider: string;
  label: string;
  username?: string;
  password?: string;
  apiKey?: string;
  cookies?: string;
  enabled: boolean;
  status?: string;
  quotaInfo?: string;
  lastChecked?: number;
}

export interface ScheduleRule {
  id: string;
  name: string;
  enabled: boolean;
  days?: number[];
  startTime: string;
  endTime: string;
  action: "limit" | "pause" | "resume";
  downloadLimit: number;
  uploadLimit: number;
  priority: number;
}

export interface EventHook {
  id: string;
  name: string;
  enabled: boolean;
  event: "onTaskComplete" | "onPackageComplete" | "onExtractComplete" | "onError" | "onQueueEmpty";
  type: "webhook" | "command";
  url?: string;
  headers?: Record<string, string>;
  command?: string;
  args?: string[];
  timeoutSec?: number;
}

export interface ProxyEntry {
  id: string;
  name: string;
  url: string;
  username?: string;
  password?: string;
  domains?: string[];
  enabled: boolean;
  failCount: number;
  healthy: boolean;
}

const ARCHIVE_EXT_RE = /\.(zip|tar|tgz|tbz2|txz|tzst|tlz4|tbr|tar\.gz|tar\.bz2|tar\.xz|tar\.zst|tar\.lz4|tar\.br|7z|rar|gz|bz2|xz|zst|lz4|br|001)$/i;

export function isArchiveFilename(name: string): boolean {
  return ARCHIVE_EXT_RE.test(name.trim());
}

export interface RpcConfig {
  url: string;
  secret: string;
}

let reqSeq = 1;

export class RpcError extends Error {
  code: number;
  constructor(code: number, message: string) {
    super(message);
    this.name = "RpcError";
    this.code = code;
  }
}

export async function rpcCall<T>(
  cfg: RpcConfig,
  method: string,
  params: unknown[] = [],
  signal?: AbortSignal,
): Promise<T> {
  const finalParams =
    cfg.secret && !method.startsWith("system.")
      ? [`token:${cfg.secret}`, ...params]
      : params;

  const endpoint = cfg.url.trim() || "/jsonrpc";
  const res = await fetch(endpoint, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      jsonrpc: "2.0",
      id: `gdl-${reqSeq++}`,
      method,
      params: finalParams,
    }),
    signal,
  });

  if (!res.ok) {
    throw new RpcError(res.status, `HTTP ${res.status} from ${endpoint}`);
  }

  const payload = (await res.json()) as {
    result?: T;
    error?: { code: number; message: string };
  };

  if (payload.error) {
    throw new RpcError(payload.error.code, payload.error.message);
  }
  return payload.result as T;
}

export const gdlRpc = {
  tellActive: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<Aria2TaskStatus[]>(cfg, "gdl.tellActive", [], signal),

  tellWaiting: (cfg: RpcConfig, offset = 0, num = 100, signal?: AbortSignal) =>
    rpcCall<Aria2TaskStatus[]>(cfg, "gdl.tellWaiting", [offset, num], signal),

  tellStopped: (cfg: RpcConfig, offset = 0, num = 200, signal?: AbortSignal) =>
    rpcCall<Aria2TaskStatus[]>(cfg, "gdl.tellStopped", [offset, num], signal),

  getGlobalStat: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<Aria2GlobalStat>(cfg, "gdl.getGlobalStat", [], signal),

  getTelemetry: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<GdlTelemetry>(cfg, "gdl.getTelemetry", [], signal),

  tellTaskDetail: (cfg: RpcConfig, gid: string, signal?: AbortSignal) =>
    rpcCall<GdlTaskDetail>(cfg, "gdl.tellTaskDetail", [gid], signal),

  getOption: (cfg: RpcConfig, gid: string, signal?: AbortSignal) =>
    rpcCall<Record<string, string>>(cfg, "gdl.getOption", [gid], signal),

  changeOption: (cfg: RpcConfig, gid: string, options: Record<string, string>) =>
    rpcCall<string>(cfg, "gdl.changeOption", [gid, options]),

  getGlobalOption: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<Record<string, string>>(cfg, "gdl.getGlobalOption", [], signal),

  changeGlobalOption: (cfg: RpcConfig, options: Record<string, string>) =>
    rpcCall<string>(cfg, "gdl.changeGlobalOption", [options]),

  exportConfig: (cfg: RpcConfig) => rpcCall<string>(cfg, "gdl.exportConfig", []),

  getVersion: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<Aria2Version>(cfg, "gdl.getVersion", [], signal),

  addUri: (cfg: RpcConfig, uris: string[], options: Record<string, string> = {}) =>
    rpcCall<string>(cfg, "gdl.addUri", [uris, options]),

  addMetalink: (
    cfg: RpcConfig,
    metalinkBase64: string,
    options: Record<string, string> = {},
  ) => rpcCall<string[]>(cfg, "gdl.addMetalink", [metalinkBase64, options]),

  addTorrent: (
    cfg: RpcConfig,
    torrentBase64: string,
    webseedUris: string[] = [],
    options: Record<string, string> = {},
  ) => rpcCall<string>(cfg, "gdl.addTorrent", [torrentBase64, webseedUris, options]),

  getPeers: (cfg: RpcConfig, gid: string, signal?: AbortSignal) =>
    rpcCall<TorrentPeerInfo[]>(cfg, "gdl.getPeers", [gid], signal),

  selectFiles: (cfg: RpcConfig, gid: string, spec: string) =>
    rpcCall<string>(cfg, "gdl.selectFiles", [gid, spec]),

  inspectTorrent: (cfg: RpcConfig, source: string, signal?: AbortSignal) =>
    rpcCall<TorrentInspectResult>(cfg, "gdl.inspectTorrent", [source], signal),

  pause: (cfg: RpcConfig, gid: string) =>
    rpcCall<string>(cfg, "gdl.pause", [gid]),

  unpause: (cfg: RpcConfig, gid: string) =>
    rpcCall<string>(cfg, "gdl.unpause", [gid]),

  remove: (cfg: RpcConfig, gid: string) =>
    rpcCall<string>(cfg, "gdl.remove", [gid]),

  forceRemove: (cfg: RpcConfig, gid: string) =>
    rpcCall<string>(cfg, "gdl.forceRemove", [gid]),

  pauseAll: (cfg: RpcConfig) => rpcCall<string>(cfg, "gdl.pauseAll", []),

  unpauseAll: (cfg: RpcConfig) => rpcCall<string>(cfg, "gdl.unpauseAll", []),

  purgeDownloadResult: (cfg: RpcConfig) =>
    rpcCall<string>(cfg, "gdl.purgeDownloadResult", []),

  removeDownloadResult: (cfg: RpcConfig, gid: string) =>
    rpcCall<string>(cfg, "gdl.removeDownloadResult", [gid]),

  listCategories: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<GdlCategory[]>(cfg, "gdl.listCategories", [], signal),

  saveCategory: (cfg: RpcConfig, cat: GdlCategory) =>
    rpcCall<GdlCategory>(cfg, "gdl.saveCategory", [cat]),

  deleteCategory: (cfg: RpcConfig, name: string) =>
    rpcCall<string>(cfg, "gdl.deleteCategory", [name]),

  editTask: (cfg: RpcConfig, gid: string, edit: GdlTaskEditPayload) =>
    rpcCall<string>(cfg, "gdl.editTask", [gid, edit]),

  deleteTask: (cfg: RpcConfig, gid: string, deleteFiles = false) =>
    rpcCall<string>(cfg, "gdl.deleteTask", [gid, { deleteFiles }]),

  pruneMissing: (cfg: RpcConfig) =>
    rpcCall<{ removed: number }>(cfg, "gdl.pruneMissing", []),

  retryTask: (cfg: RpcConfig, gid: string) =>
    rpcCall<string>(cfg, "gdl.retryTask", [gid]),

  getMediaStatus: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<MediaStatus>(cfg, "gdl.getMediaStatus", [], signal),

  setMediaConfig: (cfg: RpcConfig, patch: MediaConfigPatch) =>
    rpcCall<MediaStatus>(cfg, "gdl.setMediaConfig", [patch]),

  installYtdlp: (cfg: RpcConfig) =>
    rpcCall<MediaInstallResponse>(cfg, "gdl.installYtdlp", []),

  installQuickJS: (cfg: RpcConfig) =>
    rpcCall<MediaInstallResponse>(cfg, "gdl.installQuickJS", []),

  listMediaExtractors: (
    cfg: RpcConfig,
    params: { query?: string; limit?: number; offset?: number } = {},
    signal?: AbortSignal,
  ) => rpcCall<MediaExtractorListResult>(cfg, "gdl.listMediaExtractors", [params], signal),

  inspectMedia: (
    cfg: RpcConfig,
    req: { url: string; cookies?: string; userAgent?: string; headers?: Record<string, string> },
    signal?: AbortSignal,
  ) => rpcCall<MediaInfo>(cfg, "gdl.inspectMedia", [req], signal),

  inspectPlaylist: (
    cfg: RpcConfig,
    req: { url: string; cookies?: string; userAgent?: string; headers?: Record<string, string> },
    signal?: AbortSignal,
  ) => rpcCall<PlaylistInfo>(cfg, "gdl.inspectPlaylist", [req], signal),

  addMedia: (cfg: RpcConfig, payload: AddMediaPayload) =>
    rpcCall<AddMediaResult>(cfg, "gdl.addMedia", [payload]),

  addPlaylist: (cfg: RpcConfig, payload: AddPlaylistPayload) =>
    rpcCall<AddPlaylistResult>(cfg, "gdl.addPlaylist", [payload]),

  getExtractConfig: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<ExtractConfig>(cfg, "gdl.getExtractConfig", [], signal),

  setExtractConfig: (cfg: RpcConfig, patch: ExtractConfigPatch) =>
    rpcCall<ExtractConfig>(cfg, "gdl.setExtractConfig", [patch]),

  extractTask: (cfg: RpcConfig, payload: ExtractTaskPayload) =>
    rpcCall<ExtractResult>(cfg, "gdl.extractTask", [payload]),

  grabLinks: (cfg: RpcConfig, payload: { text?: string; urls?: string[]; packageName?: string; dir?: string; category?: string; excludeExtensions?: string[]; excludeRegex?: string; includeRegex?: string }) =>
    rpcCall<{ added: GrabbedItem[]; total: number }>(cfg, "gdl.grabLinks", [payload]),

  listGrabbed: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<GrabbedItem[]>(cfg, "gdl.listGrabbed", [], signal),

  updateGrabbed: (cfg: RpcConfig, id: string, patch: Partial<Pick<GrabbedItem, "filename" | "packageName" | "dir" | "category" | "split" | "selected">>) =>
    rpcCall<GrabbedItem>(cfg, "gdl.updateGrabbed", [id, patch]),

  removeGrabbed: (cfg: RpcConfig, ids: string[]) =>
    rpcCall<{ removed: number }>(cfg, "gdl.removeGrabbed", [ids]),

  confirmGrabbed: (cfg: RpcConfig, payload: { ids?: string[]; paused?: boolean } = {}) =>
    rpcCall<{ gids: string[]; count: number }>(cfg, "gdl.confirmGrabbed", [payload]),

  clearGrabbed: (cfg: RpcConfig) =>
    rpcCall<{ removed: number }>(cfg, "gdl.clearGrabbed", []),

  importContainer: (cfg: RpcConfig, payload: { dataBase64?: string; data?: string; format?: string }) =>
    rpcCall<{ format: string; packageName?: string; added: GrabbedItem[]; total: number }>(cfg, "gdl.importContainer", [payload]),

  listPackagizerRules: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<PackagizerRule[]>(cfg, "gdl.listPackagizerRules", [], signal),

  savePackagizerRule: (cfg: RpcConfig, rule: PackagizerRule) =>
    rpcCall<PackagizerRule>(cfg, "gdl.savePackagizerRule", [rule]),

  deletePackagizerRule: (cfg: RpcConfig, id: string) =>
    rpcCall<{ deleted: boolean }>(cfg, "gdl.deletePackagizerRule", [id]),

  pausePackage: (cfg: RpcConfig, packageId: string) =>
    rpcCall<{ affected: number }>(cfg, "gdl.pausePackage", [packageId]),

  resumePackage: (cfg: RpcConfig, packageId: string) =>
    rpcCall<{ affected: number }>(cfg, "gdl.resumePackage", [packageId]),

  removePackage: (cfg: RpcConfig, packageId: string) =>
    rpcCall<{ affected: number }>(cfg, "gdl.removePackage", [packageId]),

  listHosters: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<HosterInfo[]>(cfg, "gdl.listHosters", [], signal),

  listAccounts: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<HosterAccount[]>(cfg, "gdl.listAccounts", [], signal),

  saveAccount: (cfg: RpcConfig, account: HosterAccount) =>
    rpcCall<HosterAccount>(cfg, "gdl.saveAccount", [account]),

  deleteAccount: (cfg: RpcConfig, id: string) =>
    rpcCall<{ deleted: boolean }>(cfg, "gdl.deleteAccount", [id]),

  verifyAccount: (cfg: RpcConfig, id: string) =>
    rpcCall<HosterAccount>(cfg, "gdl.verifyAccount", [id]),

  listScheduleRules: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<ScheduleRule[]>(cfg, "gdl.listScheduleRules", [], signal),

  saveScheduleRule: (cfg: RpcConfig, rule: ScheduleRule) =>
    rpcCall<ScheduleRule>(cfg, "gdl.saveScheduleRule", [rule]),

  deleteScheduleRule: (cfg: RpcConfig, id: string) =>
    rpcCall<{ deleted: boolean }>(cfg, "gdl.deleteScheduleRule", [id]),

  listEventHooks: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<EventHook[]>(cfg, "gdl.listEventHooks", [], signal),

  saveEventHook: (cfg: RpcConfig, hook: EventHook) =>
    rpcCall<EventHook>(cfg, "gdl.saveEventHook", [hook]),

  deleteEventHook: (cfg: RpcConfig, id: string) =>
    rpcCall<{ deleted: boolean }>(cfg, "gdl.deleteEventHook", [id]),

  testEventHook: (cfg: RpcConfig, id: string) =>
    rpcCall<{ ok: boolean }>(cfg, "gdl.testEventHook", [id]),

  listProxies: (cfg: RpcConfig, signal?: AbortSignal) =>
    rpcCall<ProxyEntry[]>(cfg, "gdl.listProxies", [], signal),

  saveProxy: (cfg: RpcConfig, entry: ProxyEntry) =>
    rpcCall<ProxyEntry>(cfg, "gdl.saveProxy", [entry]),

  deleteProxy: (cfg: RpcConfig, id: string) =>
    rpcCall<{ deleted: boolean }>(cfg, "gdl.deleteProxy", [id]),
};

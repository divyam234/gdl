import type {
  Aria2GlobalStat,
  Aria2TaskStatus,
  Aria2Version,
  GdlCategory,
  AddMediaPayload,
  AddMediaResult,
  MediaInfo,
  MediaStatus,
  MediaExtractorListResult,
  ServerProfile,
} from "./types";

let reqSeq = 1;

export class RpcError extends Error {
  code: number;
  constructor(code: number, message: string) {
    super(message);
    this.name = "RpcError";
    this.code = code;
  }
}

export function buildRpcHeaders(profile: ServerProfile): Record<string, string> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
  };
  if (!profile.secret && profile.username) {
    const encoded = btoa(`${profile.username}:${profile.password ?? ""}`);
    headers["Authorization"] = `Basic ${encoded}`;
  }
  return headers;
}

export async function rpcCall<T>(
  profile: ServerProfile,
  method: string,
  params: unknown[] = [],
  timeoutMs = 5000,
): Promise<T> {
  const finalParams =
    profile.secret && !method.startsWith("system.")
      ? [`token:${profile.secret}`, ...params]
      : params;

  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);

  try {
    const endpoint = profile.rpcUrl.trim() || "http://127.0.0.1:6800/jsonrpc";
    const res = await fetch(endpoint, {
      method: "POST",
      headers: buildRpcHeaders(profile),
      body: JSON.stringify({
        jsonrpc: "2.0",
        id: `gdl-ext-${reqSeq++}`,
        method,
        params: finalParams,
      }),
      signal: controller.signal,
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
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") {
      throw new RpcError(-1, `Connection timed out (${timeoutMs}ms)`);
    }
    throw err;
  } finally {
    clearTimeout(timer);
  }
}

export const gdlRpc = {
  getVersion: (p: ServerProfile, timeoutMs = 1500) =>
    rpcCall<Aria2Version>(p, "aria2.getVersion", [], timeoutMs),

  getGlobalStat: (p: ServerProfile) =>
    rpcCall<Aria2GlobalStat>(p, "aria2.getGlobalStat", []),

  tellActive: (p: ServerProfile) =>
    rpcCall<Aria2TaskStatus[]>(p, "aria2.tellActive", []),

  tellWaiting: (p: ServerProfile, offset = 0, num = 50) =>
    rpcCall<Aria2TaskStatus[]>(p, "aria2.tellWaiting", [offset, num]),

  tellStopped: (p: ServerProfile, offset = 0, num = 50) =>
    rpcCall<Aria2TaskStatus[]>(p, "aria2.tellStopped", [offset, num]),

  listCategories: (p: ServerProfile) =>
    rpcCall<GdlCategory[]>(p, "gdl.listCategories", []),

  addUri: (
    p: ServerProfile,
    uris: string[],
    options: Record<string, string | string[]> = {},
  ) => rpcCall<string>(p, "aria2.addUri", [uris, options]),

  pause: (p: ServerProfile, gid: string) =>
    rpcCall<string>(p, "aria2.pause", [gid]),

  unpause: (p: ServerProfile, gid: string) =>
    rpcCall<string>(p, "aria2.unpause", [gid]),

  remove: (p: ServerProfile, gid: string) =>
    rpcCall<string>(p, "aria2.forceRemove", [gid]),

  removeResult: (p: ServerProfile, gid: string) =>
    rpcCall<string>(p, "aria2.removeDownloadResult", [gid]),

  retryTask: (p: ServerProfile, gid: string) =>
    rpcCall<string>(p, "gdl.retryTask", [gid]),

  pauseAll: (p: ServerProfile) => rpcCall<string>(p, "aria2.pauseAll", []),

  unpauseAll: (p: ServerProfile) => rpcCall<string>(p, "aria2.unpauseAll", []),

  purgeDownloadResult: (p: ServerProfile) =>
    rpcCall<string>(p, "aria2.purgeDownloadResult", []),

  getMediaStatus: (p: ServerProfile, timeoutMs = 2500) =>
    rpcCall<MediaStatus>(p, "gdl.getMediaStatus", [], timeoutMs),

  listMediaExtractors: (
    p: ServerProfile,
    req: { query?: string; limit?: number; offset?: number } = { limit: 10000 },
    timeoutMs = 15000,
  ) => rpcCall<MediaExtractorListResult>(p, "gdl.listMediaExtractors", [req], timeoutMs),

  inspectMedia: (
    p: ServerProfile,
    req: { url: string; cookies?: string; userAgent?: string },
    timeoutMs = 45000,
  ) => rpcCall<MediaInfo>(p, "gdl.inspectMedia", [req], timeoutMs),

  addMedia: (p: ServerProfile, payload: AddMediaPayload, timeoutMs = 15000) =>
    rpcCall<AddMediaResult>(p, "gdl.addMedia", [payload], timeoutMs),
};

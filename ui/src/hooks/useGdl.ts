import { useEffect, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useStore } from "@tanstack/react-store";
import { toast } from "sonner";
import {
  gdlRpc,
  type GdlCategory,
  type GdlTaskEditPayload,
  type AddMediaPayload,
  type AddPlaylistPayload,
  type MediaConfigPatch,
  type ExtractConfigPatch,
  type ExtractTaskPayload,
  type RpcConfig,
} from "../lib/rpc";
import { uiActions, uiStore } from "../store/uiStore";

export function useRpcConfig(): RpcConfig {
  const url = useStore(uiStore, (s) => s.rpcUrl);
  const secret = useStore(uiStore, (s) => s.rpcSecret);
  return { url, secret };
}

export function useTelemetry() {
  const cfg = useRpcConfig();
  const prevCountsRef = useRef<{ active: number; stopped: number } | null>(null);

  const query = useQuery({
    queryKey: ["gdl", "telemetry", cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.getTelemetry(cfg, signal),
    refetchInterval: (q) => ((q.state.data?.numActive ?? 0) > 0 ? 750 : 2000),
    retry: 1,
  });

  useEffect(() => {
    if (!query.data) return;
    uiActions.pushSpeedSample(query.data.downloadSpeed, query.data.totalConns);

    const prev = prevCountsRef.current;
    if (prev) {
      if (query.data.numActive > prev.active) {
        uiActions.pushEngineEvent(
          "STATE",
          `Active transfers: ${query.data.numActive} (${query.data.totalConns} TCP sockets)`,
        );
      } else if (query.data.numStopped > prev.stopped) {
        uiActions.pushEngineEvent(
          "STATE",
          `Transfer finished (history total: ${query.data.numStopped})`,
        );
      }
    }
    prevCountsRef.current = {
      active: query.data.numActive,
      stopped: query.data.numStopped,
    };
  }, [query.dataUpdatedAt, query.data]);

  return query;
}

export function useActiveDownloads() {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "active", cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.tellActive(cfg, signal),
    refetchInterval: (q) => ((q.state.data?.length ?? 0) > 0 ? 600 : 1800),
    retry: 1,
  });
}

export function useWaitingDownloads() {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "waiting", cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.tellWaiting(cfg, 0, 200, signal),
    refetchInterval: 2000,
    retry: 1,
  });
}

export function useStoppedDownloads() {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "stopped", cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.tellStopped(cfg, 0, 200, signal),
    refetchInterval: 3000,
    retry: 1,
  });
}

export function useTaskDetail(gid: string | null) {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "detail", gid, cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.tellTaskDetail(cfg, gid!, signal),
    enabled: Boolean(gid),
    refetchInterval: (q) => {
      const status = q.state.data?.status;
      if (status === "active") return 700;
      if (status === "waiting" || status === "paused") return 2500;
      return false;
    },
    retry: 1,
  });
}

export function useTaskOption(gid: string | null) {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "taskOption", gid, cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.getOption(cfg, gid!, signal),
    enabled: Boolean(gid),
    staleTime: 5_000,
    retry: 1,
  });
}

export function useGlobalOptions() {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "globalOption", cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.getGlobalOption(cfg, signal),
    staleTime: 10_000,
    retry: 1,
  });
}

export function useEngineVersion() {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "version", cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.getVersion(cfg, signal),
    staleTime: 60_000,
    retry: 1,
  });
}

export function useCategories() {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "categories", cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.listCategories(cfg, signal),
    staleTime: 10_000,
    retry: 1,
  });
}

export function useMediaStatus() {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "mediaStatus", cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.getMediaStatus(cfg, signal),
    staleTime: 10_000,
    retry: 1,
  });
}

export function useMediaExtractors(query: string, enabled: boolean) {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "mediaExtractors", query, cfg.url, cfg.secret],
    queryFn: ({ signal }) =>
      gdlRpc.listMediaExtractors(cfg, { query, limit: 300, offset: 0 }, signal),
    enabled,
    staleTime: 60_000,
    retry: 1,
  });
}

export function useExtractConfig() {
  const cfg = useRpcConfig();
  return useQuery({
    queryKey: ["gdl", "extractConfig", cfg.url, cfg.secret],
    queryFn: ({ signal }) => gdlRpc.getExtractConfig(cfg, signal),
    staleTime: 10_000,
    retry: 1,
  });
}

export function useDownloadMutations() {
  const cfg = useRpcConfig();
  const qc = useQueryClient();

  const invalidateAll = () => {
    void qc.invalidateQueries({ queryKey: ["gdl"] });
  };

  const addUri = useMutation({
    mutationFn: ({ uris, options }: { uris: string[]; options?: Record<string, string> }) =>
      gdlRpc.addUri(cfg, uris, options),
    onSuccess: (gid, vars) => {
      uiActions.pushEngineEvent(
        "QUEUE",
        `Added #${gid.slice(0, 8)} (${vars.uris.length} URI${vars.uris.length === 1 ? "" : "s"})`,
      );
      toast.success("Download queued");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const addMetalink = useMutation({
    mutationFn: ({ base64, options }: { base64: string; options?: Record<string, string> }) =>
      gdlRpc.addMetalink(cfg, base64, options),
    onSuccess: (gids) => {
      uiActions.pushEngineEvent("QUEUE", `Queued ${gids.length} metalink job(s)`);
      toast.success(`Queued ${gids.length} metalink download(s)`);
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const addTorrent = useMutation({
    mutationFn: ({
      base64,
      uris = [],
      options = {},
    }: {
      base64: string;
      uris?: string[];
      options?: Record<string, string>;
    }) => gdlRpc.addTorrent(cfg, base64, uris, options),
    onSuccess: (gid) => {
      uiActions.pushEngineEvent("QUEUE", `Added torrent #${gid.slice(0, 8)}`);
      toast.success("Torrent queued");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const selectFiles = useMutation({
    mutationFn: ({ gid, spec }: { gid: string; spec: string }) =>
      gdlRpc.selectFiles(cfg, gid, spec),
    onSuccess: (_res, vars) => {
      uiActions.pushEngineEvent(
        "OPT",
        `Updated file selection for #${vars.gid.slice(0, 8)} (${vars.spec})`,
      );
      toast.success("File selection updated");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const inspectTorrent = useMutation({
    mutationFn: (source: string) => gdlRpc.inspectTorrent(cfg, source),
    onError: (err: Error) => toast.error(err.message),
  });

  const pause = useMutation({
    mutationFn: (gid: string) => gdlRpc.pause(cfg, gid),
    onSuccess: (_res, gid) => {
      uiActions.pushEngineEvent("STATE", `Paused #${gid.slice(0, 8)}`);
      toast.info("Download paused");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const unpause = useMutation({
    mutationFn: (gid: string) => gdlRpc.unpause(cfg, gid),
    onSuccess: (_res, gid) => {
      uiActions.pushEngineEvent("STATE", `Resumed #${gid.slice(0, 8)}`);
      toast.success("Download resumed");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const remove = useMutation({
    mutationFn: (gid: string) => gdlRpc.forceRemove(cfg, gid),
    onSuccess: (_res, gid) => {
      uiActions.pushEngineEvent("STATE", `Removed #${gid.slice(0, 8)}`);
      toast.info("Download removed");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const pauseAll = useMutation({
    mutationFn: () => gdlRpc.pauseAll(cfg),
    onSuccess: () => {
      uiActions.pushEngineEvent("STATE", "Paused all active downloads");
      toast.info("Paused all active downloads");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const unpauseAll = useMutation({
    mutationFn: () => gdlRpc.unpauseAll(cfg),
    onSuccess: () => {
      uiActions.pushEngineEvent("STATE", "Resumed all downloads");
      toast.success("Resumed all downloads");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const purgeStopped = useMutation({
    mutationFn: () => gdlRpc.purgeDownloadResult(cfg),
    onSuccess: () => {
      uiActions.pushEngineEvent("STATE", "Purged completed/stopped history");
      toast.success("History purged");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const removeStopped = useMutation({
    mutationFn: (gid: string) => gdlRpc.removeDownloadResult(cfg, gid),
    onSuccess: () => {
      toast.info("Removed from history");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const changeTaskOption = useMutation({
    mutationFn: ({ gid, options }: { gid: string; options: Record<string, string> }) =>
      gdlRpc.changeOption(cfg, gid, options),
    onSuccess: (_res, vars) => {
      uiActions.pushEngineEvent("OPT", `Updated options for #${vars.gid.slice(0, 8)}`);
      toast.success("Transfer options updated");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const saveGlobalOptions = useMutation({
    mutationFn: (options: Record<string, string>) => gdlRpc.changeGlobalOption(cfg, options),
    onSuccess: (_res, options) => {
      uiActions.pushEngineEvent(
        "OPT",
        `Applied ${Object.keys(options).length} global option(s)`,
      );
      toast.success("Global engine options updated");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const exportConfig = useMutation({
    mutationFn: () => gdlRpc.exportConfig(cfg),
    onError: (err: Error) => toast.error(err.message),
  });

  const saveCategory = useMutation({
    mutationFn: (cat: GdlCategory) => gdlRpc.saveCategory(cfg, cat),
    onSuccess: (saved) => {
      uiActions.pushEngineEvent("OPT", `Saved category "${saved.name}"`);
      toast.success(`Category "${saved.name}" saved`);
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const deleteCategory = useMutation({
    mutationFn: (name: string) => gdlRpc.deleteCategory(cfg, name),
    onSuccess: (_res, name) => {
      uiActions.pushEngineEvent("OPT", `Deleted category "${name}"`);
      toast.info(`Category "${name}" deleted`);
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const editTask = useMutation({
    mutationFn: ({ gid, edit }: { gid: string; edit: GdlTaskEditPayload }) =>
      gdlRpc.editTask(cfg, gid, edit),
    onSuccess: (_res, vars) => {
      uiActions.pushEngineEvent("OPT", `Updated parameters for #${vars.gid.slice(0, 8)}`);
      toast.success("Download parameters updated");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const deleteTask = useMutation({
    mutationFn: ({ gid, deleteFiles }: { gid: string; deleteFiles: boolean }) =>
      gdlRpc.deleteTask(cfg, gid, deleteFiles),
    onSuccess: (_res, vars) => {
      uiActions.pushEngineEvent(
        "STATE",
        vars.deleteFiles
          ? `Deleted #${vars.gid.slice(0, 8)} and files from disk`
          : `Deleted #${vars.gid.slice(0, 8)}`,
      );
      toast.info(vars.deleteFiles ? "Download and files deleted" : "Download removed");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const pruneMissing = useMutation({
    mutationFn: () => gdlRpc.pruneMissing(cfg),
    onSuccess: (res) => {
      const n = res?.removed ?? 0;
      uiActions.pushEngineEvent(
        "STATE",
        `Cleaned ${n} missing file record${n === 1 ? "" : "s"} from history`,
      );
      toast.success(
        n > 0
          ? `Cleaned ${n} missing record${n === 1 ? "" : "s"}`
          : "Database is already in sync with disk",
      );
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const retryTask = useMutation({
    mutationFn: (gid: string) => gdlRpc.retryTask(cfg, gid),
    onSuccess: (newGid, oldGid) => {
      uiActions.pushEngineEvent(
        "QUEUE",
        `Retried #${oldGid.slice(0, 8)} as #${newGid.slice(0, 8)}`,
      );
      toast.success("Download re-queued");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const setMediaConfig = useMutation({
    mutationFn: (patch: MediaConfigPatch) => gdlRpc.setMediaConfig(cfg, patch),
    onSuccess: () => {
      toast.success("Media extractor settings saved");
      void qc.invalidateQueries({ queryKey: ["gdl", "mediaStatus"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const installYtdlp = useMutation({
    mutationFn: () => gdlRpc.installYtdlp(cfg),
    onSuccess: (res) => {
      toast.success(
        res.install.updated
          ? `yt-dlp ${res.install.version || "latest"} installed & verified`
          : `yt-dlp ${res.install.version || ""} is already up to date`,
      );
      void qc.invalidateQueries({ queryKey: ["gdl", "mediaStatus"] });
      void qc.invalidateQueries({ queryKey: ["gdl", "mediaExtractors"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const installQuickJS = useMutation({
    mutationFn: () => gdlRpc.installQuickJS(cfg),
    onSuccess: (res) => {
      toast.success(
        res.install.updated
          ? `QuickJS-NG ${res.install.version || "latest"} installed & verified`
          : `QuickJS-NG ${res.install.version || ""} is already up to date`,
      );
      void qc.invalidateQueries({ queryKey: ["gdl", "mediaStatus"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const inspectMedia = useMutation({
    mutationFn: (req: {
      url: string;
      cookies?: string;
      userAgent?: string;
      headers?: Record<string, string>;
    }) => gdlRpc.inspectMedia(cfg, req),
    onError: (err: Error) => toast.error(err.message),
  });

  const addMedia = useMutation({
    mutationFn: (payload: AddMediaPayload) => gdlRpc.addMedia(cfg, payload),
    onSuccess: (res) => {
      uiActions.pushEngineEvent(
        "QUEUE",
        res.merged
          ? `Queued media ${res.filename} (auto-remux via ${res.remuxEngine || "pure-go"})`
          : `Queued media ${res.filename}`,
      );
      toast.success(
        res.merged
          ? `Queued ${res.filename} (will auto-merge audio + video)`
          : `Queued ${res.filename}`,
      );
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const inspectPlaylist = useMutation({
    mutationFn: (req: {
      url: string;
      cookies?: string;
      userAgent?: string;
      headers?: Record<string, string>;
    }) => gdlRpc.inspectPlaylist(cfg, req),
    onError: (err: Error) => toast.error(err.message),
  });

  const addPlaylist = useMutation({
    mutationFn: (payload: AddPlaylistPayload) => gdlRpc.addPlaylist(cfg, payload),
    onSuccess: (res) => {
      uiActions.pushEngineEvent(
        "QUEUE",
        `Queued ${res.queued.length} playlist item(s)${res.failed.length ? ` (${res.failed.length} failed)` : ""}`,
      );
      toast.success(
        `Queued ${res.queued.length} playlist item${res.queued.length === 1 ? "" : "s"}${res.failed.length ? ` · ${res.failed.length} failed` : ""}`,
      );
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const setExtractConfig = useMutation({
    mutationFn: (patch: ExtractConfigPatch) => gdlRpc.setExtractConfig(cfg, patch),
    onSuccess: () => {
      toast.success("Archive extractor settings saved");
      void qc.invalidateQueries({ queryKey: ["gdl", "extractConfig"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const extractTask = useMutation({
    mutationFn: (payload: ExtractTaskPayload) => gdlRpc.extractTask(cfg, payload),
    onSuccess: (res) => {
      uiActions.pushEngineEvent(
        "OPT",
        `Extracted ${res.filesExtracted} file(s) from ${res.format} into ${res.destDir}`,
      );
      toast.success(
        `Extracted ${res.filesExtracted} file${res.filesExtracted === 1 ? "" : "s"} to ${res.destDir}`,
      );
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const pausePackage = useMutation({
    mutationFn: (packageId: string) => gdlRpc.pausePackage(cfg, packageId),
    onSuccess: () => {
      toast.success("Package paused");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const resumePackage = useMutation({
    mutationFn: (packageId: string) => gdlRpc.resumePackage(cfg, packageId),
    onSuccess: () => {
      toast.success("Package resumed");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const removePackage = useMutation({
    mutationFn: (packageId: string) => gdlRpc.removePackage(cfg, packageId),
    onSuccess: () => {
      toast.success("Package removed");
      invalidateAll();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  return {
    addUri,
    addMetalink,
    addTorrent,
    selectFiles,
    inspectTorrent,
    pause,
    unpause,
    remove,
    pauseAll,
    unpauseAll,
    purgeStopped,
    removeStopped,
    changeTaskOption,
    saveGlobalOptions,
    exportConfig,
    saveCategory,
    deleteCategory,
    editTask,
    deleteTask,
    pruneMissing,
    retryTask,
    setMediaConfig,
    installYtdlp,
    installQuickJS,
    inspectMedia,
    addMedia,
    inspectPlaylist,
    addPlaylist,
    setExtractConfig,
    extractTask,
    pausePackage,
    resumePackage,
    removePackage,
  };
}

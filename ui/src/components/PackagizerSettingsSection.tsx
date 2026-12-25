import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useStore } from "@tanstack/react-store";
import { Button, Chip, Input } from "@heroui/react";
import { Plus, Trash2, Wand2 } from "lucide-react";
import { toast } from "sonner";
import { gdlRpc, type PackagizerRule } from "../lib/rpc";
import { uiStore } from "../store/uiStore";

export function PackagizerSettingsSection() {
  const rpcUrl = useStore(uiStore, (s) => s.rpcUrl);
  const rpcSecret = useStore(uiStore, (s) => s.rpcSecret);
  const cfg = { url: rpcUrl, secret: rpcSecret };
  const qc = useQueryClient();

  const [name, setName] = useState("");
  const [urlPattern, setUrlPattern] = useState("");
  const [filenamePattern, setFilenamePattern] = useState("");
  const [setPackageName, setSetPackageName] = useState("");
  const [setDir, setSetDir] = useState("");
  const [setCategory, setSetCategory] = useState("");
  const [priority, setPriority] = useState("10");

  const { data: rules = [] } = useQuery({
    queryKey: ["gdl", "packagizer", rpcUrl],
    queryFn: ({ signal }) => gdlRpc.listPackagizerRules(cfg, signal),
  });

  const invalidate = () =>
    void qc.invalidateQueries({ queryKey: ["gdl", "packagizer"] });

  const saveMut = useMutation({
    mutationFn: (rule: PackagizerRule) => gdlRpc.savePackagizerRule(cfg, rule),
    onSuccess: () => {
      toast.success("Packagizer rule saved");
      setName("");
      setUrlPattern("");
      setFilenamePattern("");
      setSetPackageName("");
      setSetDir("");
      setSetCategory("");
      invalidate();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const delMut = useMutation({
    mutationFn: (id: string) => gdlRpc.deletePackagizerRule(cfg, id),
    onSuccess: () => {
      toast.info("Rule deleted");
      invalidate();
    },
  });

  return (
    <div className="space-y-5">
      <div>
        <h2 className="text-base font-semibold flex items-center gap-2">
          <Wand2 className="size-4 text-[var(--accent)]" />
          Packagizer Rules
        </h2>
        <p className="text-xs text-[var(--muted)]">
          Automatically assign package names, download directories, and categories using regex rules (supports $1, $2 capture groups).
        </p>
      </div>

      <div className="gdl-card-subtle grid grid-cols-1 gap-3 p-4 sm:grid-cols-2">
        <Input
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="Rule name (e.g. Linux ISOs)"
          className="text-xs"
        />
        <Input
          value={priority}
          onChange={(e) => setPriority(e.target.value)}
          placeholder="Priority (higher runs first)"
          className="text-xs"
        />
        <Input
          value={urlPattern}
          onChange={(e) => setUrlPattern(e.target.value)}
          placeholder="URL regex (optional, e.g. mirrors\.org/([^/]+)/)"
          className="font-mono text-xs"
        />
        <Input
          value={filenamePattern}
          onChange={(e) => setFilenamePattern(e.target.value)}
          placeholder="Filename regex (optional, e.g. \.iso$)"
          className="font-mono text-xs"
        />
        <Input
          value={setPackageName}
          onChange={(e) => setSetPackageName(e.target.value)}
          placeholder="Set package name (supports $1)"
          className="text-xs"
        />
        <Input
          value={setDir}
          onChange={(e) => setSetDir(e.target.value)}
          placeholder="Set download directory (optional)"
          className="font-mono text-xs"
        />
        <Input
          value={setCategory}
          onChange={(e) => setSetCategory(e.target.value)}
          placeholder="Set category (optional)"
          className="text-xs"
        />
        <div className="flex items-center justify-end">
          <Button
            size="sm"
            variant="primary"
            isDisabled={!name.trim() || saveMut.isPending}
            onPress={() =>
              saveMut.mutate({
                name: name.trim(),
                enabled: true,
                priority: Number(priority) || 0,
                urlPattern: urlPattern.trim() || undefined,
                filenamePattern: filenamePattern.trim() || undefined,
                setPackageName: setPackageName.trim() || undefined,
                setDir: setDir.trim() || undefined,
                setCategory: setCategory.trim() || undefined,
              })
            }
          >
            <Plus className="size-3.5" />
            Add Rule
          </Button>
        </div>
      </div>

      <div className="space-y-2">
        {rules.length === 0 ? (
          <div className="gdl-card-subtle p-4 text-xs text-[var(--muted)]">
            No Packagizer rules configured yet.
          </div>
        ) : (
          rules.map((r) => (
            <div
              key={r.id}
              className="gdl-card-subtle flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-xs"
            >
              <div className="space-y-0.5">
                <div className="flex items-center gap-2 font-medium">
                  <span>{r.name}</span>
                  <Chip size="sm" variant="soft">
                    P{r.priority}
                  </Chip>
                  {r.setCategory && (
                    <Chip size="sm" variant="soft" color="accent">
                      {r.setCategory}
                    </Chip>
                  )}
                </div>
                <div className="font-mono text-[11px] text-[var(--muted)]">
                  {r.urlPattern && `URL: /${r.urlPattern}/ `}
                  {r.filenamePattern && `File: /${r.filenamePattern}/ `}
                  {r.setPackageName && `→ Pkg: ${r.setPackageName} `}
                  {r.setDir && `→ Dir: ${r.setDir}`}
                </div>
              </div>
              <Button
                size="sm"
                isIconOnly
                variant="ghost"
                onPress={() => r.id && delMut.mutate(r.id)}
              >
                <Trash2 className="size-3.5" />
              </Button>
            </div>
          ))
        )}
      </div>
    </div>
  );
}

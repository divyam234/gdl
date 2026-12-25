import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useStore } from "@tanstack/react-store";
import { Button, Chip, Input, ListBox, Select } from "@heroui/react";
import { CheckCircle2, KeyRound, Plus, RefreshCw, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { gdlRpc, type HosterAccount } from "../lib/rpc";
import { uiStore } from "../store/uiStore";

const PROVIDERS = [
  { id: "realdebrid", label: "Real-Debrid" },
  { id: "alldebrid", label: "AllDebrid" },
  { id: "torbox", label: "TorBox" },
  { id: "premiumize", label: "Premiumize" },
  { id: "1fichier", label: "1Fichier" },
  { id: "gofile", label: "Gofile" },
  { id: "github", label: "GitHub Token" },
];

export function AccountsSettingsSection() {
  const rpcUrl = useStore(uiStore, (s) => s.rpcUrl);
  const rpcSecret = useStore(uiStore, (s) => s.rpcSecret);
  const cfg = { url: rpcUrl, secret: rpcSecret };
  const qc = useQueryClient();

  const [provider, setProvider] = useState("realdebrid");
  const [label, setLabel] = useState("");
  const [apiKey, setApiKey] = useState("");

  const { data: accounts = [] } = useQuery({
    queryKey: ["gdl", "accounts", rpcUrl],
    queryFn: ({ signal }) => gdlRpc.listAccounts(cfg, signal),
  });

  const { data: hosters = [] } = useQuery({
    queryKey: ["gdl", "hosters", rpcUrl],
    queryFn: ({ signal }) => gdlRpc.listHosters(cfg, signal),
  });

  const invalidate = () =>
    void qc.invalidateQueries({ queryKey: ["gdl", "accounts"] });

  const saveMut = useMutation({
    mutationFn: (acct: HosterAccount) => gdlRpc.saveAccount(cfg, acct),
    onSuccess: () => {
      toast.success("Account saved");
      setLabel("");
      setApiKey("");
      invalidate();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const verifyMut = useMutation({
    mutationFn: (id: string) => gdlRpc.verifyAccount(cfg, id),
    onSuccess: (res) => {
      toast.success(`Verified: ${res.quotaInfo || res.status}`);
      invalidate();
    },
    onError: (err: Error) => {
      toast.error(err.message);
      invalidate();
    },
  });

  const delMut = useMutation({
    mutationFn: (id: string) => gdlRpc.deleteAccount(cfg, id),
    onSuccess: () => {
      toast.info("Account deleted");
      invalidate();
    },
  });

  return (
    <div className="space-y-5">
      <div>
        <h2 className="text-base font-semibold flex items-center gap-2">
          <KeyRound className="size-4 text-[var(--accent)]" />
          Filehosters, Debrid &amp; Accounts
        </h2>
        <p className="text-xs text-[var(--muted)]">
          Configure Debrid API keys (Real-Debrid, AllDebrid, TorBox, Premiumize) and hoster credentials. Secrets are stored in SQLite and masked over RPC.
        </p>
      </div>

      <div className="gdl-card-subtle grid grid-cols-1 gap-3 p-4 sm:grid-cols-3">
        <Select
          fullWidth
          variant="secondary"
          aria-label="Hoster or Debrid provider"
          value={provider}
          onChange={(val) => {
            if (val != null) setProvider(String(val));
          }}
        >
          <Select.Trigger className="text-xs">
            <Select.Value />
            <Select.Indicator />
          </Select.Trigger>
          <Select.Popover>
            <ListBox>
              {PROVIDERS.map((p) => (
                <ListBox.Item key={p.id} id={p.id} textValue={p.label} className="text-xs">
                  {p.label}
                  <ListBox.ItemIndicator />
                </ListBox.Item>
              ))}
            </ListBox>
          </Select.Popover>
        </Select>
        <Input
          value={label}
          onChange={(e) => setLabel(e.target.value)}
          placeholder="Label (optional)"
          className="text-xs"
        />
        <Input
          type="password"
          value={apiKey}
          onChange={(e) => setApiKey(e.target.value)}
          placeholder="API Key / Token"
          className="font-mono text-xs"
        />
        <div className="sm:col-span-3 flex justify-end">
          <Button
            size="sm"
            variant="primary"
            isDisabled={!apiKey.trim() || saveMut.isPending}
            onPress={() =>
              saveMut.mutate({
                provider,
                label: label.trim() || provider,
                apiKey: apiKey.trim(),
                enabled: true,
              })
            }
          >
            <Plus className="size-3.5" />
            Save Account
          </Button>
        </div>
      </div>

      <div className="space-y-2">
        {accounts.length === 0 ? (
          <div className="gdl-card-subtle p-4 text-xs text-[var(--muted)]">
            No accounts configured yet.
          </div>
        ) : (
          accounts.map((a) => (
            <div
              key={a.id}
              className="gdl-card-subtle flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-xs"
            >
              <div className="space-y-0.5">
                <div className="flex items-center gap-2 font-medium">
                  <span>{a.label}</span>
                  <Chip size="sm" variant="soft">
                    {a.provider}
                  </Chip>
                  {a.status === "valid" && (
                    <Chip size="sm" variant="soft" color="success">
                      <CheckCircle2 className="mr-1 size-3" />
                      Valid
                    </Chip>
                  )}
                  {a.status === "invalid" && (
                    <Chip size="sm" variant="soft" color="danger">
                      Invalid
                    </Chip>
                  )}
                </div>
                {a.quotaInfo && (
                  <div className="text-[11px] text-[var(--muted)]">{a.quotaInfo}</div>
                )}
              </div>
              <div className="flex items-center gap-1.5">
                <Button
                  size="sm"
                  variant="secondary"
                  isDisabled={verifyMut.isPending}
                  onPress={() => a.id && verifyMut.mutate(a.id)}
                >
                  <RefreshCw className="size-3.5" />
                  Verify
                </Button>
                <Button
                  size="sm"
                  isIconOnly
                  variant="ghost"
                  onPress={() => a.id && delMut.mutate(a.id)}
                >
                  <Trash2 className="size-3.5" />
                </Button>
              </div>
            </div>
          ))
        )}
      </div>

      {hosters.length > 0 && (
        <div className="gdl-card-subtle p-4 space-y-2">
          <div className="text-xs font-semibold">Built-in Pure-Go Hoster Plugins ({hosters.length})</div>
          <div className="flex flex-wrap gap-1.5">
            {hosters.map((h) => (
              <Chip key={h.name} size="sm" variant="soft">
                {h.name} ({h.domains.join(", ")})
              </Chip>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

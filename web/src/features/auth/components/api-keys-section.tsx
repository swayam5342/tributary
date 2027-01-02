import { useQuery } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";

import type { components } from "@/api/schema";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Field, FormError } from "@/components/field";
import { Button } from "@/components/ui/button";
import { FolderDialog } from "@/features/files/components/dialogs";
import { formatDate } from "@/lib/format";

import { apiKeysQuery, useCreateAPIKey, useRevokeAPIKey } from "../queries";

type APIKey = components["schemas"]["APIKey"];
type Scope = APIKey["scopes"][number];

const SCOPE_LABELS: Record<Scope, string> = {
  "files:read": "Read files",
  "files:write": "Upload and change files",
  "files:encryption": "Turn folder encryption on or off",
  "stats:read": "Read storage stats, without file names",
};

const EXPIRY_CHOICES = [
  { days: "", label: "Never" },
  { days: "30", label: "In 30 days" },
  { days: "90", label: "In 90 days" },
  { days: "365", label: "In a year" },
];

const listFormat = new Intl.ListFormat("en");

function limits(apiKey: APIKey): string {
  const readsFiles = apiKey.scopes.some((scope) => scope !== "stats:read");
  const where = apiKey.folder_name ? `only ${apiKey.folder_name}` : readsFiles ? "all files" : "no files";
  if (!apiKey.expires_at) {
    return where;
  }
  const verb = new Date(apiKey.expires_at) > new Date() ? "expires" : "expired";
  return `${where}, ${verb} ${formatDate(apiKey.expires_at)}`;
}

function KeyRow({ apiKey }: { apiKey: APIKey }) {
  const revoke = useRevokeAPIKey();
  const [confirming, setConfirming] = useState(false);
  const used = apiKey.last_used_at ? `last used ${formatDate(apiKey.last_used_at)}` : "never used";

  return (
    <li className="space-y-2 py-3 first:pt-0">
      <div className="flex items-center justify-between gap-4">
        <div className="min-w-0">
          <p className="truncate text-sm font-medium">{apiKey.name}</p>
          <p className="truncate text-sm text-muted-foreground">
            {apiKey.prefix}…, {listFormat.format(apiKey.scopes.map((s) => SCOPE_LABELS[s]))}, {used}
          </p>
          <p className="truncate text-sm text-muted-foreground">{limits(apiKey)}</p>
        </div>
        <Button variant="outline" size="sm" onClick={() => setConfirming(true)}>
          Revoke
        </Button>
      </div>
      {confirming && (
        <ConfirmDialog
          title={`Revoke ${apiKey.name}?`}
          text="Anything using this key stops working right away."
          action="Revoke key"
          pending={revoke.isPending}
          error={revoke.error?.message}
          onConfirm={() => revoke.mutate(apiKey.id, { onSuccess: () => setConfirming(false) })}
          onClose={() => {
            setConfirming(false);
            revoke.reset();
          }}
        />
      )}
    </li>
  );
}

function NewKey({ token, onDone }: { token: string; onDone: () => void }) {
  const [copied, setCopied] = useState(false);

  async function handleCopy() {
    await navigator.clipboard.writeText(token);
    setCopied(true);
  }

  return (
    <div className="space-y-3 rounded-2xl bg-card p-4">
      <p className="text-sm font-medium">Copy this key now. It won't be shown again.</p>
      <code className="block overflow-x-auto rounded-lg bg-raised p-2 text-sm">{token}</code>
      <div className="flex gap-2">
        <Button variant="outline" size="sm" onClick={() => void handleCopy()}>
          {copied ? "Copied" : "Copy key"}
        </Button>
        <Button variant="ghost" size="sm" onClick={onDone}>
          Done
        </Button>
      </div>
    </div>
  );
}

export function APIKeysSection() {
  const { data: keys, isPending, isError } = useQuery(apiKeysQuery);
  const create = useCreateAPIKey();
  const [name, setName] = useState("");
  const [scopes, setScopes] = useState<Scope[]>(["files:read"]);
  const [folder, setFolder] = useState<{ id: string; name: string } | null>(null);
  const [choosing, setChoosing] = useState(false);
  const [days, setDays] = useState("");
  const [token, setToken] = useState<string | null>(null);

  function toggle(scope: Scope, on: boolean) {
    setScopes((current) => (on ? [...current, scope] : current.filter((s) => s !== scope)));
  }

  function handleSubmit(event: FormEvent) {
    event.preventDefault();
    create.mutate(
      { name, scopes, folder_id: folder?.id ?? null, expires_in_days: days ? Number(days) : null },
      {
        onSuccess: (created) => {
          setToken(created.token);
          setName("");
          setFolder(null);
        },
      },
    );
  }

  return (
    <>
      <p className="text-sm text-muted-foreground">
        Keys let scripts work with your files. They can move files to the trash, but they can't delete
        anything forever or change your account.
      </p>
      {isPending && <p className="text-sm text-muted-foreground">Loading your keys…</p>}
      {isError && <FormError message="Your keys couldn't be loaded. Reload the page to try again." />}
      {keys && keys.length > 0 && (
        <ul className="divide-y">
          {keys.map((apiKey) => (
            <KeyRow key={apiKey.id} apiKey={apiKey} />
          ))}
        </ul>
      )}
      {token && <NewKey token={token} onDone={() => setToken(null)} />}
      <form onSubmit={handleSubmit} className="max-w-sm space-y-4">
        <Field
          id="api-key-name"
          label="Key name"
          hint="What will use this key."
          required
          value={name}
          onChange={(event) => setName(event.target.value)}
        />
        <fieldset className="space-y-2">
          <legend className="text-sm font-medium">Permissions</legend>
          {(Object.keys(SCOPE_LABELS) as Scope[]).map((scope) => (
            <label key={scope} className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                className="size-4 accent-primary"
                checked={scopes.includes(scope)}
                disabled={scope === "stats:read" && folder !== null}
                onChange={(event) => toggle(scope, event.target.checked)}
              />
              {SCOPE_LABELS[scope]}
            </label>
          ))}
          {folder && (
            <p className="text-sm text-muted-foreground">
              Stats cover your whole account, so a key limited to a folder can't read them.
            </p>
          )}
        </fieldset>
        <div className="space-y-2">
          <p className="text-sm font-medium">Files it can reach</p>
          <p className="text-sm text-muted-foreground">
            {folder ? (
              <>
                Only <span className="font-medium text-foreground">{folder.name}</span> and what's inside it
              </>
            ) : (
              "All your files"
            )}
          </p>
          <div className="flex gap-2">
            <Button type="button" variant="outline" size="sm" onClick={() => setChoosing(true)}>
              {folder ? "Choose another folder" : "Limit to a folder"}
            </Button>
            {folder && (
              <Button type="button" variant="ghost" size="sm" onClick={() => setFolder(null)}>
                Allow all files
              </Button>
            )}
          </div>
        </div>
        <div className="space-y-2">
          <label htmlFor="api-key-expiry" className="block text-sm font-medium">
            Expires
          </label>
          <select
            id="api-key-expiry"
            className="h-9 max-w-full rounded-full bg-card px-3 text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring"
            value={days}
            onChange={(event) => setDays(event.target.value)}
          >
            {EXPIRY_CHOICES.map((choice) => (
              <option key={choice.days} value={choice.days}>
                {choice.label}
              </option>
            ))}
          </select>
        </div>
        <FormError message={create.error?.message} />
        <Button type="submit" variant="outline" disabled={create.isPending}>
          Create key
        </Button>
      </form>
      {choosing && (
        <FolderDialog
          title="Limit the key to a folder"
          onChoose={(chosen) => {
            setFolder(chosen);
            toggle("stats:read", false);
            setChoosing(false);
          }}
          onClose={() => setChoosing(false)}
        />
      )}
    </>
  );
}

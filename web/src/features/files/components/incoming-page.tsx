import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { useState } from "react";

import { FormError } from "@/components/field";
import { Button } from "@/components/ui/button";
import { usableConnections } from "@/features/storage/pool";
import { connectionsQuery } from "@/features/storage/queries";
import { formatBytes } from "@/lib/format";
import { clearInbox, readInbox } from "@/lib/share-inbox";

import { useUploads } from "../uploads";
import { FolderBrowser } from "./dialogs";

const SHOWN = 8;

/**
 * Where files shared from a phone's share menu land. Nothing uploads until the person
 * chooses a folder and presses Upload, because any page could post files here.
 */
export function IncomingPage({ lost }: { lost: boolean }) {
  const { data: files, isPending, isError } = useQuery({ queryKey: ["share-inbox"], queryFn: readInbox, gcTime: 0 });
  const { data: connections } = useQuery(connectionsQuery);
  const { add } = useUploads();
  const navigate = useNavigate();
  const [folderId, setFolderId] = useState<string | undefined>(undefined);
  const [busy, setBusy] = useState(false);
  const hasAccounts = usableConnections(connections).length > 0;

  async function finish(upload: boolean) {
    setBusy(true);
    if (upload && files) {
      add(files, folderId);
    }
    await clearInbox();
    void navigate({ to: "/", search: upload && folderId ? { folder: folderId } : {} });
  }

  if (isPending) {
    return <p className="text-muted-foreground">Loading…</p>;
  }
  if (isError || !files || files.length === 0) {
    return (
      <div className="max-w-lg space-y-2">
        <h1 className="text-2xl font-semibold tracking-tight">Nothing to upload</h1>
        <p className="text-muted-foreground">
          {lost
            ? "The shared files didn't arrive, which can happen just after installing the app. Share them again."
            : "Files you share to Tributary from another app wait here until you choose where they go."}
        </p>
      </div>
    );
  }

  const total = files.reduce((sum, file) => sum + file.size, 0);
  return (
    <div className="max-w-lg space-y-4">
      <h1 className="text-2xl font-semibold tracking-tight">
        Upload {files.length === 1 ? "a shared file" : `${files.length} shared files`}
      </h1>
      <ul className="space-y-1 text-sm">
        {files.slice(0, SHOWN).map((file, index) => (
          <li key={index} className="flex gap-3">
            <span className="min-w-0 flex-1 truncate">{file.name}</span>
            <span className="shrink-0 text-muted-foreground">{formatBytes(file.size)}</span>
          </li>
        ))}
        {files.length > SHOWN && <li className="text-muted-foreground">and {files.length - SHOWN} more</li>}
      </ul>
      <p className="text-sm text-muted-foreground">{formatBytes(total)} in all</p>
      <div className="rounded-2xl bg-card p-4">
        <FolderBrowser label="Upload to" folderId={folderId} onOpen={setFolderId} />
      </div>
      {!hasAccounts && (
        <FormError message="Link a Google account first, on the Storage page. These files will still be here." />
      )}
      <div className="flex flex-wrap gap-2">
        <Button disabled={!hasAccounts || busy} onClick={() => void finish(true)}>
          Upload here
        </Button>
        {!hasAccounts && (
          <Button asChild variant="soft">
            <Link to="/storage">Storage</Link>
          </Button>
        )}
        <Button variant="ghost" disabled={busy} onClick={() => void finish(false)}>
          Discard
        </Button>
      </div>
    </div>
  );
}

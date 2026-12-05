import { useQuery } from "@tanstack/react-query";
import { ChevronLeft, ChevronRight, Download, ExternalLink, Trash2, X } from "lucide-react";
import { useState, type KeyboardEvent } from "react";

import type { components } from "@/api/schema";
import { FormError } from "@/components/field";
import { Button } from "@/components/ui/button";
import { Dialog, DialogBare, DialogClose, DialogPortal, DialogTitle } from "@/components/ui/dialog";
import { formatBytes, formatDate } from "@/lib/format";

import { contentUrl, fileTextQuery, TEXT_PREVIEW_BYTES } from "../queries";
import { fileIcon } from "./file-icon";

type File = components["schemas"]["File"];

function CantShow({ file, text }: { file: File; text: string }) {
  const Icon = fileIcon(file.content_type);
  return (
    <div className="grid justify-items-center gap-3 text-center text-muted-foreground">
      <Icon className="size-16" />
      <p>{text}</p>
    </div>
  );
}

/** A text file, put on the page as text, so nothing in it can run. */
function TextStage({ file }: { file: File }) {
  const { data, isPending, isError } = useQuery(fileTextQuery(file.id));
  if (isPending) {
    return <p className="text-muted-foreground">Loading…</p>;
  }
  if (isError) {
    return <CantShow file={file} text="This file couldn't be loaded from its account." />;
  }
  if (data === null) {
    return <CantShow file={file} text="This file isn't text. Download it to open it." />;
  }
  return (
    <div className="grid size-full grid-rows-[minmax(0,1fr)_auto] gap-2">
      {/* oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- so the keyboard can scroll it. */}
      {/* Long lines wrap, because a sideways scroll is easy to miss where scrollbars are hidden. */}
      <pre tabIndex={0} className="overflow-auto rounded-[14px] bg-card px-14 py-4 font-mono text-[13px] leading-relaxed wrap-anywhere whitespace-pre-wrap outline-none">
        {data}
      </pre>
      {file.size > TEXT_PREVIEW_BYTES && (
        <p className="text-center text-xs text-faint">Showing the first {formatBytes(TEXT_PREVIEW_BYTES)}. Download it to see the rest.</p>
      )}
    </div>
  );
}

/** What can be shown of a file. It's keyed by file, so a failed load doesn't stick. */
function Stage({ file }: { file: File }) {
  const [failed, setFailed] = useState(false);
  const url = contentUrl(file.id, true);

  if (file.preview === "text") {
    return <TextStage file={file} />;
  }
  if (!failed && file.preview === "image") {
    return (
      <img src={url} alt={file.name} className="max-h-full max-w-full object-contain" onError={() => setFailed(true)} />
    );
  }
  if (!failed && file.preview === "video") {
    return (
      // oxlint-disable-next-line jsx-a11y/media-has-caption -- users' own files have no captions.
      <video src={url} controls className="max-h-full max-w-full" onError={() => setFailed(true)} />
    );
  }

  const Icon = fileIcon(file.content_type);
  return (
    <div className="grid justify-items-center gap-3 text-center text-muted-foreground">
      <Icon className="size-16" />
      {failed ? (
        <p>This file couldn't be loaded from its account.</p>
      ) : file.preview === "pdf" ? (
        <Button asChild variant="outline">
          <a href={url} target="_blank" rel="noopener noreferrer">
            <ExternalLink />
            Open in a new tab
          </a>
        </Button>
      ) : (
        <p>This type of file can't be shown here. Download it to open it.</p>
      )}
    </div>
  );
}

interface ViewerProps {
  file: File;
  previous: File | undefined;
  next: File | undefined;
  accountName: (connectionId: string) => string;
  trashError: string | undefined;
  onShow: (file: File) => void;
  onTrash: (file: File) => void;
  onClose: () => void;
}

/** Shows one file at full size, with the arrow keys moving through the folder. */
export function Viewer({ file, previous, next, accountName, trashError, onShow, onTrash, onClose }: ViewerProps) {
  function handleKeyDown(event: KeyboardEvent) {
    // A focused video uses the arrow keys to seek.
    if (event.target instanceof HTMLVideoElement) {
      return;
    }
    if (event.key === "ArrowLeft" && previous) {
      onShow(previous);
    }
    if (event.key === "ArrowRight" && next) {
      onShow(next);
    }
  }

  const details: [string, string][] = [
    ["Size", formatBytes(file.size)],
    ["Type", file.content_type],
    ["Stored in", file.parts > 0 ? `${file.parts} parts, across accounts` : accountName(file.connection_id)],
    ["Added", formatDate(file.created_at)],
    ...(file.encrypted ? ([["Encryption", "Google only has this file encrypted"]] as [string, string][]) : []),
    ...copyDetails(),
  ];

  /** Where the second copy is. A split file's parts are copied one by one, each elsewhere. */
  function copyDetails(): [string, string][] {
    if (file.parts > 0 && file.copied_parts === file.parts) {
      return [["Copy", "Every part, each in another account"]];
    }
    if (file.parts > 0 && (file.copied_parts > 0 || file.keep_copy)) {
      return [["Copy", `${file.copied_parts} of ${file.parts} parts so far`]];
    }
    if (file.copy_connection_id) {
      return [["Copy in", accountName(file.copy_connection_id)]];
    }
    return file.keep_copy ? [["Copy", "Not made yet"]] : [];
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogPortal>
        <DialogBare
          aria-describedby={undefined}
          onKeyDown={handleKeyDown}
          onPointerDownOutside={(event) => {
            // Undo sits outside the dialog, and pressing it shouldn't close the viewer.
            if (event.target instanceof Element && event.target.closest("[data-toast]")) {
              event.preventDefault();
            }
          }}
          className="fixed inset-0 z-50 grid grid-cols-[minmax(0,1fr)] grid-rows-[56px_minmax(0,1fr)_auto] bg-background outline-none md:grid-cols-[minmax(0,1fr)_300px] md:grid-rows-[56px_minmax(0,1fr)]"
        >
          <div className="col-span-full flex min-w-0 items-center gap-2 border-b px-4">
            <DialogTitle className="min-w-0 flex-1 truncate text-sm font-medium">{file.name}</DialogTitle>
            <Button asChild variant="ghost" size="icon" aria-label={`Download ${file.name}`}>
              <a href={contentUrl(file.id, false)} download>
                <Download />
              </a>
            </Button>
            <Button variant="ghost" size="icon" aria-label={`Move ${file.name} to the trash`} onClick={() => onTrash(file)}>
              <Trash2 />
            </Button>
            <DialogClose asChild>
              <Button variant="ghost" size="icon" aria-label="Close">
                <X />
              </Button>
            </DialogClose>
          </div>
          {/* One cell of definite size, so a long text file scrolls inside it instead of running off the page. */}
          <div className="relative grid min-h-0 grid-cols-[minmax(0,1fr)] grid-rows-[minmax(0,1fr)] place-items-center p-4">
            <Stage key={file.id} file={file} />
            {previous && (
              <Button variant="outline" size="icon" className="absolute top-1/2 left-4 -translate-y-1/2" aria-label="Previous file" onClick={() => onShow(previous)}>
                <ChevronLeft />
              </Button>
            )}
            {next && (
              <Button variant="outline" size="icon" className="absolute top-1/2 right-4 -translate-y-1/2" aria-label="Next file" onClick={() => onShow(next)}>
                <ChevronRight />
              </Button>
            )}
          </div>
          <aside className="max-h-[34svh] overflow-y-auto border-t p-4 md:max-h-none md:border-t-0 md:border-l md:p-5">
            <h2 className="mb-3.5 hidden text-base font-semibold md:block">Details</h2>
            <dl className="grid grid-cols-2 gap-3 md:grid-cols-1">
              {details.map(([label, value]) => (
                <div key={label} className="min-w-0">
                  <dt className="text-xs text-faint">{label}</dt>
                  <dd className="text-sm break-words">{value}</dd>
                </div>
              ))}
            </dl>
            <div className="mt-3">
              <FormError message={trashError} />
            </div>
          </aside>
        </DialogBare>
      </DialogPortal>
    </Dialog>
  );
}

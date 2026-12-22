/**
 * Files shared to the installed app from a phone's share menu. public/sw.js puts them in
 * this cache, one response per file with its name and modified time in headers, and they
 * stay until they're uploaded or dropped.
 */
const INBOX = "tributary-share-inbox";

export async function readInbox(): Promise<File[]> {
  // Opening a cache makes it, so look first and leave nothing behind.
  if (!("caches" in window) || !(await caches.has(INBOX))) {
    return [];
  }
  const inbox = await caches.open(INBOX);
  const index = (request: Request) => Number(new URL(request.url).pathname.split("/").pop());
  const requests = (await inbox.keys()).toSorted((a, b) => index(a) - index(b));
  const files: File[] = [];
  for (const request of requests) {
    const response = await inbox.match(request);
    if (!response) {
      continue;
    }
    const blob = await response.blob();
    files.push(
      new File([blob], decodeURIComponent(response.headers.get("X-Name") ?? "") || "Shared file", {
        type: blob.type,
        lastModified: Number(response.headers.get("X-Modified")) || Date.now(),
      }),
    );
  }
  return files;
}

/** Empties the inbox. Files already read from it stay readable, because a Blob holds its own data. */
export async function clearInbox(): Promise<void> {
  if ("caches" in window) {
    await caches.delete(INBOX);
  }
}

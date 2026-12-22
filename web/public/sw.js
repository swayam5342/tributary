// Makes Tributary an app a phone can install. It keeps the app's own files, so it opens
// without a network, and takes in files shared to it from the share menu. It never
// touches /api or /health: signed-in data and file contents stay out of its caches.
// web/src/lib/share-inbox.ts reads the inbox, with the same names.

const SHELL = "tributary-shell-v1";
const INBOX = "tributary-share-inbox";
const PAGE = "/";
// Files the page needs before it can draw that aren't under assets/, so their names
// don't change. theme.js picks the theme before the first paint.
const SHELL_FILES = ["/theme.js", "/tributary-favicon.svg"];

self.addEventListener("install", (event) => {
  event.waitUntil(keepPage(fetch(PAGE, { cache: "no-cache" })));
  // Pages load from the network first, so a new worker can take over at once.
  self.skipWaiting();
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    (async () => {
      for (const name of await caches.keys()) {
        if (name.startsWith("tributary-shell-") && name !== SHELL) {
          await caches.delete(name);
        }
      }
      await self.clients.claim();
    })(),
  );
});

self.addEventListener("fetch", (event) => {
  const request = event.request;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) {
    return;
  }
  if (request.method === "POST" && url.pathname === "/share") {
    event.respondWith(receiveShare(request));
    return;
  }
  if (request.method !== "GET" || url.pathname === "/health" || url.pathname === "/api" || url.pathname.startsWith("/api/")) {
    return;
  }
  // Pages are the app's routes. A file such as the Drive picker loads as itself.
  if (request.mode === "navigate" && !url.pathname.includes(".")) {
    event.respondWith(page(request, event));
    return;
  }
  if (SHELL_FILES.includes(url.pathname)) {
    event.respondWith(shellFile(request));
    return;
  }
  // Vite names these by their contents, so a kept copy is never out of date.
  if (url.pathname.startsWith("/assets/")) {
    event.respondWith(asset(request));
  }
});

/** The page from the network, kept for when there isn't one. */
async function page(request, event) {
  try {
    const response = await fetch(request);
    if (response.ok && (response.headers.get("Content-Type") ?? "").startsWith("text/html")) {
      event.waitUntil(keepPage(Promise.resolve(response.clone())));
    }
    return response;
  } catch {
    return (await caches.match(PAGE, { cacheName: SHELL })) ?? Response.error();
  }
}

/** A shell file from the network, so a new build's copy wins, and the kept one offline. */
async function shellFile(request) {
  const cache = await caches.open(SHELL);
  try {
    const response = await fetch(request);
    if (response.ok) {
      await cache.put(request, response.clone());
    }
    return response;
  } catch {
    return (await cache.match(request)) ?? Response.error();
  }
}

async function asset(request) {
  const cache = await caches.open(SHELL);
  const kept = await cache.match(request);
  if (kept) {
    return kept;
  }
  const response = await fetch(request);
  if (response.ok) {
    await cache.put(request, response.clone());
  }
  return response;
}

/**
 * Keeps the page and the scripts and styles it names, and drops scripts and styles from
 * an older build. Fonts and pictures stay: the styles name them, not the page.
 */
async function keepPage(fetched) {
  const response = await fetched;
  if (!response.ok) {
    return;
  }
  const html = await response.clone().text();
  const named = new Set((html.match(/\/assets\/[^"'\s>]+/g) ?? []).map((path) => new URL(path, self.location.origin).href));
  const cache = await caches.open(SHELL);
  await cache.put(PAGE, response);
  for (const href of [...named, ...SHELL_FILES.map((path) => new URL(path, self.location.origin).href)]) {
    if (!(await cache.match(href))) {
      await cache.add(href).catch(() => {});
    }
  }
  for (const request of await cache.keys()) {
    if (/\/assets\/.+\.(js|css)$/.test(request.url) && !named.has(request.url)) {
      await cache.delete(request);
    }
  }
}

/**
 * Takes files from the share menu and keeps them until the app asks where they go.
 * Nothing is uploaded here: the app shows what arrived and uploads only when asked,
 * so a page that posts here can't put files in someone's storage.
 */
async function receiveShare(request) {
  let files = [];
  try {
    const form = await request.formData();
    files = form.getAll("files").filter((value) => value instanceof File);
  } catch {
    // An unreadable post leaves an empty inbox, which the app explains.
  }
  const inbox = await caches.open(INBOX);
  for (const old of await inbox.keys()) {
    await inbox.delete(old);
  }
  let index = 0;
  for (const file of files) {
    await inbox.put(
      `/share-inbox/${index++}`,
      new Response(file, {
        headers: {
          "Content-Type": file.type || "application/octet-stream",
          "X-Name": encodeURIComponent(file.name),
          "X-Modified": String(file.lastModified),
        },
      }),
    );
  }
  return Response.redirect("/share", 303);
}

// An alert from the server, already decrypted by the browser. It's shown even when the
// app is closed, which is what a push is for.
self.addEventListener("push", (event) => {
  let alert = {};
  try {
    alert = event.data?.json() ?? {};
  } catch {
    // Something unreadable still gets a notification, because a push must show one.
  }
  event.waitUntil(
    self.registration.showNotification(alert.title || "Tributary", {
      body: alert.body || "",
      icon: "/icon-192.png",
      // A newer alert of the same kind replaces the older one.
      tag: alert.event || "alert",
      data: { url: alert.url || "/" },
    }),
  );
});

// Opens the page the alert is about, in a window already open if there is one.
self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const target = new URL(event.notification.data?.url || "/", self.location.origin);
  // Only the app's own pages, whatever the message said.
  const url = target.origin === self.location.origin ? target.href : self.location.origin + "/";
  event.waitUntil(
    (async () => {
      for (const client of await self.clients.matchAll({ type: "window", includeUncontrolled: true })) {
        if (new URL(client.url).origin === self.location.origin) {
          await client.focus();
          return client.navigate(url).catch(() => undefined);
        }
      }
      return self.clients.openWindow(url);
    })(),
  );
});

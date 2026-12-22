import { createRoute } from "@tanstack/react-router";

import { authedRoute } from "@/features/auth/routes";

import { DuplicatesPage } from "./components/duplicates-page";
import { FilesPage } from "./components/files-page";
import { IncomingPage } from "./components/incoming-page";
import { LinksPage } from "./components/links-page";
import { TrashPage } from "./components/trash-page";

export const filesRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: "/",
  validateSearch: (search): { folder?: string; q?: string } => ({
    folder: typeof search.folder === "string" ? search.folder : undefined,
    q: typeof search.q === "string" && search.q !== "" ? search.q : undefined,
  }),
  component: function FilesRoute() {
    const { folder, q } = filesRoute.useSearch();
    return <FilesPage folderId={folder} query={q} />;
  },
});

/** Where the installed app's share target lands. public/sw.js and web/server/app.mjs send it here. */
export const incomingRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: "/share",
  validateSearch: (search): { lost?: true } => (search.lost === 1 || search.lost === "1" ? { lost: true } : {}),
  component: function IncomingRoute() {
    const { lost } = incomingRoute.useSearch();
    return <IncomingPage lost={lost === true} />;
  },
});

export const recentRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: "/recent",
  component: function RecentRoute() {
    return <FilesPage folderId={undefined} query={undefined} list="recent" />;
  },
});

export const starredRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: "/starred",
  component: function StarredRoute() {
    return <FilesPage folderId={undefined} query={undefined} list="starred" />;
  },
});

export const duplicatesRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: "/duplicates",
  component: DuplicatesPage,
});

export const trashRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: "/trash",
  component: TrashPage,
});

export const linksRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: "/links",
  component: LinksPage,
});

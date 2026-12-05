import type { Metadata } from "next";
import Link from "next/link";

import { SiteFooter, SiteNav } from "@/components/site";

export const metadata: Metadata = {
  title: "Page not found",
};

export default function NotFound() {
  return (
    <>
      <SiteNav />
      <main className="not-found">
        <h1>This page isn&apos;t here</h1>
        <p>It may have moved, or the address may be mistyped.</p>
        <div className="not-found-actions">
          <Link className="button" href="/">
            Go to the home page
          </Link>
          <Link className="button soft" href="/self-host">
            Self-hosting guide
          </Link>
        </div>
      </main>
      <SiteFooter />
    </>
  );
}

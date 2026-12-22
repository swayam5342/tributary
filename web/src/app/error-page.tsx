import { useEffect } from "react";

import { useOnline } from "@/lib/online";

import { CenteredPage } from "./centered-page";

export function ErrorPage() {
  const online = useOnline();
  // The installed app opens from its own copy with no network. It starts again by itself
  // once there is one.
  useEffect(() => {
    const reload = () => window.location.reload();
    window.addEventListener("online", reload);
    return () => window.removeEventListener("online", reload);
  }, []);

  return (
    <CenteredPage>
      <div className="space-y-2">
        {online ? (
          <>
            <h1 className="text-2xl font-semibold tracking-tight">Tributary can't reach its server</h1>
            <p className="text-muted-foreground">Check that the server is running, then reload the page.</p>
          </>
        ) : (
          <>
            <h1 className="text-2xl font-semibold tracking-tight">You're offline</h1>
            <p className="text-muted-foreground">Tributary opens again by itself once you're back online.</p>
          </>
        )}
      </div>
    </CenteredPage>
  );
}

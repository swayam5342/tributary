import { useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { FormError } from "@/components/field";
import { Button } from "@/components/ui/button";
import { describeDevice } from "@/features/auth/device";
import { recall, remember } from "@/lib/remember";

import { pushQuery, useAddPushDevice, useRemovePushDevice, useTestAlerts } from "./queries";

// Which saved device is this browser, because the server never sends an endpoint back.
const DEVICE_KEY = "dextro.push-device";

const supported = "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
// The same test main.tsx uses to register the worker, which the dev server and the demo don't.
const hasWorker = import.meta.env.PROD && import.meta.env.BASE_URL === "/";
// iOS only offers push to an app added to the Home Screen.
const iosInBrowser = /iPhone|iPad/.test(navigator.userAgent) && !matchMedia("(display-mode: standalone)").matches;

function keyBytes(base64url: string): Uint8Array<ArrayBuffer> {
  const plain = atob(base64url.replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(plain, (c) => c.charCodeAt(0));
}

async function subscribe(publicKey: string): Promise<PushSubscriptionJSON> {
  const registration = await navigator.serviceWorker.getRegistration();
  if (!registration) {
    throw new Error("Notifications need the app to finish loading. Reload the page and try again.");
  }
  if ((await Notification.requestPermission()) !== "granted") {
    throw new Error("Notifications weren't allowed. Allow them for this site in the browser's settings.");
  }
  const options = { userVisibleOnly: true, applicationServerKey: keyBytes(publicKey) };
  try {
    return (await registration.pushManager.subscribe(options)).toJSON();
  } catch {
    // A subscription made with an older server key has to go before a new one can be made.
    await (await registration.pushManager.getSubscription())?.unsubscribe();
    try {
      return (await registration.pushManager.subscribe(options)).toJSON();
    } catch {
      throw new Error("This browser couldn't turn on notifications.");
    }
  }
}

async function unsubscribe() {
  const registration = await navigator.serviceWorker.getRegistration();
  await (await registration?.pushManager.getSubscription())?.unsubscribe();
}

/** Notifications on phones and computers, as well as or instead of an address. */
export function PushDevices({ hasAddress }: { hasAddress: boolean }) {
  // Listed on every browser, so a phone can be removed from a computer that can't subscribe.
  const { data } = useQuery(pushQuery);
  const add = useAddPushDevice();
  const remove = useRemovePushDevice();
  const test = useTestAlerts();
  const [failure, setFailure] = useState<string>();
  const [busy, setBusy] = useState(false);
  const thisDevice = recall(DEVICE_KEY);
  const listed = data?.devices.some((device) => device.id === thisDevice) ?? false;

  async function turnOn() {
    if (!data) {
      return;
    }
    setFailure(undefined);
    setBusy(true);
    try {
      const sub = await subscribe(data.public_key);
      const device = await add.mutateAsync({
        endpoint: sub.endpoint ?? "",
        keys: { p256dh: sub.keys?.p256dh ?? "", auth: sub.keys?.auth ?? "" },
      });
      remember(DEVICE_KEY, device.id);
    } catch (err) {
      setFailure(err instanceof Error ? err.message : "Notifications couldn't be turned on.");
    } finally {
      setBusy(false);
    }
  }

  function turnOff(id: string) {
    remove.mutate(id, {
      onSuccess: () => {
        if (id === thisDevice) {
          remember(DEVICE_KEY, "");
          void unsubscribe();
        }
      },
    });
  }

  let note: string | undefined;
  if (!supported) {
    note = iosInBrowser
      ? "To get notifications on this iPhone or iPad, add Tributary to the Home Screen from Safari's Share menu, then open it from there."
      : "This browser can't show notifications from Tributary.";
  } else if (!hasWorker) {
    note = "This copy of the app can't show notifications.";
  } else if (Notification.permission === "denied" && !listed) {
    note = "Notifications are blocked for this site. Allow them in the browser's settings, then come back.";
  }

  return (
    <div className="space-y-3">
      <h3 className="text-sm font-medium">Notifications</h3>
      {note && <p className="text-sm text-muted-foreground">{note}</p>}
      {data && data.devices.length > 0 && (
        <ul className="space-y-2">
          {data.devices.map((device) => (
            <li key={device.id} className="flex items-center justify-between gap-3 text-sm">
              <span>
                {describeDevice(device.user_agent)}
                {device.id === thisDevice && <span className="text-muted-foreground"> · This device</span>}
              </span>
              <Button variant="ghost" size="sm" disabled={remove.isPending} onClick={() => turnOff(device.id)}>
                Remove
              </Button>
            </li>
          ))}
        </ul>
      )}
      {test.isSuccess && <p className="text-sm text-muted-foreground">Sent. Check that it arrived.</p>}
      <FormError message={failure ?? remove.error?.message ?? test.error?.message} />
      <div className="flex flex-wrap gap-2">
        {data && !listed && !note && (
          <Button variant="outline" size="sm" disabled={busy} onClick={() => void turnOn()}>
            Notify this device
          </Button>
        )}
        {!hasAddress && data && data.devices.length > 0 && (
          <Button variant="outline" size="sm" disabled={test.isPending} onClick={() => test.mutate()}>
            Send a test
          </Button>
        )}
      </div>
    </div>
  );
}

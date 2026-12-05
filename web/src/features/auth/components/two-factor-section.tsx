import { useState, type FormEvent } from "react";

import type { components } from "@/api/schema";
import { Field, FormError } from "@/components/field";
import { Button } from "@/components/ui/button";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { CopyButton } from "@/features/files/components/share-dialog";

import { useDisableTwoFactor, useEnableTwoFactor, useStartTwoFactor } from "../queries";
import { QrCode } from "./qr-code";

type Setup = components["schemas"]["TwoFactorSetup"];

function Cancel({ label = "Cancel" }: { label?: string }) {
  return (
    <DialogClose asChild>
      <Button type="button" variant="soft">
        {label}
      </Button>
    </DialogClose>
  );
}

function RecoveryCodes({ codes }: { codes: string[] }) {
  const text = codes.join("\n") + "\n";

  function download() {
    const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
    const link = document.createElement("a");
    link.href = url;
    link.download = "tributary-recovery-codes.txt";
    link.click();
    URL.revokeObjectURL(url);
  }

  return (
    <>
      <div className="space-y-1.5">
        <DialogTitle className="text-base font-semibold">Save your recovery codes</DialogTitle>
        <DialogDescription className="text-sm text-muted-foreground">
          Each one gets you in once if you lose your phone. Keep them somewhere safe: they won't be shown again.
        </DialogDescription>
      </div>
      <ul className="grid grid-cols-2 gap-x-4 gap-y-1 rounded-md bg-well p-3 font-mono text-sm">
        {codes.map((code) => (
          <li key={code}>{code}</li>
        ))}
      </ul>
      <div className="flex flex-wrap justify-end gap-2">
        <CopyButton text={text} label="Copy recovery codes" />
        <Button variant="soft" size="sm" onClick={download}>
          Download
        </Button>
        <DialogClose asChild>
          <Button size="sm">Done</Button>
        </DialogClose>
      </div>
    </>
  );
}

function TurnOnDialog({ setup, onClose }: { setup: Setup; onClose: () => void }) {
  const enable = useEnableTwoFactor();
  const [code, setCode] = useState("");

  function handleSubmit(event: FormEvent) {
    event.preventDefault();
    enable.mutate(code);
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        {enable.data ? (
          <RecoveryCodes codes={enable.data} />
        ) : (
          <>
            <div className="space-y-1.5">
              <DialogTitle className="text-base font-semibold">Turn on two-factor sign-in</DialogTitle>
              <DialogDescription className="text-sm text-muted-foreground">
                Scan this with an authenticator app, such as Google Authenticator, 1Password or Aegis, then type the
                code it shows. Your other devices will be signed out.
              </DialogDescription>
            </div>
            <div className="flex flex-col items-center gap-3">
              <QrCode text={setup.uri} label="QR code for your authenticator app" />
              <p className="text-center text-xs text-muted-foreground">
                Can't scan it? Enter this key instead:
                <span className="mt-1 block font-mono text-sm break-all text-foreground">{setup.secret}</span>
              </p>
            </div>
            <form onSubmit={handleSubmit} className="space-y-4">
              <Field
                id="two-factor-code"
                label="Code from the app"
                className="bg-raised"
                inputMode="numeric"
                autoComplete="one-time-code"
                required
                value={code}
                onChange={(event) => setCode(event.target.value)}
              />
              <FormError message={enable.error?.message} />
              <div className="flex justify-end gap-2">
                <Cancel />
                <Button type="submit" disabled={enable.isPending}>
                  Turn on
                </Button>
              </div>
            </form>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}

function TurnOffDialog({ hasPassword, onClose }: { hasPassword: boolean; onClose: () => void }) {
  const disable = useDisableTwoFactor();
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");

  function handleSubmit(event: FormEvent) {
    event.preventDefault();
    disable.mutate({ code, ...(hasPassword && { password }) }, { onSuccess: onClose });
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <div className="space-y-1.5">
          <DialogTitle className="text-base font-semibold">Turn off two-factor sign-in?</DialogTitle>
          <DialogDescription className="text-sm text-muted-foreground">
            Signing in will only need {hasPassword ? "your password" : "Google"} again, and your recovery codes stop
            working.
          </DialogDescription>
        </div>
        <form onSubmit={handleSubmit} className="space-y-4">
          {hasPassword && (
            <Field
              id="two-factor-password"
              label="Password"
              type="password"
              className="bg-raised"
              autoComplete="current-password"
              required
              value={password}
              onChange={(event) => setPassword(event.target.value)}
            />
          )}
          <Field
            id="two-factor-off-code"
            label="Code from the app, or a recovery code"
            className="bg-raised"
            autoComplete="one-time-code"
            required
            value={code}
            onChange={(event) => setCode(event.target.value)}
          />
          <FormError message={disable.error?.message} />
          <div className="flex justify-end gap-2">
            <Cancel />
            <Button type="submit" variant="destructive" disabled={disable.isPending}>
              Turn off
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function TwoFactorSection({ enabled, hasPassword }: { enabled: boolean; hasPassword: boolean }) {
  const start = useStartTwoFactor();
  const [setup, setSetup] = useState<Setup | null>(null);
  const [turningOff, setTurningOff] = useState(false);

  return (
    <>
      <p className="text-sm text-muted-foreground">
        {enabled
          ? "On. Signing in asks for a code from your authenticator app."
          : "Ask for a code from an authenticator app as well, whenever you sign in."}
      </p>
      <FormError message={start.error?.message} />
      {enabled ? (
        <Button variant="outline" onClick={() => setTurningOff(true)}>
          Turn off
        </Button>
      ) : (
        <Button variant="outline" disabled={start.isPending} onClick={() => start.mutate(undefined, { onSuccess: setSetup })}>
          Turn on
        </Button>
      )}
      {setup && <TurnOnDialog setup={setup} onClose={() => setSetup(null)} />}
      {turningOff && <TurnOffDialog hasPassword={hasPassword} onClose={() => setTurningOff(false)} />}
    </>
  );
}

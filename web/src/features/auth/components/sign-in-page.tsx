import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { useState, type FormEvent } from "react";

import { ApiError } from "@/api/errors";
import { CenteredPage } from "@/app/centered-page";
import { Field, FormError } from "@/components/field";
import { Button } from "@/components/ui/button";

import { redirectMessage } from "../messages";
import { authConfigQuery, useCompleteSignIn, useLogin } from "../queries";
import { CredentialsForm } from "./credentials-form";

/** The second step, once the password or Google is done and the account wants a code. */
function CodeForm({ onStartAgain }: { onStartAgain: () => void }) {
  const navigate = useNavigate();
  const complete = useCompleteSignIn();
  const [code, setCode] = useState("");
  // The challenge only lasts a few minutes, after which the only way on is the start.
  const expired = complete.error instanceof ApiError && complete.error.code === "two_factor_expired";

  function handleSubmit(event: FormEvent) {
    event.preventDefault();
    complete.mutate(code, { onSuccess: () => navigate({ to: "/", search: {} }) });
  }

  return (
    <form onSubmit={handleSubmit} className="space-y-4">
      <Field
        id="code"
        label="Code from your authenticator app"
        hint="Lost your phone? Type one of your recovery codes instead."
        autoComplete="one-time-code"
        autoFocus
        required
        value={code}
        onChange={(event) => setCode(event.target.value)}
      />
      <FormError message={complete.error?.message} />
      {expired ? (
        <Button type="button" className="w-full" onClick={onStartAgain}>
          Sign in again
        </Button>
      ) : (
        <Button type="submit" className="w-full" disabled={complete.isPending}>
          {complete.isPending ? "Checking…" : "Continue"}
        </Button>
      )}
    </form>
  );
}

export function SignInPage({ redirectError, askForCode }: { redirectError: string | undefined; askForCode: boolean }) {
  const navigate = useNavigate();
  const login = useLogin();
  const { data: config } = useQuery(authConfigQuery);
  const [needsCode, setNeedsCode] = useState(askForCode);

  if (needsCode) {
    return (
      <CenteredPage>
        <h1 className="text-2xl font-semibold tracking-tight">Enter your code</h1>
        <CodeForm
          onStartAgain={() => {
            setNeedsCode(false);
            login.reset();
            void navigate({ to: "/sign-in", search: {} });
          }}
        />
      </CenteredPage>
    );
  }

  return (
    <CenteredPage>
      <h1 className="text-2xl font-semibold tracking-tight">Sign in to your files</h1>
      <FormError message={redirectMessage(redirectError)} />
      <CredentialsForm
        submitLabel="Sign in"
        pendingLabel="Signing in…"
        passwordAutoComplete="current-password"
        pending={login.isPending}
        error={login.error?.message}
        onSubmit={(credentials) =>
          login.mutate(credentials, {
            onSuccess: (result) =>
              "two_factor_required" in result ? setNeedsCode(true) : navigate({ to: "/", search: {} }),
          })
        }
      />
      {config?.google_enabled && (
        <Button asChild variant="outline" className="w-full">
          {/* A full page load: the server redirects this to Google. */}
          <a href="/api/v1/auth/google/start">Continue with Google</a>
        </Button>
      )}
      {config?.registration_open && (
        <p className="text-sm text-muted-foreground">
          New server?{" "}
          <Link to="/register" className="text-foreground underline underline-offset-4">
            Create the admin account
          </Link>
        </p>
      )}
    </CenteredPage>
  );
}

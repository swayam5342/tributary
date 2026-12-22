import { useQuery } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";

import type { components } from "@/api/schema";
import { Choice } from "@/components/choice";
import { Field, FormError } from "@/components/field";
import { Button } from "@/components/ui/button";

import { PushDevices } from "./push-devices";
import { alertsQuery, useRemoveAlerts, useSetAlerts, useTestAlerts } from "./queries";

type Kind = components["schemas"]["AlertKind"];

const KINDS: Record<Kind, { label: string; hint: string }> = {
  ntfy: { label: "ntfy", hint: "The topic's address, such as https://ntfy.sh/your-topic." },
  discord: { label: "Discord", hint: "A channel's webhook address, from its Integrations settings." },
  telegram: { label: "Telegram", hint: "" },
  json: { label: "JSON", hint: "Any address that takes a POST of event, title and message." },
};

/** Telegram is a bot token and a chat, which the server keeps as one sendMessage address. */
function telegramAddress(token: string, chat: string): string {
  return `https://api.telegram.org/bot${token.trim()}/sendMessage?chat_id=${encodeURIComponent(chat.trim())}`;
}

/** Where a person's alerts go. The saved address is never shown again, only its host. */
export function AlertsSection() {
  const { data, isPending, isError } = useQuery(alertsQuery);
  const save = useSetAlerts();
  const remove = useRemoveAlerts();
  const test = useTestAlerts();
  const [editing, setEditing] = useState(false);
  const [kind, setKind] = useState<Kind>("ntfy");
  const [url, setUrl] = useState("");
  const [token, setToken] = useState("");
  const [chat, setChat] = useState("");

  function handleSubmit(event: FormEvent) {
    event.preventDefault();
    test.reset();
    save.mutate(
      { kind, url: kind === "telegram" ? telegramAddress(token, chat) : url },
      {
        onSuccess: () => {
          setEditing(false);
          setUrl("");
          setToken("");
          setChat("");
        },
      },
    );
  }

  return (
    <>
      <p className="text-sm text-muted-foreground">
        Hear when an account can't be reached or is nearly full, when files go missing or change, and when an API key is
        about to expire. Each is sent once, and again only if it clears and comes back. Send them to an app, to this
        phone or computer as notifications, or both.
      </p>
      {isPending && <p className="text-sm text-muted-foreground">Loading…</p>}
      {isError && <FormError message="Your alert settings couldn't be loaded. Reload the page to try again." />}
      {data?.configured && !editing && (
        <div className="space-y-3">
          <p className="text-sm">
            Sending to {KINDS[data.kind ?? "json"].label} at <span className="font-medium">{data.host}</span>
          </p>
          {test.isSuccess && <p className="text-sm text-muted-foreground">Sent. Check that it arrived.</p>}
          <FormError message={test.error?.message ?? remove.error?.message} />
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" size="sm" disabled={test.isPending} onClick={() => test.mutate()}>
              Send a test
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={remove.isPending}
              onClick={() => {
                setKind(data.kind ?? "ntfy");
                setEditing(true);
              }}
            >
              Change
            </Button>
            <Button variant="ghost" size="sm" disabled={remove.isPending} onClick={() => remove.mutate()}>
              Turn off
            </Button>
          </div>
        </div>
      )}
      {data && (!data.configured || editing) && (
        <form onSubmit={handleSubmit} className="max-w-sm space-y-4">
          <fieldset className="space-y-2">
            <legend className="text-sm font-medium">Send to</legend>
            <div className="flex gap-1">
              {(Object.keys(KINDS) as Kind[]).map((k) => (
                <Choice key={k} chosen={kind === k} className="rounded-full px-3 py-1.5 text-sm" onClick={() => setKind(k)}>
                  {KINDS[k].label}
                </Choice>
              ))}
            </div>
          </fieldset>
          {kind === "telegram" ? (
            <>
              <Field
                id="alert-telegram-token"
                label="Bot token"
                hint="From @BotFather when you make the bot. Send the bot a message first, or it can't write to you."
                required
                autoComplete="off"
                spellCheck={false}
                value={token}
                onChange={(event) => setToken(event.target.value)}
              />
              <Field
                id="alert-telegram-chat"
                label="Chat ID"
                hint="Your own ID, a group's (starting with -) or a channel's @name."
                required
                autoComplete="off"
                spellCheck={false}
                value={chat}
                onChange={(event) => setChat(event.target.value)}
              />
            </>
          ) : (
            <Field
              id="alert-url"
              label="Address"
              hint={KINDS[kind].hint}
              type="url"
              required
              autoComplete="off"
              value={url}
              onChange={(event) => setUrl(event.target.value)}
            />
          )}
          <FormError message={save.error?.message} />
          <div className="flex gap-2">
            <Button type="submit" variant="outline" disabled={save.isPending}>
              Save
            </Button>
            {editing && (
              <Button type="button" variant="ghost" onClick={() => setEditing(false)}>
                Cancel
              </Button>
            )}
          </div>
        </form>
      )}
      {data && <PushDevices hasAddress={data.configured} />}
    </>
  );
}

"use client";

import { type FormEvent, useCallback, useMemo, useState } from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ApiError, createCommand, fetchCommands, newIdempotencyKey } from "@/lib/api";
import type { Command, CommandStatus, CreateCommandRequest } from "@/lib/contracts";
import { commandLabel, commandStatusLabel, when } from "@/lib/format";
import { commandTimeline, droneCommands, MAX_INTERVAL_S, MIN_INTERVAL_S, parseIntervalS } from "@/lib/inspector";
import { commands, isFinished, useStore } from "@/lib/stores";
import { cn } from "@/lib/utils";
import { useFleetSnapshot } from "@/lib/ws";

const SHOWN = 20; // commands listed, as GET /api/drones/{id}/commands returns by default

/** A command the server didn't accept. Retrying it reuses its key, so it can't be queued twice. */
interface Failure {
  req: CreateCommandRequest;
  key: string;
  message: string;
  retryable: boolean;
}

/**
 * Issues commands and follows them. Nothing here waits: every click POSTs at once with a fresh
 * Idempotency-Key, and several commands can be in flight. The 202 puts the command in the
 * store as Pending; command events then move it along its timeline.
 */
export function CommandPanel({ droneId }: { droneId: string }) {
  const load = useCallback(
    (signal: AbortSignal) => fetchCommands(droneId, SHOWN, signal).then((list) => commands.upsert(list)),
    [droneId],
  );
  useFleetSnapshot(load);

  const all = useStore(commands);
  const list = useMemo(() => droneCommands(all.values(), droneId, SHOWN), [all, droneId]);

  const [intervalText, setIntervalText] = useState("5");
  const intervalS = parseIntervalS(intervalText);
  const [sending, setSending] = useState(0);
  const [failure, setFailure] = useState<Failure | null>(null);

  function send(req: CreateCommandRequest, key = newIdempotencyKey()) {
    setSending((n) => n + 1);
    createCommand(droneId, req, key)
      .then(
        (cmd) => commands.upsert([cmd]),
        (e: unknown) =>
          setFailure({
            req,
            key,
            message: e instanceof Error ? e.message : "request failed",
            // A 4xx will fail the same way again; a 5xx or a lost connection may not.
            retryable: !(e instanceof ApiError && e.status < 500),
          }),
      )
      .finally(() => setSending((n) => n - 1));
  }

  function submitInterval(e: FormEvent) {
    e.preventDefault();
    if (intervalS !== null) send({ type: "SET_REPORTING_INTERVAL", params: { interval_s: intervalS } });
  }

  return (
    <section aria-labelledby="commands-heading" className="flex min-h-0 flex-col rounded-lg border bg-card">
      <h2 id="commands-heading" className="border-b px-3 py-2.5 text-sm font-semibold">
        Commands
      </h2>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b px-3 py-2">
        <Button size="sm" variant="outline" onClick={() => send({ type: "RETURN_TO_BASE" })}>
          Return to base
        </Button>
        <form onSubmit={submitInterval} className="flex items-center gap-2">
          <label htmlFor="interval-s" className="text-sm text-muted-foreground">
            Reporting interval (s)
          </label>
          <Input
            id="interval-s"
            type="number"
            inputMode="numeric"
            min={MIN_INTERVAL_S}
            max={MAX_INTERVAL_S}
            step={1}
            value={intervalText}
            onChange={(e) => setIntervalText(e.target.value)}
            aria-invalid={intervalS === null}
            aria-describedby={intervalS === null ? "interval-hint" : undefined}
            className="h-7 w-16"
          />
          <Button type="submit" size="sm" variant="outline" disabled={intervalS === null}>
            Set interval
          </Button>
        </form>
        <p role="status" className="ml-auto text-xs text-muted-foreground">
          {sending > 0 && `Sending ${sending}…`}
        </p>
      </div>
      {intervalS === null && (
        <p id="interval-hint" className="border-b px-3 py-1.5 text-xs text-status-critical">
          The interval is whole seconds from {MIN_INTERVAL_S} to {MAX_INTERVAL_S}.
        </p>
      )}
      {failure && (
        <div role="alert" className="flex flex-wrap items-center gap-2 border-b px-3 py-2 text-sm text-status-critical">
          <span className="mr-auto">
            {commandLabel(failure.req)} not sent: {failure.message}
          </span>
          {failure.retryable && (
            <Button
              size="xs"
              variant="outline"
              onClick={() => {
                setFailure(null);
                send(failure.req, failure.key);
              }}
            >
              Retry
            </Button>
          )}
          <Button size="xs" variant="ghost" onClick={() => setFailure(null)}>
            Dismiss
          </Button>
        </div>
      )}
      {list.length === 0 ? (
        <p className="py-8 text-center text-sm text-muted-foreground">No commands yet.</p>
      ) : (
        <ol aria-label="Command history" className="max-h-96 overflow-y-auto">
          {list.map((c) => (
            <CommandRow key={c.id} command={c} />
          ))}
        </ol>
      )}
    </section>
  );
}

const statusTone: Record<CommandStatus, string> = {
  PENDING: "text-status-offline",
  DELIVERED: "text-log-info",
  COMPLETED: "text-status-nominal",
  FAILED: "text-status-critical",
  TIMED_OUT: "text-status-warning",
};

function CommandRow({ command: c }: { command: Command }) {
  return (
    <li className="border-b border-border/50 px-3 py-2 text-sm">
      <div className="flex items-baseline gap-3">
        <span className="flex-1">{commandLabel(c)}</span>
        <span className={cn("text-xs font-medium", statusTone[c.status])}>{commandStatusLabel[c.status]}</span>
      </div>
      <ol aria-label="Timeline" className="mt-0.5 flex flex-wrap gap-x-1.5 text-xs text-muted-foreground tabular-nums">
        {commandTimeline(c).map((s, i) => (
          <li key={s.status}>
            {i > 0 && <span aria-hidden>→ </span>}
            {commandStatusLabel[s.status]} {when(s.at)}
          </li>
        ))}
        {!isFinished(c) && (
          <li>
            · {c.status === "PENDING" ? "awaiting delivery" : "awaiting result"} until {when(c.expires_at)}
          </li>
        )}
      </ol>
      {c.error && <p className="text-xs text-status-critical">{c.error}</p>}
    </li>
  );
}

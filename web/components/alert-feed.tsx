"use client";

import Link from "next/link";
import { memo, useMemo } from "react";

import { AckButton } from "@/components/ack-button";
import { ackAlert } from "@/lib/api";
import type { Alert } from "@/lib/contracts";
import { openAlertsForFeed } from "@/lib/fleet";
import { alertTypeLabel, alertUnit, when } from "@/lib/format";
import { alerts, useStore } from "@/lib/stores";
import { cn } from "@/lib/utils";

/** There is no sign-in, so acknowledgements are recorded under one console name. */
const OPERATOR = "console";

/** Open alerts: ACTIVE first, then ACKNOWLEDGED (dimmed) until they resolve; newest first within each. */
export function AlertFeed() {
  const all = useStore(alerts);
  const open = useMemo(() => openAlertsForFeed(all.values()), [all]);
  return (
    <section aria-labelledby="alerts-heading" className="flex min-h-0 flex-col rounded-lg border bg-card">
      <h2 id="alerts-heading" className="border-b px-3 py-2.5 text-sm font-semibold">
        Active alerts <span className="font-normal text-muted-foreground tabular-nums">({open.length})</span>
      </h2>
      {open.length === 0 ? (
        <p className="py-8 text-center text-sm text-muted-foreground">No open alerts.</p>
      ) : (
        <ul aria-label="Open alerts" className="h-120 overflow-y-auto">
          {open.map((a) => (
            <AlertRow key={a.id} alert={a} />
          ))}
        </ul>
      )}
    </section>
  );
}

const AlertRow = memo(function AlertRow({ alert: a }: { alert: Alert }) {
  const acked = a.status === "ACKNOWLEDGED";
  const unit = alertUnit[a.type];
  return (
    <li className={cn("flex items-start gap-3 border-b border-border/50 px-3 py-2 text-sm", acked && "opacity-60")}>
      <span className={cn("mt-0.5 w-24 shrink-0 text-xs font-medium", acked ? "text-muted-foreground" : "text-status-critical")}>
        {acked ? "Acknowledged" : "Active"}
      </span>
      <div className="min-w-0 flex-1">
        <p>
          <Link href={`/drones/${a.drone_id}`} prefetch={false} className="font-mono hover:underline">
            {a.drone_id}
          </Link>{" "}
          {alertTypeLabel[a.type]}
        </p>
        <p className="text-xs text-muted-foreground tabular-nums">
          now {a.last_value}
          {unit}, peak {a.peak_value}
          {unit}, threshold {a.threshold}
          {unit} · {a.breach_count} {a.breach_count === 1 ? "breach" : "breaches"} · opened {when(a.opened_at)}
          {acked && a.acknowledged_by && ` · by ${a.acknowledged_by}`}
        </p>
      </div>
      {!acked && (
        <AckButton
          label={`Acknowledge ${alertTypeLabel[a.type].toLowerCase()} alert on ${a.drone_id}`}
          ack={() => ackAlert(a.id, OPERATOR)}
          onDone={(updated) => alerts.upsert([updated])}
        />
      )}
    </li>
  );
});

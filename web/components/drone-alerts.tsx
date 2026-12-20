"use client";

import { useCallback, useMemo } from "react";

import { AlertAckButton } from "@/components/ack-button";
import { fetchDroneAlerts } from "@/lib/api";
import type { Alert } from "@/lib/contracts";
import { alertStatusLabel, alertTypeLabel, alertUnit, num, when } from "@/lib/format";
import { droneAlerts } from "@/lib/inspector";
import { alerts, useStore } from "@/lib/stores";
import { cn } from "@/lib/utils";
import { useFleetSnapshot } from "@/lib/ws";

const RESOLVED_SHOWN = 10;

/**
 * The drone's open alerts and its latest resolved ones, with Acknowledge on the ACTIVE ones.
 * History comes from GET /api/alerts; live changes from the drone's alert events.
 */
export function DroneAlerts({ droneId }: { droneId: string }) {
  const load = useCallback(
    (signal: AbortSignal) => fetchDroneAlerts(droneId, signal).then((list) => alerts.upsert(list)),
    [droneId],
  );
  useFleetSnapshot(load);

  const all = useStore(alerts);
  const { open, resolved } = useMemo(() => droneAlerts(all.values(), droneId, RESOLVED_SHOWN), [all, droneId]);

  return (
    <section aria-labelledby="drone-alerts-heading" className="flex min-h-0 flex-col rounded-lg border bg-card">
      <h2 id="drone-alerts-heading" className="border-b px-3 py-2.5 text-sm font-semibold">
        Alerts <span className="font-normal text-muted-foreground tabular-nums">({open.length} open)</span>
      </h2>
      {open.length + resolved.length === 0 ? (
        <p className="py-8 text-center text-sm text-muted-foreground">No alerts for this drone.</p>
      ) : (
        <ul aria-label="Drone alerts" className="max-h-96 overflow-y-auto">
          {[...open, ...resolved].map((a) => (
            <AlertRow key={a.id} alert={a} />
          ))}
        </ul>
      )}
    </section>
  );
}

const statusTone: Record<Alert["status"], string> = {
  ACTIVE: "text-status-critical",
  ACKNOWLEDGED: "text-status-warning",
  RESOLVED: "text-status-nominal",
};

function AlertRow({ alert: a }: { alert: Alert }) {
  const unit = alertUnit[a.type];
  const digits = a.type === "WEAK_SIGNAL" ? 0 : 1;
  return (
    <li className={cn("flex items-start gap-3 border-b border-border/50 px-3 py-2 text-sm", a.status === "RESOLVED" && "opacity-70")}>
      <span className={cn("mt-0.5 w-24 shrink-0 text-xs font-medium", statusTone[a.status])}>{alertStatusLabel[a.status]}</span>
      <div className="min-w-0 flex-1">
        <p>{alertTypeLabel[a.type]}</p>
        <p className="text-xs text-muted-foreground tabular-nums">
          {a.status === "RESOLVED" ? "last" : "now"} {num(a.last_value, unit, digits)}, peak {num(a.peak_value, unit, digits)},
          threshold {num(a.threshold, unit, digits)} · {a.breach_count} {a.breach_count === 1 ? "breach" : "breaches"} ·
          opened {when(a.opened_at)}
          {a.acknowledged_by && ` · acknowledged by ${a.acknowledged_by}`}
          {a.resolved_at && ` · resolved ${when(a.resolved_at)}`}
        </p>
      </div>
      {a.status === "ACTIVE" && <AlertAckButton alert={a} />}
    </li>
  );
}

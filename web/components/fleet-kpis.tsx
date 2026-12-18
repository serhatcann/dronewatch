"use client";

import { useMemo } from "react";

import { fleetKpis } from "@/lib/fleet";
import { alerts, fleet, useStore } from "@/lib/stores";
import { cn } from "@/lib/utils";

/** The four fleet KPIs, computed in the browser from the stores. */
export function FleetKpis() {
  const drones = useStore(fleet);
  const alertMap = useStore(alerts);
  const k = useMemo(() => fleetKpis(drones.values(), alertMap.values()), [drones, alertMap]);
  return (
    <section aria-label="Fleet summary" className="grid grid-cols-2 gap-3 lg:grid-cols-4">
      <Kpi label="Active" value={k.active} detail="online now" tone="text-status-nominal" />
      <Kpi label="Offline" value={k.offline} detail="not reporting" tone="text-status-offline" />
      <Kpi label="Warning" value={k.warning} detail="online, with an open alert" tone="text-status-warning" />
      <Kpi
        label="Active alerts"
        value={k.activeAlerts}
        detail={`${k.acknowledgedAlerts} acknowledged`}
        tone="text-status-critical"
      />
    </section>
  );
}

function Kpi({ label, value, detail, tone }: { label: string; value: number; detail: string; tone: string }) {
  return (
    <div role="group" aria-label={label} className="rounded-lg border bg-card px-4 py-3">
      <p className="text-xs font-medium tracking-wide text-muted-foreground uppercase">{label}</p>
      <p className={cn("mt-1 font-mono text-3xl font-semibold tabular-nums", tone)}>{value}</p>
      <p className="text-xs text-muted-foreground">{detail}</p>
    </div>
  );
}

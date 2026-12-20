"use client";

import Link from "next/link";
import { useCallback, useEffect, useState } from "react";

import { CommandPanel } from "@/components/command-panel";
import { DroneAlerts } from "@/components/drone-alerts";
import { StatusBadge } from "@/components/status-badge";
import { TelemetryChart } from "@/components/telemetry-chart";
import { ApiError, fetchDrone } from "@/lib/api";
import type { DroneView } from "@/lib/contracts";
import { num, opStatusLabel, when } from "@/lib/format";
import { alerts, fleet, useEntity } from "@/lib/stores";
import { narrowFleet, useFleetSnapshot } from "@/lib/ws";

/**
 * One drone. Its details load once from GET /api/drones/{id} (again after a resync), then
 * follow the fleet store, which every drone_state event updates. Each panel loads its own
 * history the same way. While it is open, the fleet topic is narrowed to this drone, so the
 * server sends none of the others' events.
 */
export function DroneInspector({ id }: { id: string }) {
  const drone = useEntity(fleet, id);
  const [missing, setMissing] = useState(false);

  useEffect(() => narrowFleet(id), [id]);

  const load = useCallback(
    (signal: AbortSignal) =>
      fetchDrone(id, signal).then(
        ({ alerts: open, ...d }) => {
          fleet.upsert([d]);
          alerts.upsert(open);
        },
        (e: unknown) => {
          if (e instanceof ApiError && e.status === 404) setMissing(true);
          else throw e;
        },
      ),
    [id],
  );
  useFleetSnapshot(load);

  if (!drone) {
    return (
      <>
        <h1 className="font-mono text-lg font-semibold">{id}</h1>
        <p role="status" className="text-sm text-muted-foreground">
          {missing ? (
            <>
              There is no drone with this ID.{" "}
              <Link href="/" className="underline">
                Back to the fleet
              </Link>
            </>
          ) : (
            "Loading…"
          )}
        </p>
      </>
    );
  }

  return (
    <>
      <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1">
        <h1 className="font-mono text-lg font-semibold">{drone.id}</h1>
        <StatusBadge status={drone.display_status} />
        <span className="text-sm text-muted-foreground">{drone.op_status ? opStatusLabel[drone.op_status] : "No telemetry yet"}</span>
      </div>
      <div className="grid gap-3 xl:grid-cols-[minmax(0,1fr)_minmax(0,3fr)]">
        <DroneDetails drone={drone} />
        <TelemetryChart droneId={drone.id} />
      </div>
      <div className="grid items-start gap-3 xl:grid-cols-2">
        <DroneAlerts droneId={drone.id} />
        <CommandPanel droneId={drone.id} />
      </div>
    </>
  );
}

function DroneDetails({ drone: d }: { drone: DroneView }) {
  const rows: [string, string][] = [
    ["Connectivity", d.connectivity === "ONLINE" ? "Online" : "Offline"],
    ["Operation", d.op_status ? opStatusLabel[d.op_status] : "—"],
    ["Latitude", num(d.lat, "°", 5)],
    ["Longitude", num(d.lon, "°", 5)],
    ["Altitude", num(d.alt_m, " m", 1)],
    ["Battery", num(d.battery_pct, "%", 1)],
    ["Motor temperature", num(d.motor_temp_c, " °C", 1)],
    ["Signal", num(d.signal_dbm, " dBm")],
    ["Firmware", d.firmware_ver],
    ["Last seen", when(d.last_seen_at)],
    ["Reporting interval", d.reporting_interval_ms === null ? "—" : `${d.reporting_interval_ms / 1000} s`],
  ];
  return (
    <section aria-labelledby="details-heading" className="rounded-lg border bg-card">
      <h2 id="details-heading" className="border-b px-3 py-2.5 text-sm font-semibold">
        Details
      </h2>
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 px-3 py-3 text-sm">
        {rows.map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="text-right font-mono tabular-nums">{value}</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

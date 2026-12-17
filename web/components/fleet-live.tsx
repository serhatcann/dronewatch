"use client";

import { useEffect, useMemo, useState } from "react";

import { DroneTable } from "@/components/drone-table";
import { LiveLog } from "@/components/live-log";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { fetchDrones } from "@/lib/api";
import type { DroneView, LogRecord } from "@/lib/contracts";
import { mergeDrones, prependCapped } from "@/lib/live";
import { connectLive } from "@/lib/ws";

const MAX_LOG_LINES = 200;

/**
 * The walking-skeleton dashboard: the drone table from GET /api/drones, kept current by
 * drone_state events, and the raw live log from /ws. Each frame causes at most one state update
 * per kind, and the log is capped.
 */
export function FleetLive() {
  const [drones, setDrones] = useState<ReadonlyMap<string, DroneView>>(() => new Map());
  const [logs, setLogs] = useState<LogRecord[]>([]);

  useEffect(() => {
    const ctrl = new AbortController();
    const stop = connectLive({
      // Refetch the snapshot on every (re)connect (§3.4). Versions decide what wins, so a
      // snapshot that lands after newer live updates doesn't roll them back.
      onOpen: () => {
        fetchDrones(ctrl.signal)
          .then((list) => setDrones((cur) => mergeDrones(cur, list)))
          .catch(() => {}); // the next reconnect retries
      },
      onEvents: (events) => {
        const views: DroneView[] = [];
        const lines: LogRecord[] = [];
        for (const e of events) {
          if (e.type === "drone_state") views.push(e.data);
          else lines.push(e.data);
        }
        if (views.length > 0) setDrones((cur) => mergeDrones(cur, views));
        if (lines.length > 0) setLogs((cur) => prependCapped(cur, lines, MAX_LOG_LINES));
      },
    });
    return () => {
      stop();
      ctrl.abort();
    };
  }, []);

  const rows = useMemo(() => [...drones.values()].sort((a, b) => a.id.localeCompare(b.id)), [drones]);

  return (
    <div className="flex flex-1 flex-col">
      <header className="border-b px-6 py-3">
        <h1 className="text-lg font-semibold tracking-tight">Dronewatch</h1>
      </header>
      <main className="grid flex-1 gap-4 p-4 xl:grid-cols-[3fr_2fr]">
        <Card>
          <CardHeader>
            <CardTitle>Drones ({rows.length})</CardTitle>
          </CardHeader>
          <CardContent>
            <DroneTable drones={rows} />
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>Live log</CardTitle>
          </CardHeader>
          <CardContent>
            <LiveLog lines={logs} />
          </CardContent>
        </Card>
      </main>
    </div>
  );
}

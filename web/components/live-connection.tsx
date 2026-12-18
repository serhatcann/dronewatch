"use client";

import { useEffect } from "react";

import { fetchDrones, fetchOpenAlerts } from "@/lib/api";
import { alerts, fleet, isOpen } from "@/lib/stores";
import { onResync, startLive } from "@/lib/ws";

/**
 * Keeps the app's live connection open, and refetches the fleet snapshots (drones and open
 * alerts) whenever the connection says events may have been missed. Renders nothing.
 */
export function LiveConnection() {
  useEffect(() => {
    let ctrl: AbortController | null = null;
    const off = onResync((topic) => {
      if (topic !== "fleet") return;
      ctrl?.abort();
      const c = (ctrl = new AbortController());
      Promise.all([fetchDrones(c.signal), fetchOpenAlerts(c.signal)])
        .then(([drones, open]) => {
          // Versions decide: a snapshot older than the live updates can't roll them back.
          fleet.upsert(drones);
          alerts.reconcile(open, isOpen);
        })
        .catch(() => {}); // aborted, or the server is down: the next reconnect retries
    });
    const stop = startLive(); // after onResync, so the first connect's resync is heard
    return () => {
      stop();
      off();
      ctrl?.abort();
    };
  }, []);
  return null;
}

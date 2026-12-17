// REST client for the UI API (PLAN.md §3.3). URLs are relative: the gateway serves the UI and
// /api from one origin (D-08), so nothing is baked in at build time.

import type { DroneView } from "./contracts";

export async function fetchDrones(signal?: AbortSignal): Promise<DroneView[]> {
  const res = await fetch("/api/drones", { signal, cache: "no-store" });
  if (!res.ok) throw new Error(`GET /api/drones: ${res.status}`);
  return (await res.json()) as DroneView[];
}

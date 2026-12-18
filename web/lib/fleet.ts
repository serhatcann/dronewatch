// Pure fleet views for the dashboard: the KPIs, the drone list's filters, and the alert feed's
// order. Everything is derived in the browser from the stores (there is no summary endpoint).

import type { Alert, DisplayStatus, DroneView } from "./contracts";

export interface FleetKpis {
  active: number; // ONLINE drones: the spec's "total active" means online
  offline: number;
  warning: number;
  activeAlerts: number; // ACTIVE: open and not yet acknowledged
  acknowledgedAlerts: number;
}

export function fleetKpis(drones: Iterable<DroneView>, alerts: Iterable<Alert>): FleetKpis {
  const k: FleetKpis = { active: 0, offline: 0, warning: 0, activeAlerts: 0, acknowledgedAlerts: 0 };
  for (const d of drones) {
    if (d.connectivity === "ONLINE") k.active++;
    else k.offline++;
    if (d.display_status === "WARNING") k.warning++;
  }
  for (const a of alerts) {
    if (a.status === "ACTIVE") k.activeAlerts++;
    if (a.status === "ACKNOWLEDGED") k.acknowledgedAlerts++;
  }
  return k;
}

export interface DroneFilter {
  status: DisplayStatus | "ALL";
  hasAlerts: boolean;
  search: string; // a case-insensitive substring of the drone ID
}

/** The drones that pass the filter, ordered by ID. */
export function filterDrones(drones: Iterable<DroneView>, f: DroneFilter): DroneView[] {
  const search = f.search.trim().toLowerCase();
  const out: DroneView[] = [];
  for (const d of drones) {
    if (f.status !== "ALL" && d.display_status !== f.status) continue;
    if (f.hasAlerts && d.open_alerts === 0) continue;
    if (search && !d.id.toLowerCase().includes(search)) continue;
    out.push(d);
  }
  return out.sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
}

/** The open alerts for the feed: ACTIVE before ACKNOWLEDGED, then newest first. */
export function openAlertsForFeed(alerts: Iterable<Alert>): Alert[] {
  const open: Alert[] = [];
  for (const a of alerts) if (a.status !== "RESOLVED") open.push(a);
  return open.sort((a, b) => {
    if (a.status !== b.status) return a.status === "ACTIVE" ? -1 : 1;
    return Date.parse(b.opened_at) - Date.parse(a.opened_at);
  });
}

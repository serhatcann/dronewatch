// Pure views for the Drone Inspector: one drone's alerts and commands, picked from the shared
// stores, and a command's timeline.

import type { Alert, Command, CommandStatus } from "./contracts";
import { openAlertsForFeed } from "./fleet";

/** A drone's open alerts (ACTIVE first, then newest first) and its latest resolved ones (newest first). */
export function droneAlerts(all: Iterable<Alert>, droneId: string, resolvedLimit: number): { open: Alert[]; resolved: Alert[] } {
  const mine: Alert[] = [];
  const resolved: Alert[] = [];
  for (const a of all) {
    if (a.drone_id !== droneId) continue;
    if (a.status === "RESOLVED") resolved.push(a);
    else mine.push(a);
  }
  resolved.sort((a, b) => Date.parse(b.resolved_at ?? b.updated_at) - Date.parse(a.resolved_at ?? a.updated_at));
  return { open: openAlertsForFeed(mine), resolved: resolved.slice(0, resolvedLimit) };
}

/** A drone's latest commands, newest first. */
export function droneCommands(all: Iterable<Command>, droneId: string, limit: number): Command[] {
  const mine: Command[] = [];
  for (const c of all) if (c.drone_id === droneId) mine.push(c);
  // IDs are UUIDv7, so they sort by creation too and break ties within a millisecond.
  mine.sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at) || (a.id < b.id ? 1 : -1));
  return mine.slice(0, limit);
}

export interface Step {
  status: CommandStatus;
  at: string;
}

/**
 * The steps a command has been through, with their times: PENDING, then DELIVERED if it was,
 * then how it ended. A TIMED_OUT command's last change was its timing out, so updated_at dates it.
 */
export function commandTimeline(c: Command): Step[] {
  const steps: Step[] = [{ status: "PENDING", at: c.created_at }];
  if (c.delivered_at) steps.push({ status: "DELIVERED", at: c.delivered_at });
  if ((c.status === "COMPLETED" || c.status === "FAILED") && c.completed_at) steps.push({ status: c.status, at: c.completed_at });
  if (c.status === "TIMED_OUT") steps.push({ status: c.status, at: c.updated_at });
  return steps;
}

/** The drone accepts reporting intervals of 1 to 60 s. */
export const MIN_INTERVAL_S = 1;
export const MAX_INTERVAL_S = 60;

/** The interval typed in the command panel as whole seconds, or null unless it is 1 to 60. */
export function parseIntervalS(text: string): number | null {
  if (!/^\d+$/.test(text.trim())) return null;
  const n = Number(text);
  return n >= MIN_INTERVAL_S && n <= MAX_INTERVAL_S ? n : null;
}

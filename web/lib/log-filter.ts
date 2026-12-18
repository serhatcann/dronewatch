// Log filtering, as the server does it for the logs topic (§3.4), so a filter change applies to
// the lines already on screen without waiting for the server.

import type { Level, LogFilter, LogRecord, Source } from "./contracts";

const rank: Record<Level, number> = { DEBUG: 0, INFO: 1, WARN: 2, ERROR: 3, CRITICAL: 4 };

/** The UI's severity choices. Each is a minimum level; Critical means ERROR and CRITICAL (§3.4). */
export type Severity = "all" | "info" | "warn" | "critical";

const minLevel: Record<Severity, Level | undefined> = {
  all: undefined,
  info: "INFO",
  warn: "WARN",
  critical: "ERROR",
};

/** Builds the wire filter, leaving out what matches everything. */
export function logFilter(severity: Severity, source: Source | "all", drone: string): LogFilter {
  const f: LogFilter = {};
  if (minLevel[severity]) f.min_level = minLevel[severity];
  if (source !== "all") f.source = source;
  if (drone.trim() !== "") f.drone = drone.trim();
  return f;
}

export function matchesLog(f: LogFilter, l: LogRecord): boolean {
  if (f.source && l.source !== f.source) return false;
  if (f.min_level && rank[l.level] < rank[f.min_level]) return false;
  return !f.drone || l.drone_id.toLowerCase().includes(f.drone.toLowerCase());
}

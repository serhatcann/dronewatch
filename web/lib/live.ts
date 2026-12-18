// Parsing WebSocket frames (PLAN.md §3.4). Pure, so Vitest covers it directly.

import type { LiveEvent, LogRecord } from "./contracts";

const eventTypes = new Set<string>(["drone_state", "alert", "command", "log", "lagged"]);

/**
 * Parses one server frame, {"type":"batch","events":[…]}, into its events. Anything malformed,
 * and event types this UI doesn't know, are skipped rather than thrown: one bad frame must not
 * break the live view.
 */
export function parseFrame(raw: string): LiveEvent[] {
  let frame: unknown;
  try {
    frame = JSON.parse(raw);
  } catch {
    return [];
  }
  if (!isObject(frame) || frame.type !== "batch" || !Array.isArray(frame.events)) return [];
  return frame.events.filter(
    (e): e is LiveEvent => isObject(e) && typeof e.type === "string" && eventTypes.has(e.type) && isObject(e.data),
  );
}

/** A log line's identity, (drone_id, boot_id, seq): unique, so it works as a React key. */
export function logKey(l: LogRecord): string {
  return `${l.drone_id}/${l.boot_id}/${l.seq}`;
}

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null;
}

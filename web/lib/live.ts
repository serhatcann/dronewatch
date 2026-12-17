// Pure functions for live data: parsing WebSocket frames and merging updates into state.
// They hold no I/O, so Vitest covers them directly.

import type { DroneView, LiveEvent, LogRecord } from "./contracts";

const handled = new Set(["drone_state", "log"]);

/**
 * Parses one server frame, {"type":"batch","events":[…]}, into the events this UI handles.
 * Anything malformed, and event types it doesn't handle yet, are skipped rather than thrown:
 * one bad frame must not break the live view.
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
    (e): e is LiveEvent => isObject(e) && typeof e.type === "string" && handled.has(e.type) && isObject(e.data),
  );
}

/**
 * Merges drone views into the map, keeping each drone's highest version (§3.4: apply an update
 * only if it is newer). Returns the same map when nothing changed, so React can skip a render.
 */
export function mergeDrones(
  current: ReadonlyMap<string, DroneView>,
  incoming: readonly DroneView[],
): ReadonlyMap<string, DroneView> {
  let next: Map<string, DroneView> | null = null;
  for (const d of incoming) {
    const held = (next ?? current).get(d.id);
    if (held && held.version >= d.version) continue;
    next ??= new Map(current);
    next.set(d.id, d);
  }
  return next ?? current;
}

/**
 * Puts incoming items (oldest first, as they arrived) in front of the list, newest first, and
 * keeps at most `cap` items, so the list can't grow without bound.
 */
export function prependCapped<T>(list: readonly T[], incoming: readonly T[], cap: number): T[] {
  if (incoming.length === 0) return list as T[];
  const newestFirst = incoming.slice(-cap).reverse();
  return newestFirst.concat(list.slice(0, Math.max(0, cap - newestFirst.length)));
}

/** A log line's identity, (drone_id, boot_id, seq): unique, so it works as a React key. */
export function logKey(l: LogRecord): string {
  return `${l.drone_id}/${l.boot_id}/${l.seq}`;
}

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null;
}

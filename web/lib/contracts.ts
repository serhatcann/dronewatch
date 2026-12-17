// Wire types shared with the Go server: a mirror of go/internal/contracts (PLAN.md §3.3–§3.4).
// Change them only together with the Go side, after changing PLAN.md §3.

export type Level = "DEBUG" | "INFO" | "WARN" | "ERROR" | "CRITICAL";
export type Source = "kernel" | "agent";
export type Connectivity = "ONLINE" | "OFFLINE";
export type DisplayStatus = "NOMINAL" | "WARNING" | "OFFLINE";
export type OpStatus = "IDLE" | "IN_FLIGHT" | "RETURNING_TO_BASE" | "LANDED" | "CHARGING" | "FAULT";

/** A drone as GET /api/drones and drone_state events describe it. State fields are null until its first frame. */
export interface DroneView {
  id: string;
  name: string;
  firmware_ver: string;
  connectivity: Connectivity;
  display_status: DisplayStatus;
  op_status: OpStatus | null;
  lat: number | null;
  lon: number | null;
  alt_m: number | null;
  battery_pct: number | null;
  signal_dbm: number | null;
  motor_temp_c: number | null;
  reporting_interval_ms: number | null;
  last_seen_at: string | null; // RFC 3339, server receive time
  last_ts: string | null; // RFC 3339, device time
  open_alerts: number;
  version: number; // apply an update only if this is newer than the one held
}

/** One enriched log line. (drone_id, boot_id, seq) identifies it. */
export interface LogRecord {
  drone_id: string;
  boot_id: string;
  seq: number;
  ts: string;
  source: Source;
  level: Level;
  message: string;
  error_code: number;
  flow_id?: string;
  kernel_seq?: number;
  location?: { lat: number; lon: number };
  firmware_ver: string;
}

/** An event inside a batch frame: {"type", "data"}. Only the types this UI uses so far; parseFrame skips the rest. */
export type LiveEvent = { type: "drone_state"; data: DroneView } | { type: "log"; data: LogRecord };

/** A client → server WebSocket message (§3.4). Each filter field is optional. */
export type ClientMessage =
  | { op: "subscribe"; topic: "fleet" }
  | { op: "subscribe"; topic: "logs"; filter?: { drone?: string; min_level?: Level; source?: Source } }
  | { op: "unsubscribe"; topic: "fleet" | "logs" };

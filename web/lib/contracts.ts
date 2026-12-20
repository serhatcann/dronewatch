// Wire types shared with the Go server: a mirror of go/internal/contracts.
// Change them only together with the Go side.

export type Level = "DEBUG" | "INFO" | "WARN" | "ERROR" | "CRITICAL";
export type Source = "kernel" | "agent";
export type Connectivity = "ONLINE" | "OFFLINE";
export type DisplayStatus = "NOMINAL" | "WARNING" | "OFFLINE";
export type OpStatus = "IDLE" | "IN_FLIGHT" | "RETURNING_TO_BASE" | "LANDED" | "CHARGING" | "FAULT";

/** A drone as GET /api/drones and drone_state events describe it. State fields are null until its first frame. */
export interface DroneView {
  id: string;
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

/** GET /api/drones/{id}: the drone with its latest telemetry, and its open alerts. */
export interface DroneDetail extends DroneView {
  alerts: Alert[];
}

/** One time bucket of GET /api/drones/{id}/telemetry: the averages of the frames whose device time is in [ts, ts + bucket). */
export interface TelemetryPoint {
  ts: string;
  battery_pct: number;
  signal_dbm: number;
  motor_temp_c: number;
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

export type AlertType = "LOW_BATTERY" | "HIGH_MOTOR_TEMP" | "WEAK_SIGNAL";
export type AlertStatus = "ACTIVE" | "ACKNOWLEDGED" | "RESOLVED";

/** An alert incident: GET /api/alerts, POST /api/alerts/{id}/ack, and alert events. */
export interface Alert {
  id: string;
  drone_id: string;
  type: AlertType;
  status: AlertStatus;
  opened_at: string;
  last_breach_at: string;
  breach_count: number;
  threshold: number; // the trigger threshold
  trigger_value: number;
  last_value: number;
  peak_value: number;
  acknowledged_at: string | null;
  acknowledged_by: string | null;
  resolved_at: string | null;
  version: number;
  updated_at: string;
}

export type CommandType = "RETURN_TO_BASE" | "SET_REPORTING_INTERVAL";
export type CommandStatus = "PENDING" | "DELIVERED" | "COMPLETED" | "FAILED" | "TIMED_OUT";

/** An operator command: GET /api/drones/{id}/commands, POST /api/drones/{id}/commands, and command events. */
export interface Command {
  id: string;
  drone_id: string;
  type: CommandType;
  params: Record<string, unknown>;
  status: CommandStatus;
  created_at: string;
  delivered_at: string | null;
  completed_at: string | null;
  expires_at: string;
  error: string | null;
  version: number;
  updated_at: string;
}

/** The body of POST /api/drones/{id}/commands, sent with an Idempotency-Key header. */
export type CreateCommandRequest =
  | { type: "RETURN_TO_BASE" }
  | { type: "SET_REPORTING_INTERVAL"; params: { interval_s: number } };

export type Topic = "fleet" | "logs";

/** The data of a lagged event: the server dropped this many of our events on topic. */
export interface Lagged {
  topic: Topic;
  dropped: number;
}

/** An event inside a batch frame: {"type", "data"}. */
export type LiveEvent =
  | { type: "drone_state"; data: DroneView }
  | { type: "alert"; data: Alert }
  | { type: "command"; data: Command }
  | { type: "log"; data: LogRecord }
  | { type: "lagged"; data: Lagged };

/** Selects log lines, for the logs topic and GET /api/logs. An omitted field matches everything. */
export interface LogFilter {
  drone?: string; // a case-insensitive substring of the drone ID
  min_level?: Level;
  source?: Source;
}

/**
 * A client → server WebSocket message. Subscribing to a topic again replaces its filter. drone
 * narrows fleet to that one drone (exact ID); without it, the whole fleet.
 */
export type ClientMessage =
  | { op: "subscribe"; topic: "fleet"; drone?: string }
  | { op: "subscribe"; topic: "logs"; filter?: LogFilter }
  | { op: "unsubscribe"; topic: Topic };

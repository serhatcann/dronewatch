// Builders for test data. Only tests import this file.

import type { Alert, Command, DroneView, LogRecord } from "./contracts";

export function drone(id: string, version: number, over: Partial<DroneView> = {}): DroneView {
  return {
    id,
    name: id,
    firmware_ver: "1.4.2",
    connectivity: "ONLINE",
    display_status: "NOMINAL",
    op_status: "IN_FLIGHT",
    lat: 52.3,
    lon: 4.8,
    alt_m: 120,
    battery_pct: 80,
    signal_dbm: -65,
    motor_temp_c: 45,
    reporting_interval_ms: 2000,
    last_seen_at: "2026-12-17T10:00:00Z",
    last_ts: "2026-12-17T10:00:00Z",
    open_alerts: 0,
    version,
    ...over,
  };
}

export function alert(id: string, version: number, over: Partial<Alert> = {}): Alert {
  return {
    id,
    drone_id: "drn-0001",
    type: "HIGH_MOTOR_TEMP",
    status: "ACTIVE",
    opened_at: "2026-12-17T10:00:00Z",
    last_breach_at: "2026-12-17T10:00:00Z",
    breach_count: 1,
    threshold: 80,
    trigger_value: 81,
    last_value: 81,
    peak_value: 81,
    acknowledged_at: null,
    acknowledged_by: null,
    resolved_at: null,
    version,
    updated_at: "2026-12-17T10:00:00Z",
    ...over,
  };
}

export function command(id: string, version: number, over: Partial<Command> = {}): Command {
  return {
    id,
    drone_id: "drn-0001",
    type: "RETURN_TO_BASE",
    params: {},
    status: "PENDING",
    created_at: "2026-12-17T10:00:00Z",
    delivered_at: null,
    completed_at: null,
    expires_at: "2026-12-17T10:00:30Z",
    error: null,
    version,
    updated_at: "2026-12-17T10:00:00Z",
    ...over,
  };
}

let seq = 0;

/** A log line with a fresh seq, so every line has its own identity. */
export function line(over: Partial<LogRecord> = {}): LogRecord {
  seq++;
  return {
    drone_id: "drn-0001",
    boot_id: "boot-a",
    seq,
    ts: new Date(Date.UTC(2026, 11, 17, 10, 0, 0, seq)).toISOString(),
    source: "kernel",
    level: "INFO",
    message: `line ${seq}`,
    error_code: 0,
    firmware_ver: "1.4.2",
    ...over,
  };
}

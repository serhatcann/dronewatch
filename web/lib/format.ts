// Display formatting shared by the views.

import type { AlertStatus, AlertType, CommandStatus, CommandType, DisplayStatus, OpStatus } from "./contracts";

export const statusLabel: Record<DisplayStatus, string> = {
  NOMINAL: "Nominal",
  WARNING: "Warning",
  OFFLINE: "Offline",
};

export const opStatusLabel: Record<OpStatus, string> = {
  IDLE: "Idle",
  IN_FLIGHT: "In flight",
  RETURNING_TO_BASE: "Returning",
  LANDED: "Landed",
  CHARGING: "Charging",
  FAULT: "Fault",
};

export const alertTypeLabel: Record<AlertType, string> = {
  LOW_BATTERY: "Low battery",
  HIGH_MOTOR_TEMP: "High motor temperature",
  WEAK_SIGNAL: "Weak signal",
};

export const alertUnit: Record<AlertType, string> = {
  LOW_BATTERY: "%",
  HIGH_MOTOR_TEMP: " °C",
  WEAK_SIGNAL: " dBm",
};

export const alertStatusLabel: Record<AlertStatus, string> = {
  ACTIVE: "Active",
  ACKNOWLEDGED: "Acknowledged",
  RESOLVED: "Resolved",
};

export const commandStatusLabel: Record<CommandStatus, string> = {
  PENDING: "Pending",
  DELIVERED: "Delivered",
  COMPLETED: "Completed",
  FAILED: "Failed",
  TIMED_OUT: "Timed out",
};

/** What a command, or a request to create one, asks for, in words. */
export function commandLabel(c: { type: CommandType; params?: Record<string, unknown> }): string {
  if (c.type === "RETURN_TO_BASE") return "Return to base";
  return `Set reporting interval to ${String(c.params?.interval_s)} s`;
}

/** A number with a unit, or a dash before the drone's first frame. */
export function num(value: number | null, unit: string, digits = 0): string {
  return value === null ? "—" : `${value.toFixed(digits)}${unit}`;
}

const timeFmt = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dateTimeFmt = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
});
const logTimeFmt = new Intl.DateTimeFormat(undefined, {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  fractionalSecondDigits: 3,
  hour12: false,
});

/** The time of day for today's instants, the date and time otherwise; "never" for null. */
export function when(iso: string | null, now = new Date()): string {
  if (iso === null) return "never";
  const t = new Date(iso);
  return t.toDateString() === now.toDateString() ? timeFmt.format(t) : dateTimeFmt.format(t);
}

/** A log line's time, to the millisecond. */
export function logTime(iso: string): string {
  return logTimeFmt.format(new Date(iso));
}

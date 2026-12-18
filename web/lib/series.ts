// The Inspector chart's data: REST history with live points appended from drone_state events,
// over a fixed one-hour window and a capped number of points. Pure, so Vitest covers it directly.

import type { DroneView, TelemetryPoint } from "./contracts";

export type Metric = "motor_temp_c" | "battery_pct" | "signal_dbm";

/** One chart point: device time in ms since the epoch, and the metrics at that time. */
export interface Point {
  t: number;
  motor_temp_c: number;
  battery_pct: number;
  signal_dbm: number;
}

export const WINDOW_MS = 60 * 60 * 1000;

/** One hour at the default 2 s reporting interval. A faster drone shows a shorter span, not more points. */
export const MAX_POINTS = 1800;

export function historyPoint(p: TelemetryPoint): Point {
  return { t: Date.parse(p.ts), motor_temp_c: p.motor_temp_c, battery_pct: p.battery_pct, signal_dbm: p.signal_dbm };
}

/** The drone's latest values as a point, or null before its first frame. */
export function livePoint(d: DroneView | undefined): Point | null {
  if (!d || d.last_ts === null || d.motor_temp_c === null || d.battery_pct === null || d.signal_dbm === null) {
    return null;
  }
  return { t: Date.parse(d.last_ts), motor_temp_c: d.motor_temp_c, battery_pct: d.battery_pct, signal_dbm: d.signal_dbm };
}

/**
 * Adds a live point if it is newer than the last one. Otherwise it returns the same array, so a
 * drone_state that carries no new frame (an alert opening, say) causes no render. A device clock
 * that steps back within a run stalls the chart until it catches up; the details still update.
 */
export function appendPoint(series: readonly Point[], p: Point): readonly Point[] {
  const last = series.at(-1);
  if (last && p.t <= last.t) return series;
  return trim([...series, p]);
}

/**
 * Puts a fresh history (oldest first) under the series: the history replaces every point up to
 * its last bucket, and live points after that stay.
 */
export function withHistory(series: readonly Point[], history: readonly Point[]): readonly Point[] {
  const last = history.at(-1)?.t ?? -Infinity;
  return trim([...history, ...series.filter((p) => p.t > last)]);
}

/** The chart's time domain: the hour up to the newest point. */
export function windowOf(series: readonly Point[]): [number, number] | null {
  const newest = series.at(-1)?.t;
  return newest === undefined ? null : [newest - WINDOW_MS, newest];
}

/** Drops points older than the window before the newest, then all but the newest MAX_POINTS. */
function trim(points: Point[]): Point[] {
  const newest = points.at(-1)?.t;
  if (newest === undefined) return points;
  let start = Math.max(0, points.length - MAX_POINTS);
  while (start < points.length && points[start].t < newest - WINDOW_MS) start++;
  return start === 0 ? points : points.slice(start);
}

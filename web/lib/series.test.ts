import { describe, expect, it } from "vitest";

import { appendPoint, livePoint, MAX_POINTS, type Point, WINDOW_MS, windowOf, withHistory } from "./series";
import { drone } from "./test-fixtures";

const T0 = Date.UTC(2026, 11, 17, 10, 0, 0);

function pt(t: number, temp = 50): Point {
  return { t, motor_temp_c: temp, battery_pct: 80, signal_dbm: -65 };
}

describe("appendPoint", () => {
  it("adds a newer point, and keeps the same array for one that isn't newer", () => {
    const s1 = appendPoint([], pt(T0));
    const s2 = appendPoint(s1, pt(T0 + 2000));
    expect(s2.map((p) => p.t)).toEqual([T0, T0 + 2000]);
    // The same frame again (a drone_state for an alert change), or an older one: no new array, no render.
    expect(appendPoint(s2, pt(T0 + 2000))).toBe(s2);
    expect(appendPoint(s2, pt(T0 + 1000))).toBe(s2);
  });

  it("keeps only the hour up to the newest point", () => {
    const s = appendPoint([pt(T0), pt(T0 + 1000)], pt(T0 + WINDOW_MS + 500));
    expect(s.map((p) => p.t)).toEqual([T0 + 1000, T0 + WINDOW_MS + 500]);
    expect(windowOf(s)).toEqual([T0 + 500, T0 + WINDOW_MS + 500]);
  });

  it("caps the number of points", () => {
    let s: readonly Point[] = [];
    for (let i = 0; i < MAX_POINTS + 50; i++) s = appendPoint(s, pt(T0 + i * 1000));
    expect(s).toHaveLength(MAX_POINTS);
    expect(s.at(-1)?.t).toBe(T0 + (MAX_POINTS + 49) * 1000);
  });
});

describe("withHistory", () => {
  it("replaces everything up to the history's last bucket and keeps the live points after it", () => {
    const live = [pt(T0 + 5000, 99), pt(T0 + 12_000), pt(T0 + 14_000)]; // the first predates the last bucket
    const history = [pt(T0 - 10_000, 40), pt(T0, 41), pt(T0 + 10_000, 42)];
    expect(withHistory(live, history).map((p) => p.t)).toEqual([T0 - 10_000, T0, T0 + 10_000, T0 + 12_000, T0 + 14_000]);
  });

  it("keeps every live point when the history is empty", () => {
    const live = [pt(T0), pt(T0 + 2000)];
    expect(withHistory(live, [])).toEqual(live);
  });
});

describe("livePoint", () => {
  it("reads the latest frame, by device time", () => {
    expect(livePoint(drone("drn-0001", 1, { last_ts: "2026-12-17T10:00:00Z", motor_temp_c: 61.5 }))).toEqual({
      t: T0,
      motor_temp_c: 61.5,
      battery_pct: 80,
      signal_dbm: -65,
    });
  });

  it("is null before the drone's first frame", () => {
    expect(livePoint(undefined)).toBeNull();
    expect(livePoint(drone("drn-0001", 1, { last_ts: null, motor_temp_c: null }))).toBeNull();
  });
});

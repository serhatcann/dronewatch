import { describe, expect, it } from "vitest";

import type { DroneView } from "./contracts";
import { mergeDrones, parseFrame, prependCapped } from "./live";

function drone(id: string, version: number, battery = 80): DroneView {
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
    battery_pct: battery,
    signal_dbm: -65,
    motor_temp_c: 45,
    reporting_interval_ms: 2000,
    last_seen_at: "2026-12-17T10:00:00Z",
    last_ts: "2026-12-17T10:00:00Z",
    open_alerts: 0,
    version,
  };
}

describe("parseFrame", () => {
  it("returns the handled events of a batch frame", () => {
    const raw = JSON.stringify({
      type: "batch",
      events: [
        { type: "log", data: { drone_id: "drn-0001", seq: 1 } },
        { type: "drone_state", data: drone("drn-0001", 3) },
        { type: "lagged", data: { dropped: 1 } }, // not handled yet: skipped
        { type: "log" }, // no data: skipped
        "garbage",
      ],
    });
    expect(parseFrame(raw).map((e) => e.type)).toEqual(["log", "drone_state"]);
  });

  it("returns nothing for malformed input instead of throwing", () => {
    expect(parseFrame("not json")).toEqual([]);
    expect(parseFrame("null")).toEqual([]);
    expect(parseFrame(JSON.stringify({ type: "other", events: [] }))).toEqual([]);
    expect(parseFrame(JSON.stringify({ type: "batch", events: "nope" }))).toEqual([]);
  });
});

describe("mergeDrones", () => {
  it("applies only newer versions", () => {
    const start = mergeDrones(new Map(), [drone("a", 2, 80)]);
    const next = mergeDrones(start, [drone("a", 1, 10), drone("a", 3, 70), drone("b", 1)]);
    expect(next.get("a")?.battery_pct).toBe(70);
    expect(next.get("a")?.version).toBe(3);
    expect(next.size).toBe(2);
  });

  it("returns the same map when nothing is newer, so React can skip the render", () => {
    const start = mergeDrones(new Map(), [drone("a", 5)]);
    expect(mergeDrones(start, [drone("a", 5), drone("a", 4)])).toBe(start);
  });

  it("doesn't let an older REST snapshot overwrite a newer live update", () => {
    const live = mergeDrones(new Map(), [drone("a", 9, 50)]);
    const afterSnapshot = mergeDrones(live, [drone("a", 7, 90)]);
    expect(afterSnapshot.get("a")?.battery_pct).toBe(50);
  });
});

describe("prependCapped", () => {
  it("puts the newest first and caps the length", () => {
    expect(prependCapped([3, 2, 1], [4, 5], 4)).toEqual([5, 4, 3, 2]);
  });

  it("keeps only the newest when one batch exceeds the cap", () => {
    expect(prependCapped([], [1, 2, 3, 4, 5], 3)).toEqual([5, 4, 3]);
  });
});

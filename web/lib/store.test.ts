import { describe, expect, it } from "vitest";

import type { Alert } from "./contracts";
import { createStore } from "./store";
import { alert, drone } from "./test-fixtures";

function droneStore() {
  return createStore({ key: (d: ReturnType<typeof drone>) => d.id });
}

describe("version reconciliation", () => {
  it("applies only newer versions", () => {
    const s = droneStore();
    s.upsert([drone("a", 2, { battery_pct: 80 })]);
    s.upsert([drone("a", 1, { battery_pct: 10 }), drone("a", 3, { battery_pct: 70 }), drone("b", 1)]);
    expect(s.getSnapshot().get("a")?.battery_pct).toBe(70);
    expect(s.getSnapshot().get("a")?.version).toBe(3);
    expect(s.getSnapshot().size).toBe(2);
  });

  it("keeps the same snapshot and stays quiet when nothing is newer, so React skips the render", () => {
    const s = droneStore();
    s.upsert([drone("a", 5)]);
    const before = s.getSnapshot();
    let notified = 0;
    s.subscribe(() => notified++);
    s.upsert([drone("a", 5), drone("a", 4)]);
    s.upsert([]);
    expect(s.getSnapshot()).toBe(before);
    expect(notified).toBe(0);
  });

  it("notifies once per batch, with a new snapshot", () => {
    const s = droneStore();
    const before = s.getSnapshot();
    let notified = 0;
    s.subscribe(() => notified++);
    s.upsert([drone("a", 1), drone("b", 1), drone("c", 1)]);
    expect(notified).toBe(1);
    expect(s.getSnapshot()).not.toBe(before);
  });

  it("lets a REST snapshot older than the live updates change nothing", () => {
    const s = droneStore();
    s.upsert([drone("a", 7, { battery_pct: 50 })]); // live, arrived while the fetch was in flight
    s.upsert([drone("a", 6, { battery_pct: 90 })]); // the snapshot
    expect(s.getSnapshot().get("a")?.battery_pct).toBe(50);
  });

  it("drops open entities the snapshot no longer lists, and keeps the rest", () => {
    const s = createStore<Alert>({ key: (a) => a.id });
    s.upsert([alert("missed-resolution", 1), alert("still-open", 1), alert("old", 3, { status: "RESOLVED" })]);
    s.reconcile([alert("still-open", 2, { status: "ACKNOWLEDGED" }), alert("new", 1)], (a) => a.status !== "RESOLVED");
    const snap = s.getSnapshot();
    expect([...snap.keys()].sort()).toEqual(["new", "old", "still-open"]);
    expect(snap.get("still-open")?.status).toBe("ACKNOWLEDGED");
  });

  it("evicts the least recently updated evictable entities past the limit", () => {
    const s = createStore<Alert>({ key: (a) => a.id, limit: 3, evictable: (a) => a.status === "RESOLVED" });
    s.upsert([alert("r1", 1, { status: "RESOLVED" }), alert("open1", 1), alert("r2", 1, { status: "RESOLVED" })]);
    s.upsert([alert("open2", 1), alert("open3", 1)]);
    // Two over the limit: both resolved alerts go, oldest first; open ones are never evicted.
    expect([...s.getSnapshot().keys()].sort()).toEqual(["open1", "open2", "open3"]);
    s.upsert([alert("open4", 1)]);
    expect(s.getSnapshot().size).toBe(4); // nothing left that may be evicted
  });
});

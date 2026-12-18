import { describe, expect, it } from "vitest";

import { type DroneFilter, filterDrones, fleetKpis, openAlertsForFeed } from "./fleet";
import { alert, drone } from "./test-fixtures";

const fleet = [
  drone("drn-0003", 1, { display_status: "WARNING", open_alerts: 1 }),
  drone("drn-0001", 1),
  drone("drn-9001", 1, { connectivity: "OFFLINE", display_status: "OFFLINE", open_alerts: 1 }),
  drone("drn-0042", 1),
];

describe("filterDrones", () => {
  const all: DroneFilter = { status: "ALL", hasAlerts: false, search: "" };
  const ids = (f: Partial<DroneFilter>) => filterDrones(fleet, { ...all, ...f }).map((d) => d.id);

  it("lists every drone, ordered by ID", () => {
    expect(ids({})).toEqual(["drn-0001", "drn-0003", "drn-0042", "drn-9001"]);
  });

  it("filters by display status", () => {
    expect(ids({ status: "NOMINAL" })).toEqual(["drn-0001", "drn-0042"]);
    expect(ids({ status: "WARNING" })).toEqual(["drn-0003"]);
    expect(ids({ status: "OFFLINE" })).toEqual(["drn-9001"]);
  });

  it("filters to drones with open alerts", () => {
    expect(ids({ hasAlerts: true })).toEqual(["drn-0003", "drn-9001"]);
  });

  it("searches IDs as a case-insensitive substring", () => {
    expect(ids({ search: " 0042" })).toEqual(["drn-0042"]);
    expect(ids({ search: "DRN-000" })).toEqual(["drn-0001", "drn-0003"]);
  });

  it("combines the filters", () => {
    expect(ids({ status: "OFFLINE", hasAlerts: true, search: "9" })).toEqual(["drn-9001"]);
    expect(ids({ status: "NOMINAL", hasAlerts: true })).toEqual([]);
  });
});

describe("fleetKpis", () => {
  it("counts online, offline and warning drones, and open alerts by status", () => {
    const alerts = [
      alert("a", 1),
      alert("b", 1, { status: "ACKNOWLEDGED" }),
      alert("c", 1, { status: "RESOLVED" }),
      alert("d", 1),
    ];
    expect(fleetKpis(fleet, alerts)).toEqual({
      active: 3,
      offline: 1,
      warning: 1,
      activeAlerts: 2,
      acknowledgedAlerts: 1,
    });
  });
});

describe("openAlertsForFeed", () => {
  it("puts ACTIVE before ACKNOWLEDGED, newest first within each, and leaves out RESOLVED", () => {
    const feed = openAlertsForFeed([
      alert("acked-new", 1, { status: "ACKNOWLEDGED", opened_at: "2026-12-17T10:05:00Z" }),
      alert("active-old", 1, { opened_at: "2026-12-17T10:00:00Z" }),
      alert("resolved", 1, { status: "RESOLVED", opened_at: "2026-12-17T10:09:00Z" }),
      alert("active-new", 1, { opened_at: "2026-12-17T10:03:00Z" }),
    ]);
    expect(feed.map((a) => a.id)).toEqual(["active-new", "active-old", "acked-new"]);
  });
});

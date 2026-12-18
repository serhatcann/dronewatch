import { describe, expect, it } from "vitest";

import { commandTimeline, droneAlerts, droneCommands, parseIntervalS } from "./inspector";
import { alert, command } from "./test-fixtures";

describe("droneAlerts", () => {
  it("picks the drone's open alerts, ACTIVE first, and its latest resolved ones", () => {
    const all = [
      alert("other-drone", 1, { drone_id: "drn-0002" }),
      alert("acked", 1, { status: "ACKNOWLEDGED", opened_at: "2026-12-17T10:05:00Z" }),
      alert("active", 1, { opened_at: "2026-12-17T10:00:00Z" }),
      alert("resolved-old", 1, { status: "RESOLVED", resolved_at: "2026-12-17T08:00:00Z" }),
      alert("resolved-new", 1, { status: "RESOLVED", resolved_at: "2026-12-17T09:00:00Z" }),
      alert("resolved-oldest", 1, { status: "RESOLVED", resolved_at: "2026-12-17T07:00:00Z" }),
    ];
    const { open, resolved } = droneAlerts(all, "drn-0001", 2);
    expect(open.map((a) => a.id)).toEqual(["active", "acked"]);
    expect(resolved.map((a) => a.id)).toEqual(["resolved-new", "resolved-old"]);
  });
});

describe("droneCommands", () => {
  it("lists the drone's commands newest first, up to the limit", () => {
    const all = [
      command("c1", 1, { created_at: "2026-12-17T10:00:00Z" }),
      command("other", 1, { drone_id: "drn-0002", created_at: "2026-12-17T11:00:00Z" }),
      command("c3", 1, { created_at: "2026-12-17T10:02:00Z" }),
      command("c2", 1, { created_at: "2026-12-17T10:01:00Z" }),
    ];
    expect(droneCommands(all, "drn-0001", 2).map((c) => c.id)).toEqual(["c3", "c2"]);
  });
});

describe("commandTimeline", () => {
  const created = "2026-12-17T10:00:00Z";
  const delivered = "2026-12-17T10:00:01Z";
  const done = "2026-12-17T10:00:03Z";

  it.each([
    ["pending", { status: "PENDING" as const }, [["PENDING", created]]],
    [
      "delivered",
      { status: "DELIVERED" as const, delivered_at: delivered },
      [
        ["PENDING", created],
        ["DELIVERED", delivered],
      ],
    ],
    [
      "completed",
      { status: "COMPLETED" as const, delivered_at: delivered, completed_at: done },
      [
        ["PENDING", created],
        ["DELIVERED", delivered],
        ["COMPLETED", done],
      ],
    ],
    [
      "failed",
      { status: "FAILED" as const, delivered_at: delivered, completed_at: done, error: "motor fault" },
      [
        ["PENDING", created],
        ["DELIVERED", delivered],
        ["FAILED", done],
      ],
    ],
    [
      "timed out before delivery",
      { status: "TIMED_OUT" as const, updated_at: "2026-12-17T10:00:30Z" },
      [
        ["PENDING", created],
        ["TIMED_OUT", "2026-12-17T10:00:30Z"],
      ],
    ],
  ])("%s", (_, over, want) => {
    const steps = commandTimeline(command("c", 1, { created_at: created, ...over }));
    expect(steps.map((s) => [s.status, s.at])).toEqual(want);
  });
});

describe("parseIntervalS", () => {
  it.each([
    ["1", 1],
    ["60", 60],
    [" 5 ", 5],
    ["0", null],
    ["61", null],
    ["2.5", null],
    ["-3", null],
    ["", null],
    ["abc", null],
  ])("%j → %j", (text, want) => {
    expect(parseIntervalS(text)).toBe(want);
  });
});

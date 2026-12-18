import { describe, expect, it } from "vitest";

import type { LogFilter } from "./contracts";
import { logFilter, matchesLog } from "./log-filter";
import { line } from "./test-fixtures";

describe("logFilter", () => {
  it("maps the UI choices to the wire filter, leaving out what matches everything", () => {
    expect(logFilter("all", "all", "  ")).toEqual({});
    expect(logFilter("info", "kernel", "")).toEqual({ min_level: "INFO", source: "kernel" });
    expect(logFilter("warn", "agent", " 0042 ")).toEqual({ min_level: "WARN", source: "agent", drone: "0042" });
    // Critical means ERROR and above (§3.4).
    expect(logFilter("critical", "all", "")).toEqual({ min_level: "ERROR" });
  });
});

describe("matchesLog", () => {
  const cases: { name: string; filter: LogFilter; over: Parameters<typeof line>[0]; want: boolean }[] = [
    { name: "empty filter matches everything", filter: {}, over: { level: "DEBUG" }, want: true },
    { name: "level at the minimum", filter: { min_level: "WARN" }, over: { level: "WARN" }, want: true },
    { name: "level above the minimum", filter: { min_level: "WARN" }, over: { level: "CRITICAL" }, want: true },
    { name: "level below the minimum", filter: { min_level: "WARN" }, over: { level: "INFO" }, want: false },
    { name: "ERROR passes Critical", filter: { min_level: "ERROR" }, over: { level: "ERROR" }, want: true },
    { name: "source match", filter: { source: "agent" }, over: { source: "agent" }, want: true },
    { name: "source mismatch", filter: { source: "agent" }, over: { source: "kernel" }, want: false },
    { name: "drone substring", filter: { drone: "0042" }, over: { drone_id: "drn-0042" }, want: true },
    { name: "drone, any case", filter: { drone: "DRN-0042" }, over: { drone_id: "drn-0042" }, want: true },
    { name: "drone prefix selects many", filter: { drone: "drn-00" }, over: { drone_id: "drn-0042" }, want: true },
    { name: "other drone", filter: { drone: "0043" }, over: { drone_id: "drn-0042" }, want: false },
    {
      name: "every field must pass",
      filter: { drone: "0042", min_level: "ERROR", source: "kernel" },
      over: { drone_id: "drn-0042", level: "ERROR", source: "agent" },
      want: false,
    },
  ];
  it.each(cases)("$name", ({ filter, over, want }) => {
    expect(matchesLog(filter, line(over))).toBe(want);
  });
});

import { describe, expect, it } from "vitest";

import { parseFrame } from "./live";
import { alert, drone } from "./test-fixtures";

describe("parseFrame", () => {
  it("returns the known events of a batch frame, in order", () => {
    const raw = JSON.stringify({
      type: "batch",
      events: [
        { type: "log", data: { drone_id: "drn-0001", seq: 1 } },
        { type: "drone_state", data: drone("drn-0001", 3) },
        { type: "alert", data: alert("a1", 1) },
        { type: "lagged", data: { topic: "logs", dropped: 12 } },
        { type: "something_new", data: {} }, // unknown: skipped
        { type: "log" }, // no data: skipped
        "garbage",
      ],
    });
    expect(parseFrame(raw).map((e) => e.type)).toEqual(["log", "drone_state", "alert", "lagged"]);
  });

  it("returns nothing for malformed input instead of throwing", () => {
    expect(parseFrame("not json")).toEqual([]);
    expect(parseFrame("null")).toEqual([]);
    expect(parseFrame(JSON.stringify({ type: "other", events: [] }))).toEqual([]);
    expect(parseFrame(JSON.stringify({ type: "batch", events: "nope" }))).toEqual([]);
  });
});

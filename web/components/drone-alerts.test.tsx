// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { alert } from "@/lib/test-fixtures";

import { DroneAlerts } from "./drone-alerts";

/** A request to the fake server, which the test answers by hand. */
interface Call {
  url: string;
  init?: RequestInit;
  respond(status: number, body: unknown): Promise<void>;
}

let calls: Call[];

beforeEach(() => {
  calls = [];
  vi.stubGlobal(
    "fetch",
    (url: string, init?: RequestInit) =>
      new Promise<Response>((resolve) => {
        calls.push({
          url,
          init,
          respond: (status, body) =>
            act(async () => resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }))),
        });
      }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const label = "Acknowledge high motor temperature alert on drn-a1";

describe("DroneAlerts", () => {
  it("acknowledges an active alert from the Inspector", async () => {
    render(<DroneAlerts droneId="drn-a1" />);
    expect(calls[0].url).toBe("/api/alerts?drone_id=drn-a1");
    await calls[0].respond(200, [
      alert("al-a1", 1, { drone_id: "drn-a1" }),
      alert("al-a2", 1, { drone_id: "drn-a1", status: "RESOLVED", resolved_at: "2026-12-17T10:05:00Z" }),
    ]);
    // Only the ACTIVE alert can be acknowledged.
    expect(screen.getAllByRole("button", { name: /^Acknowledge/ })).toHaveLength(1);

    fireEvent.click(screen.getByRole("button", { name: label }));
    const post = calls[1];
    expect(post.url).toBe("/api/alerts/al-a1/ack");
    expect(post.init?.method).toBe("POST");
    expect(JSON.parse(String(post.init?.body))).toEqual({ operator: "console" });

    await post.respond(
      200,
      alert("al-a1", 2, {
        drone_id: "drn-a1",
        status: "ACKNOWLEDGED",
        acknowledged_by: "console",
        acknowledged_at: "2026-12-17T10:01:00Z",
      }),
    );
    expect(screen.queryByRole("button", { name: label })).toBeNull();
    expect(within(screen.getByRole("list", { name: "Drone alerts" })).getByText("Acknowledged")).toBeTruthy();
  });
});

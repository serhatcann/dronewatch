// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { commands } from "@/lib/stores";
import { command } from "@/lib/test-fixtures";

import { CommandPanel } from "./command-panel";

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

const posts = () => calls.filter((c) => c.init?.method === "POST");
const keyOf = (c: Call) => new Headers(c.init?.headers).get("Idempotency-Key");
const bodyOf = (c: Call) => JSON.parse(String(c.init?.body)) as unknown;

/** Renders the panel for a drone of its own (the commands store is shared) with an empty history. */
async function renderPanel(droneId: string) {
  render(<CommandPanel droneId={droneId} />);
  expect(calls[0].url).toBe(`/api/drones/${droneId}/commands?limit=20`);
  await calls[0].respond(200, []);
}

const history = () => within(screen.getByRole("list", { name: "Command history" }));

describe("CommandPanel", () => {
  it("shows a command as Pending once the server accepts it, then follows its events to Completed", async () => {
    await renderPanel("drn-t1");
    fireEvent.click(screen.getByRole("button", { name: "Return to base" }));

    const [post] = posts();
    expect(post.url).toBe("/api/drones/drn-t1/commands");
    expect(bodyOf(post)).toEqual({ type: "RETURN_TO_BASE" });
    expect(keyOf(post)).toMatch(/^[0-9a-f]{32}$/);

    await post.respond(202, command("c-t1", 1, { drone_id: "drn-t1" }));
    expect(history().getByText("Pending")).toBeTruthy();

    act(() =>
      commands.upsert([command("c-t1", 2, { drone_id: "drn-t1", status: "DELIVERED", delivered_at: "2026-12-17T10:00:01Z" })]),
    );
    expect(history().getByText("Delivered")).toBeTruthy();

    act(() =>
      commands.upsert([
        command("c-t1", 3, {
          drone_id: "drn-t1",
          status: "COMPLETED",
          delivered_at: "2026-12-17T10:00:01Z",
          completed_at: "2026-12-17T10:00:03Z",
        }),
      ]),
    );
    expect(history().getByText("Completed")).toBeTruthy();
  });

  it("never blocks: more commands go out while earlier ones are in flight, each with its own key", async () => {
    await renderPanel("drn-t2");
    const rtb = screen.getByRole("button", { name: "Return to base" });
    fireEvent.click(rtb);
    fireEvent.click(rtb);
    fireEvent.change(screen.getByLabelText("Reporting interval (s)"), { target: { value: "10" } });
    fireEvent.click(screen.getByRole("button", { name: "Set interval" }));

    expect(posts()).toHaveLength(3);
    expect(new Set(posts().map(keyOf)).size).toBe(3);
    expect(bodyOf(posts()[2])).toEqual({ type: "SET_REPORTING_INTERVAL", params: { interval_s: 10 } });
    expect(rtb).toHaveProperty("disabled", false);
    expect(screen.getByRole("status").textContent).toBe("Sending 3…");

    for (const [i, p] of posts().entries()) await p.respond(202, command(`c-t2-${i}`, 1, { drone_id: "drn-t2" }));
    expect(history().getAllByText("Pending")).toHaveLength(3);
    expect(screen.getByRole("status").textContent).toBe("");
  });

  it("retries a failed send with the same key, so the server can't queue it twice", async () => {
    await renderPanel("drn-t3");
    fireEvent.click(screen.getByRole("button", { name: "Return to base" }));
    await posts()[0].respond(503, { error: "storage unavailable" });
    expect(screen.getByRole("alert").textContent).toContain("Return to base not sent: storage unavailable");

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(posts()).toHaveLength(2);
    expect(keyOf(posts()[1])).toBe(keyOf(posts()[0]));
  });

  it("offers no retry for a request the server rejected as invalid", async () => {
    await renderPanel("drn-t4");
    fireEvent.click(screen.getByRole("button", { name: "Return to base" }));
    await posts()[0].respond(404, { error: "no such drone" });
    expect(screen.getByRole("alert").textContent).toContain("no such drone");
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("accepts only whole seconds from 1 to 60", async () => {
    await renderPanel("drn-t5");
    const input = screen.getByLabelText("Reporting interval (s)");
    const set = screen.getByRole("button", { name: "Set interval" });
    fireEvent.change(input, { target: { value: "61" } });
    expect(set).toHaveProperty("disabled", true);
    expect(input.getAttribute("aria-invalid")).toBe("true");
    fireEvent.change(input, { target: { value: "60" } });
    expect(set).toHaveProperty("disabled", false);
  });
});

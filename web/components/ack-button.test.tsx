// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { AckButton } from "./ack-button";

afterEach(cleanup);

/** A request the test settles by hand. */
function deferred<T>() {
  let resolve!: (v: T) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const label = "Acknowledge high motor temperature alert on drn-0007";

describe("AckButton", () => {
  it("is disabled while the request is in flight, then hands over the result", async () => {
    const req = deferred<string>();
    const done: string[] = [];
    render(<AckButton label={label} ack={() => req.promise} onDone={(r) => done.push(r)} />);

    const button = screen.getByRole("button", { name: label });
    fireEvent.click(button);
    expect(button).toHaveProperty("disabled", true);
    expect(button.textContent).toBe("Acknowledging…");

    await act(async () => req.resolve("acked"));
    expect(done).toEqual(["acked"]);
    expect(button).toHaveProperty("disabled", false);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("shows the error and can be clicked again when the request fails", async () => {
    const first = deferred<string>();
    let calls = 0;
    render(
      <AckButton
        label={label}
        ack={() => (calls++ === 0 ? first.promise : new Promise<string>(() => {}))}
        onDone={() => {}}
      />,
    );

    const button = screen.getByRole("button", { name: label });
    fireEvent.click(button);
    await act(async () => first.reject(new Error("alert is already resolved")));
    expect(screen.getByRole("alert").textContent).toContain("alert is already resolved");
    expect(button).toHaveProperty("disabled", false);

    fireEvent.click(button); // a retry clears the old error
    expect(screen.queryByRole("alert")).toBeNull();
    expect(calls).toBe(2);
  });
});

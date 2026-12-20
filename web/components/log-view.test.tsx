// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { LogRecord } from "@/lib/contracts";
import { LOG_CAPACITY, NOTIFY_MS } from "@/lib/log-feed";
import { line } from "@/lib/test-fixtures";

import { LogView } from "./log-view";

// The live connection, faked: the test hands the view its lines.
const live = vi.hoisted(() => ({ deliver: null as ((lines: LogRecord[]) => void) | null }));
vi.mock("@/lib/ws", () => ({
  subscribeLogs: (_filter: unknown, onLines: (lines: LogRecord[]) => void) => {
    live.deliver = onLines;
    return () => {};
  },
  setLogFilter: () => {},
  onResync: () => () => {},
}));

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("fetch", () => new Promise(() => {})); // the backlog never arrives
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      disconnect() {}
    },
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

const VIEW_PX = 400;

/**
 * Renders the view and gives its scroll container the geometry jsdom lacks: a 400 px viewport
 * over the list's full height, with scrollTop clamped as a browser does.
 */
function renderView(): HTMLElement {
  render(<LogView />);
  const el = screen.getByText("Waiting for log lines…").parentElement!;
  const height = () => Math.max(VIEW_PX, parseInt((el.firstElementChild as HTMLElement | null)?.style.height || "0"));
  let top = 0;
  Object.defineProperties(el, {
    clientHeight: { configurable: true, get: () => VIEW_PX },
    scrollHeight: { configurable: true, get: height },
    scrollTop: {
      configurable: true,
      get: () => top,
      set: (v: number) => (top = Math.max(0, Math.min(v, height() - VIEW_PX))),
    },
  });
  return el;
}

function deliver(lines: LogRecord[]) {
  live.deliver?.(lines);
  act(() => vi.advanceTimersByTime(NOTIFY_MS));
}

function scrollTo(el: HTMLElement, top: number) {
  el.scrollTop = top;
  fireEvent.scroll(el);
}

const lines = (n: number, tag: string) => Array.from({ length: n }, (_, i) => line({ message: `${tag}${i}` }));

describe("LogView", () => {
  it("holds the rows still while the user reads older lines, even with the buffer full", () => {
    const el = renderView();
    deliver(lines(LOG_CAPACITY, "old"));

    scrollTo(el, 0); // up to the oldest line
    expect(screen.getByRole("button", { name: "Resume" })).toBeTruthy(); // paused by scrolling up

    // A full buffer drops its oldest line for each new one, so without the pause old0 would
    // leave the view and every row would shift up.
    deliver(lines(10, "new"));
    expect(screen.getByText("old0")).toBeTruthy();
    expect(screen.getByText("+10 new")).toBeTruthy();

    scrollTo(el, Number.MAX_SAFE_INTEGER); // back to the bottom: live again
    expect(screen.getByRole("button", { name: "Pause" })).toBeTruthy();
    expect(screen.getByText("new9")).toBeTruthy();
    expect(screen.queryByText("+10 new")).toBeNull();
  });

  it("goes live from Jump to latest", () => {
    const el = renderView();
    deliver(lines(100, "a"));
    scrollTo(el, 0);
    deliver(lines(3, "b"));
    expect(screen.queryByText("b2")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Jump to latest" }));
    act(() => vi.advanceTimersByTime(NOTIFY_MS));
    expect(screen.getByRole("button", { name: "Pause" })).toBeTruthy();
    expect(screen.getByText("b2")).toBeTruthy();
  });

  it("keeps a pause from the button when the user scrolls back to the bottom", () => {
    const el = renderView();
    deliver(lines(100, "a"));
    fireEvent.click(screen.getByRole("button", { name: "Pause" }));

    scrollTo(el, 0);
    scrollTo(el, Number.MAX_SAFE_INTEGER);
    expect(screen.getByRole("button", { name: "Resume" })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    expect(screen.getByRole("button", { name: "Pause" })).toBeTruthy();
  });
});

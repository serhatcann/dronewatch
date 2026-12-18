import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { LogFeed, NOTIFY_MS } from "./log-feed";
import { line } from "./test-fixtures";

function messages(feed: LogFeed): string[] {
  return Array.from({ length: feed.length }, (_, i) => feed.at(i).message);
}

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe("LogFeed", () => {
  it("is bounded: the oldest lines fall out", () => {
    const feed = new LogFeed(3, 3);
    feed.append([line({ message: "a" }), line({ message: "b" })]);
    feed.append([line({ message: "c" }), line({ message: "d" })]);
    expect(messages(feed)).toEqual(["b", "c", "d"]);
  });

  it("tells React at most once per interval, however many batches arrive", () => {
    const feed = new LogFeed();
    let notified = 0;
    feed.subscribe(() => notified++);
    for (let i = 0; i < 50; i++) feed.append([line()]);
    expect(notified).toBe(0);
    vi.advanceTimersByTime(NOTIFY_MS);
    expect(notified).toBe(1);
    expect(feed.length).toBe(50);
    feed.dispose();
  });

  it("cancels the pending notification on dispose", () => {
    const feed = new LogFeed();
    let notified = 0;
    feed.subscribe(() => notified++);
    feed.append([line()]);
    feed.dispose();
    vi.advanceTimersByTime(NOTIFY_MS * 2);
    expect(notified).toBe(0);
  });

  describe("pause", () => {
    it("holds new lines aside, counts them, and shows them on resume", () => {
      const feed = new LogFeed(10, 10);
      feed.append([line({ message: "before" })]);
      feed.pause();
      feed.append([line({ message: "p1" }), line({ message: "p2" })]);
      expect(messages(feed)).toEqual(["before"]);
      expect(feed.newWhilePaused).toBe(2);
      feed.resume();
      expect(messages(feed)).toEqual(["before", "p1", "p2"]);
      expect(feed.newWhilePaused).toBe(0);
      expect(feed.paused).toBe(false);
    });

    it("bounds the pending buffer: the newest lines are kept, and all are counted", () => {
      const feed = new LogFeed(10, 3);
      feed.pause();
      for (const m of ["1", "2", "3", "4", "5"]) feed.append([line({ message: m })]);
      expect(feed.newWhilePaused).toBe(5);
      feed.resume();
      expect(messages(feed)).toEqual(["3", "4", "5"]);
    });
  });

  describe("filter", () => {
    it("applies to the lines held at once, and to lines arriving later", () => {
      const feed = new LogFeed();
      feed.append([line({ message: "info", level: "INFO" }), line({ message: "err", level: "ERROR" })]);
      let notified = 0;
      feed.subscribe(() => notified++);
      feed.setFilter({ min_level: "WARN" });
      expect(notified).toBe(1); // immediately, not after the interval
      expect(messages(feed)).toEqual(["err"]);
      feed.append([line({ message: "debug", level: "DEBUG" }), line({ message: "warn", level: "WARN" })]);
      expect(messages(feed)).toEqual(["err", "warn"]);
      feed.dispose();
    });

    it("applies to the pending lines too", () => {
      const feed = new LogFeed();
      feed.pause();
      feed.append([line({ source: "kernel" }), line({ source: "agent" })]);
      feed.setFilter({ source: "agent" });
      expect(feed.newWhilePaused).toBe(1);
    });
  });

  it("seeds from a newest-first backlog, merged with live lines without duplicates, in time order", () => {
    const feed = new LogFeed();
    const [old1, old2, live] = [line({ message: "old1" }), line({ message: "old2" }), line({ message: "live" })];
    feed.append([live]);
    feed.seed([live, old2, old1]); // GET /api/logs is newest first, and already has the live line
    expect(messages(feed)).toEqual(["old1", "old2", "live"]);
  });
});

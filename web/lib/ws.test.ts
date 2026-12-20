// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { narrowFleet, onResync, startLive } from "./ws";

/** Stands in for the browser's WebSocket: records what is sent, and opens or closes on demand. */
class FakeSocket {
  static readonly OPEN = 1;
  static last: FakeSocket;
  readyState = 0;
  sent: unknown[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((m: { data: unknown }) => void) | null = null;
  onclose: (() => void) | null = null;

  constructor() {
    FakeSocket.last = this;
  }
  send(data: string) {
    this.sent.push(JSON.parse(data));
  }
  open() {
    this.readyState = FakeSocket.OPEN;
    this.onopen?.();
  }
  close() {
    this.readyState = 3;
    this.onclose?.();
  }
}

describe("narrowFleet", () => {
  let stop: () => void;
  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("WebSocket", FakeSocket);
    stop = startLive();
    FakeSocket.last.open();
  });
  afterEach(() => {
    stop();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it("narrows the fleet topic to one drone, keeps it across a reconnect, and widens it with a resync", () => {
    const resyncs: string[] = [];
    const off = onResync((t) => resyncs.push(t));
    const first = FakeSocket.last;
    expect(first.sent).toEqual([{ op: "subscribe", topic: "fleet" }]);

    const widen = narrowFleet("drn-0042");
    expect(first.sent.at(-1)).toEqual({ op: "subscribe", topic: "fleet", drone: "drn-0042" });

    first.close(); // the connection drops
    vi.runOnlyPendingTimers(); // the backoff ends and it reconnects
    const second = FakeSocket.last;
    expect(second).not.toBe(first);
    second.open();
    expect(second.sent[0]).toEqual({ op: "subscribe", topic: "fleet", drone: "drn-0042" });

    resyncs.length = 0;
    widen();
    expect(second.sent.at(-1)).toEqual({ op: "subscribe", topic: "fleet" });
    expect(resyncs).toEqual(["fleet"]); // the fleet snapshots missed the other drones
    off();
  });

  it("leaves a newer narrowing alone when an older one is widened", () => {
    const widenA = narrowFleet("drn-0001");
    const widenB = narrowFleet("drn-0002");
    widenA();
    expect(FakeSocket.last.sent.at(-1)).toEqual({ op: "subscribe", topic: "fleet", drone: "drn-0002" });
    widenB(); // ws.ts holds module state: leave the whole fleet for the next test
  });
});

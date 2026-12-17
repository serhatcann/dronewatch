// The live connection to /ws (PLAN.md §3.4): connect, and reconnect after a drop.

import type { ClientMessage, LiveEvent } from "./contracts";
import { parseFrame } from "./live";

const RETRY_MS = 2000;

/** What this UI subscribes to: the whole fleet topic and every log line. */
const SUBSCRIPTIONS: ClientMessage[] = [
  { op: "subscribe", topic: "fleet" },
  { op: "subscribe", topic: "logs" },
];

export interface LiveHandlers {
  /** Called once per frame with all of its events, so the UI updates once per frame. */
  onEvents(events: LiveEvent[]): void;
  /** Called on every (re)connect, after subscribing: refetch REST snapshots here, since events were missed (§3.4). */
  onOpen(): void;
}

/** Opens the live connection and keeps it open until the returned function is called. */
export function connectLive(handlers: LiveHandlers): () => void {
  let socket: WebSocket | null = null;
  let retryTimer: ReturnType<typeof setTimeout> | undefined;
  let stopped = false;

  const connect = () => {
    const scheme = window.location.protocol === "https:" ? "wss" : "ws";
    const ws = new WebSocket(`${scheme}://${window.location.host}/ws`);
    socket = ws;
    // Subscribe again on every (re)connect, then refetch the snapshots (§3.4).
    ws.onopen = () => {
      for (const m of SUBSCRIPTIONS) ws.send(JSON.stringify(m));
      handlers.onOpen();
    };
    ws.onmessage = (msg) => {
      if (typeof msg.data !== "string") return;
      const events = parseFrame(msg.data);
      if (events.length > 0) handlers.onEvents(events);
    };
    // An error is always followed by close, so close alone schedules the retry.
    ws.onclose = () => {
      if (!stopped) retryTimer = setTimeout(connect, RETRY_MS);
    };
  };

  connect();
  return () => {
    stopped = true;
    clearTimeout(retryTimer);
    socket?.close();
  };
}

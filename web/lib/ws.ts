// The live connection to /ws (PLAN.md §3.4): connect, and reconnect after a drop.
// Phase 10 adds subscriptions, backoff and a connection indicator.

import type { LiveEvent } from "./contracts";
import { parseFrame } from "./live";

const RETRY_MS = 2000;

export interface LiveHandlers {
  /** Called once per frame with all of its events, so the UI updates once per frame. */
  onEvents(events: LiveEvent[]): void;
  /** Called on every (re)connect: refetch REST snapshots here, since events were missed (§3.4). */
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
    ws.onopen = () => handlers.onOpen();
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

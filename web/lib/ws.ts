// The one live connection to /ws, shared by the whole app. It subscribes to the
// fleet topic (narrowed to one drone while the Inspector is open), and to logs while a log
// view wants them; reconnects with backoff and jitter;
// subscribes again after every reconnect; and hands each frame to the stores in one go.
//
// Events missed while disconnected, or dropped by the server for a slow client (lagged), are
// recovered by refetching REST snapshots: onResync tells the owners of each topic when.

import { useEffect, useSyncExternalStore } from "react";

import type { Alert, ClientMessage, Command, DroneView, LogFilter, LogRecord, Topic } from "./contracts";
import { parseFrame } from "./live";
import { alerts, commands, fleet } from "./stores";

export type LiveStatus = "connecting" | "live" | "reconnecting";

const BACKOFF_MIN_MS = 500;
const BACKOFF_MAX_MS = 10_000;

/**
 * The wait before reconnect attempt n (0 for the first): an exponential ceiling, and a random
 * point in its upper half, so a server restart isn't followed by every browser at once.
 */
export function backoffDelay(attempt: number, random: number): number {
  const ceiling = Math.min(BACKOFF_MAX_MS, BACKOFF_MIN_MS * 2 ** attempt);
  return ceiling / 2 + (random * ceiling) / 2;
}

let socket: WebSocket | null = null;
let status: LiveStatus = "connecting";
let attempt = 0;
let retryTimer: ReturnType<typeof setTimeout> | undefined;
let logSub: { filter: LogFilter; onLines: (lines: LogRecord[]) => void } | null = null;
let fleetDrone: string | null = null; // the drone the fleet topic is narrowed to; null for the whole fleet

const statusListeners = new Set<() => void>();
const resyncListeners = new Set<(topic: Topic) => void>();

function setStatus(s: LiveStatus) {
  status = s;
  for (const l of statusListeners) l();
}

function resync(topic: Topic) {
  for (const l of resyncListeners) l(topic);
}

function send(m: ClientMessage) {
  if (socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify(m));
}

function fleetSubscription(): ClientMessage {
  return fleetDrone === null ? { op: "subscribe", topic: "fleet" } : { op: "subscribe", topic: "fleet", drone: fleetDrone };
}

function connect() {
  const scheme = window.location.protocol === "https:" ? "wss" : "ws";
  const ws = new WebSocket(`${scheme}://${window.location.host}/ws`);
  socket = ws;
  ws.onopen = () => {
    attempt = 0;
    send(fleetSubscription());
    if (logSub) send({ op: "subscribe", topic: "logs", filter: logSub.filter });
    setStatus("live");
    resync("fleet");
    if (logSub) resync("logs");
  };
  ws.onmessage = (msg) => {
    if (typeof msg.data === "string") dispatch(msg.data);
  };
  // An error is always followed by close, so close alone schedules the retry.
  ws.onclose = () => {
    if (socket !== ws) return; // stopped, or replaced
    socket = null;
    setStatus("reconnecting");
    retryTimer = setTimeout(connect, backoffDelay(attempt++, Math.random()));
  };
}

/** Sorts one frame's events by kind, so each store changes, and notifies, once per frame. */
function dispatch(raw: string) {
  const drones: DroneView[] = [];
  const alertList: Alert[] = [];
  const commandList: Command[] = [];
  const lines: LogRecord[] = [];
  const lagged = new Set<Topic>();
  for (const e of parseFrame(raw)) {
    switch (e.type) {
      case "drone_state":
        drones.push(e.data);
        break;
      case "alert":
        alertList.push(e.data);
        break;
      case "command":
        commandList.push(e.data);
        break;
      case "log":
        lines.push(e.data);
        break;
      case "lagged":
        lagged.add(e.data.topic);
        break;
    }
  }
  fleet.upsert(drones);
  alerts.upsert(alertList);
  commands.upsert(commandList);
  if (lines.length > 0) logSub?.onLines(lines);
  for (const t of lagged) resync(t);
}

/** Opens the connection; the returned function closes it and stops reconnecting. */
export function startLive(): () => void {
  setStatus("connecting");
  connect();
  return () => {
    clearTimeout(retryTimer);
    const ws = socket;
    socket = null;
    ws?.close();
  };
}

/** Calls fn(topic) whenever that topic's snapshot must be refetched: after every (re)connect and every lagged event. */
export function onResync(fn: (topic: Topic) => void): () => void {
  resyncListeners.add(fn);
  return () => resyncListeners.delete(fn);
}

/**
 * Runs load now, and again after every fleet resync (reconnect or lagged event), aborting the
 * run before. For a view's own REST snapshots; load must be stable (useCallback). A failed run
 * is dropped: the live events keep coming, and the next resync loads again.
 */
export function useFleetSnapshot(load: (signal: AbortSignal) => Promise<unknown>): void {
  useEffect(() => {
    let ctrl = new AbortController();
    const run = () => {
      ctrl.abort();
      ctrl = new AbortController();
      load(ctrl.signal).catch(() => {});
    };
    run();
    const off = onResync((topic) => topic === "fleet" && run());
    return () => {
      off();
      ctrl.abort();
    };
  }, [load]);
}

/**
 * Narrows the fleet topic to one drone, for a view that shows only that drone (the Inspector),
 * so the server stops sending the rest of the fleet. The returned function widens it again and
 * resyncs the fleet: the stores missed the other drones' events in the meantime.
 */
export function narrowFleet(droneId: string): () => void {
  fleetDrone = droneId;
  send(fleetSubscription());
  return () => {
    if (fleetDrone !== droneId) return;
    fleetDrone = null;
    send(fleetSubscription());
    resync("fleet");
  };
}

/** Subscribes to log lines with filter. One log view at a time; the returned function unsubscribes. */
export function subscribeLogs(filter: LogFilter, onLines: (lines: LogRecord[]) => void): () => void {
  const sub = { filter, onLines };
  logSub = sub;
  send({ op: "subscribe", topic: "logs", filter });
  return () => {
    if (logSub !== sub) return;
    logSub = null;
    send({ op: "unsubscribe", topic: "logs" });
  };
}

/** Changes the log subscription's filter on the server: subscribing again replaces it. */
export function setLogFilter(filter: LogFilter): void {
  if (!logSub) return;
  logSub.filter = filter;
  send({ op: "subscribe", topic: "logs", filter });
}

function subscribeStatus(l: () => void) {
  statusListeners.add(l);
  return () => statusListeners.delete(l);
}

export function useLiveStatus(): LiveStatus {
  return useSyncExternalStore(
    subscribeStatus,
    () => status,
    () => "connecting",
  );
}

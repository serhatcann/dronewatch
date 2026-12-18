// REST client for the UI API (PLAN.md §3.3): plain fetch, no query library. URLs are relative:
// the gateway serves the UI and /api from one origin (D-08), so nothing is baked in at build time.

import type {
  Alert,
  Command,
  CreateCommandRequest,
  DroneDetail,
  DroneView,
  LogFilter,
  LogRecord,
  TelemetryPoint,
} from "./contracts";

/** A non-2xx answer, with the server's {"error": "…"} message when it sent one. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, { cache: "no-store", ...init });
  if (!res.ok) {
    const body = (await res.json().catch(() => null)) as { error?: string } | null;
    throw new ApiError(res.status, body?.error ?? `${init?.method ?? "GET"} ${path}: ${res.status}`);
  }
  return (await res.json()) as T;
}

export function fetchDrones(signal?: AbortSignal): Promise<DroneView[]> {
  return request("/api/drones", { signal });
}

export function fetchOpenAlerts(signal?: AbortSignal): Promise<Alert[]> {
  return request("/api/alerts?status=ACTIVE,ACKNOWLEDGED", { signal });
}

/** Acknowledges an alert; repeating it is harmless. A RESOLVED alert answers 409. */
export function ackAlert(id: string, operator: string): Promise<Alert> {
  return request(`/api/alerts/${encodeURIComponent(id)}/ack`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ operator }),
  });
}

/** The newest log lines that pass the filter, newest first. */
export function fetchLogs(filter: LogFilter, limit: number, signal?: AbortSignal): Promise<LogRecord[]> {
  const q = new URLSearchParams({ limit: String(limit) });
  if (filter.drone) q.set("drone", filter.drone);
  if (filter.min_level) q.set("min_level", filter.min_level);
  if (filter.source) q.set("source", filter.source);
  return request(`/api/logs?${q}`, { signal });
}

/** One drone with its latest telemetry and open alerts. A drone that doesn't exist answers 404. */
export function fetchDrone(id: string, signal?: AbortSignal): Promise<DroneDetail> {
  return request(`/api/drones/${encodeURIComponent(id)}`, { signal });
}

/** A drone's alerts in every status, newest first. */
export function fetchDroneAlerts(id: string, signal?: AbortSignal): Promise<Alert[]> {
  return request(`/api/alerts?drone_id=${encodeURIComponent(id)}`, { signal });
}

/** A drone's telemetry over the last hour, averaged into 10 s buckets, oldest first (the server's defaults). */
export function fetchTelemetry(id: string, signal?: AbortSignal): Promise<TelemetryPoint[]> {
  return request(`/api/drones/${encodeURIComponent(id)}/telemetry`, { signal });
}

/** A drone's latest commands, newest first. */
export function fetchCommands(id: string, limit: number, signal?: AbortSignal): Promise<Command[]> {
  return request(`/api/drones/${encodeURIComponent(id)}/commands?limit=${limit}`, { signal });
}

/**
 * Queues a command (202 with it, PENDING). Sending the same key again returns the command the
 * first request created, so a retry after a lost response can't queue a second one.
 */
export function createCommand(droneId: string, req: CreateCommandRequest, key: string): Promise<Command> {
  return request(`/api/drones/${encodeURIComponent(droneId)}/commands`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "Idempotency-Key": key },
    body: JSON.stringify(req),
  });
}

/**
 * A fresh Idempotency-Key: 128 random bits in hex. Not crypto.randomUUID, which exists only in
 * secure contexts (https or localhost), while the UI is also reached over plain http by host
 * name, as Playwright does at http://gateway:3000.
 */
export function newIdempotencyKey(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("");
}

// REST client for the UI API (PLAN.md §3.3): plain fetch, no query library. URLs are relative:
// the gateway serves the UI and /api from one origin (D-08), so nothing is baked in at build time.

import type { Alert, DroneView, LogFilter, LogRecord } from "./contracts";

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

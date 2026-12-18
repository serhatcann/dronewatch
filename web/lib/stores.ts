// The app's live stores. lib/ws.ts feeds them from /ws; snapshots from lib/api.ts reconcile them.

import { useSyncExternalStore } from "react";

import type { Alert, Command, DroneView } from "./contracts";
import { createStore, emptySnapshot, type Store, type Versioned } from "./store";

/** Every drone, by ID. The fleet is bounded by the registry, so nothing is evicted. */
export const fleet = createStore<DroneView>({ key: (d) => d.id });

/** Alerts by ID. Resolved ones are kept only as a bounded tail. */
export const alerts = createStore<Alert>({
  key: (a) => a.id,
  limit: 2000,
  evictable: (a) => a.status === "RESOLVED",
});

/** Commands by ID. Finished ones are kept only as a bounded tail. */
export const commands = createStore<Command>({
  key: (c) => c.id,
  limit: 1000,
  evictable: isFinished,
});

export function isOpen(a: Alert): boolean {
  return a.status !== "RESOLVED";
}

/** COMPLETED, FAILED and TIMED_OUT are final (§3.6). */
export function isFinished(c: Command): boolean {
  return c.status === "COMPLETED" || c.status === "FAILED" || c.status === "TIMED_OUT";
}

/** Reads a store and re-renders when it changes. */
export function useStore<T extends Versioned>(store: Store<T>): ReadonlyMap<string, T> {
  return useSyncExternalStore(store.subscribe, store.getSnapshot, emptySnapshot<T>);
}

/**
 * Reads one entity. It re-renders only when that entity changes: the selected value stays the
 * same object while other keys change.
 */
export function useEntity<T extends Versioned>(store: Store<T>, key: string): T | undefined {
  return useSyncExternalStore(
    store.subscribe,
    () => store.getSnapshot().get(key),
    () => undefined,
  );
}

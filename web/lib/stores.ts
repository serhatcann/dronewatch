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
  evictable: (c) => c.status === "COMPLETED" || c.status === "FAILED" || c.status === "TIMED_OUT",
});

export function isOpen(a: Alert): boolean {
  return a.status !== "RESOLVED";
}

/** Reads a store and re-renders when it changes. */
export function useStore<T extends Versioned>(store: Store<T>): ReadonlyMap<string, T> {
  return useSyncExternalStore(store.subscribe, store.getSnapshot, emptySnapshot<T>);
}

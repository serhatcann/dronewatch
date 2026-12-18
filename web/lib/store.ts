// Small external stores for live entities (drones, alerts, commands), read with React's
// useSyncExternalStore. No state library: a Map, a listener set and version-checked writes.

/** Every entity the server pushes carries a version that goes up with each change (§3.4). */
export interface Versioned {
  version: number;
}

export interface Store<T extends Versioned> {
  subscribe(listener: () => void): () => void;
  /** The current entities. A new Map after every change, so React sees the change by identity. */
  getSnapshot(): ReadonlyMap<string, T>;
  /** Applies each item only if it is newer than the one held, then notifies once. */
  upsert(items: readonly T[]): void;
  /**
   * Applies a REST snapshot that holds every entity matching inScope. A held entity in scope that
   * the snapshot lacks has left the scope meanwhile (an open alert that resolved while we were
   * disconnected), so it is dropped. Newer held entities still win, as with upsert.
   */
  reconcile(snapshot: readonly T[], inScope: (item: T) => boolean): void;
}

export interface StoreOptions<T> {
  key(item: T): string;
  /**
   * Bounds the store: past `limit` entities, the least recently updated evictable ones (resolved
   * alerts, finished commands) are dropped. They are kept at all only so a stale copy can't
   * bring them back.
   */
  limit?: number;
  evictable?(item: T): boolean;
}

const EMPTY: ReadonlyMap<string, never> = new Map<string, never>();

/** The snapshot for server rendering: stores are filled only in the browser. */
export function emptySnapshot<T>(): ReadonlyMap<string, T> {
  return EMPTY;
}

export function createStore<T extends Versioned>(opts: StoreOptions<T>): Store<T> {
  let map: ReadonlyMap<string, T> = EMPTY;
  const listeners = new Set<() => void>();

  // Writes items into next (a private copy of map, made on the first real change).
  function apply(next: Map<string, T> | null, items: readonly T[]): Map<string, T> | null {
    for (const item of items) {
      const k = opts.key(item);
      const held = (next ?? map).get(k);
      if (held && held.version >= item.version) continue;
      next ??= new Map(map);
      next.delete(k); // re-insert, so Map order is least recently updated first
      next.set(k, item);
    }
    return next;
  }

  function commit(next: Map<string, T> | null): void {
    if (next === null) return; // nothing changed: same snapshot, no render
    if (opts.limit !== undefined && opts.evictable && next.size > opts.limit) {
      for (const [k, item] of next) {
        if (next.size <= opts.limit) break;
        if (opts.evictable(item)) next.delete(k);
      }
    }
    map = next;
    for (const l of listeners) l();
  }

  return {
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    getSnapshot: () => map,
    upsert(items) {
      commit(apply(null, items));
    },
    reconcile(snapshot, inScope) {
      const keys = new Set(snapshot.map(opts.key));
      let next: Map<string, T> | null = null;
      for (const [k, item] of map) {
        if (inScope(item) && !keys.has(k)) {
          next ??= new Map(map);
          next.delete(k);
        }
      }
      commit(apply(next, snapshot));
    },
  };
}

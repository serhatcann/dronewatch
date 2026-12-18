// The live log's data, kept outside React state. Lines go into a fixed ring buffer as they
// arrive; React hears about it through a version number bumped at most every NOTIFY_MS, so a
// burst of thousands of lines costs one render of the visible rows, not one per line.

import type { LogFilter, LogRecord } from "./contracts";
import { logKey } from "./live";
import { matchesLog } from "./log-filter";
import { RingBuffer } from "./ring";

export const LOG_CAPACITY = 5000;
export const PENDING_CAPACITY = 5000;
export const NOTIFY_MS = 150;

export class LogFeed {
  private readonly lines: RingBuffer<LogRecord>;
  private readonly pending: RingBuffer<LogRecord>; // what arrived while paused, newest kept
  private readonly listeners = new Set<() => void>();
  private timer: ReturnType<typeof setTimeout> | undefined;
  private version = 0;

  filter: LogFilter = {};
  paused = false;
  /** Lines that arrived while paused, including any the pending buffer had to drop. */
  newWhilePaused = 0;

  constructor(capacity = LOG_CAPACITY, pendingCapacity = PENDING_CAPACITY) {
    this.lines = new RingBuffer(capacity);
    this.pending = new RingBuffer(pendingCapacity);
  }

  get length(): number {
    return this.lines.length;
  }

  /** The line at index i, oldest (0) to newest. */
  at(i: number): LogRecord {
    return this.lines.at(i);
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  getVersion = (): number => this.version;

  /** Takes a batch of live lines. Lines the filter rejects are dropped. */
  append(batch: readonly LogRecord[]): void {
    const lines = batch.filter((l) => matchesLog(this.filter, l));
    if (lines.length === 0) return;
    if (this.paused) {
      this.pending.push(lines);
      this.newWhilePaused += lines.length;
    } else {
      this.lines.push(lines);
    }
    this.scheduleNotify();
  }

  /**
   * Fills the view from a REST backlog (newest first, as GET /api/logs returns it), merged with
   * what is already shown: duplicates are skipped and the result is in time order.
   */
  seed(backlog: readonly LogRecord[]): void {
    const seen = new Set<string>();
    const merged = [...this.lines.toArray(), ...backlog]
      .filter((l) => {
        const k = logKey(l);
        if (seen.has(k) || !matchesLog(this.filter, l)) return false;
        seen.add(k);
        return true;
      })
      .sort((a, b) => Date.parse(a.ts) - Date.parse(b.ts));
    this.lines.clear();
    this.lines.push(merged);
    this.notifyNow();
  }

  /** Changes the filter and applies it to the lines held, at once. */
  setFilter(filter: LogFilter): void {
    this.filter = filter;
    const keep = (l: LogRecord) => matchesLog(filter, l);
    this.lines.retain(keep);
    this.pending.retain(keep);
    this.newWhilePaused = this.pending.length;
    this.notifyNow();
  }

  pause(): void {
    this.paused = true;
    this.notifyNow();
  }

  /** Resumes, moving what arrived meanwhile into the view. */
  resume(): void {
    this.lines.push(this.pending.toArray());
    this.pending.clear();
    this.newWhilePaused = 0;
    this.paused = false;
    this.notifyNow();
  }

  /** Cancels the pending notification; call on unmount. React removes its own listener. */
  dispose(): void {
    clearTimeout(this.timer);
    this.timer = undefined;
  }

  private scheduleNotify(): void {
    this.timer ??= setTimeout(() => {
      this.timer = undefined;
      this.bump();
    }, NOTIFY_MS);
  }

  private notifyNow(): void {
    clearTimeout(this.timer);
    this.timer = undefined;
    this.bump();
  }

  private bump(): void {
    this.version++;
    for (const l of this.listeners) l();
  }
}

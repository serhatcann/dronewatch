"use client";

import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { fetchLogs } from "@/lib/api";
import type { Level, LogRecord, Source } from "@/lib/contracts";
import { logTime } from "@/lib/format";
import { logKey } from "@/lib/live";
import { LogFeed } from "@/lib/log-feed";
import { logFilter, type Severity } from "@/lib/log-filter";
import { cn, PRESSED } from "@/lib/utils";
import { useVisibleRows } from "@/lib/visible-rows";
import { onResync, setLogFilter, subscribeLogs } from "@/lib/ws";

const ROW_HEIGHT = 20; // px; every row has this height, so windowing and scrolling are arithmetic
const BACKLOG = 200; // lines fetched when the view opens or its filter changes
const SEARCH_DEBOUNCE_MS = 300;

const severities: { value: Severity; label: string }[] = [
  { value: "all", label: "All" },
  { value: "info", label: "Info" },
  { value: "warn", label: "Warn" },
  { value: "critical", label: "Critical" },
];

const sources: { value: Source | "all"; label: string }[] = [
  { value: "all", label: "All" },
  { value: "kernel", label: "Kernel" },
  { value: "agent", label: "Agent" },
];

/**
 * The live log. Lines live in a LogFeed outside React state; this component re-renders when the
 * feed's version moves (at most every 150 ms), and then only the rows in view.
 */
export function LogView() {
  const [feed] = useState(() => new LogFeed());
  const version = useSyncExternalStore(feed.subscribe, feed.getVersion, feed.getVersion);

  const [severity, setSeverity] = useState<Severity>("all");
  const [source, setSource] = useState<Source | "all">("all");
  const [search, setSearch] = useState("");
  const drone = useDebounced(search, SEARCH_DEBOUNCE_MS);
  const filter = useMemo(() => logFilter(severity, source, drone), [severity, source, drone]);

  // Live lines for as long as the view is mounted.
  useEffect(() => {
    const unsubscribe = subscribeLogs(feed.filter, (lines) => feed.append(lines));
    return () => {
      unsubscribe();
      feed.dispose();
    };
  }, [feed]);

  // A new filter applies to the lines held at once, then on the server, and brings a fresh
  // backlog; so does every reconnect or lagged event while it holds.
  useEffect(() => {
    feed.setFilter(filter);
    setLogFilter(filter);
    let ctrl: AbortController | undefined;
    const reseed = () => {
      ctrl?.abort();
      ctrl = new AbortController();
      fetchLogs(filter, BACKLOG, ctrl.signal)
        .then((lines) => feed.seed(lines))
        .catch(() => {}); // aborted, or the server is down: live lines still arrive
    };
    reseed();
    const off = onResync((topic) => topic === "logs" && reseed());
    return () => {
      off();
      ctrl?.abort();
    };
  }, [feed, filter]);

  // Lines can arrive between version bumps, and scrolling re-renders too, so a render may show
  // more lines than the last version announced: everything below goes by the count this render
  // actually shows.
  const count = feed.length;
  const scrollRef = useRef<HTMLDivElement>(null);
  const visible = useVisibleRows(scrollRef, count, ROW_HEIGHT, 20);

  // Follow the tail only while the user is at the bottom: after every render that changed the
  // lines, and before it is painted, the view goes to the very end.
  const following = useRef(true);
  const [atBottom, setAtBottom] = useState(true);
  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (el && following.current) el.scrollTop = el.scrollHeight;
  }, [count, version]);

  // Scrolling up to read pauses the feed, so the rows hold still: once the buffer is full,
  // every new line drops the oldest and would shift each row up under the reader. Back at the
  // bottom, the feed resumes. A pause from the button stays until Resume.
  const autoPaused = useRef(false);

  function onScroll() {
    const el = scrollRef.current;
    if (!el) return;
    const bottom = el.scrollHeight - el.scrollTop - el.clientHeight < ROW_HEIGHT;
    following.current = bottom;
    setAtBottom(bottom);
    if (!bottom && !feed.paused) {
      autoPaused.current = true;
      feed.pause();
    } else if (bottom && autoPaused.current) {
      autoPaused.current = false;
      feed.resume();
    }
  }

  /** Resume and Jump to latest: the lines held back join the view, which follows the tail again. */
  function goLive() {
    autoPaused.current = false;
    if (feed.paused) feed.resume();
    following.current = true; // the layout effect scrolls to the end once the new lines render
    setAtBottom(true);
    const el = scrollRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }

  function togglePause() {
    if (feed.paused) {
      goLive();
    } else {
      autoPaused.current = false;
      feed.pause();
    }
  }

  return (
    <section aria-labelledby="log-heading" className="flex min-h-0 flex-col rounded-lg border bg-card">
      <div className="flex flex-wrap items-center gap-2 border-b px-3 py-2">
        <h2 id="log-heading" className="mr-2 text-sm font-semibold">
          Live log
        </h2>
        <ToggleGroup
          aria-label="Severity filter"
          size="sm"
          variant="outline"
          spacing={0}
          value={[severity]}
          onValueChange={(v) => v.length > 0 && setSeverity(v[0] as Severity)}
        >
          {severities.map((s) => (
            <ToggleGroupItem key={s.value} value={s.value} className={PRESSED}>
              {s.label}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <ToggleGroup
          aria-label="Source filter"
          size="sm"
          variant="outline"
          spacing={0}
          value={[source]}
          onValueChange={(v) => v.length > 0 && setSource(v[0] as Source | "all")}
        >
          {sources.map((s) => (
            <ToggleGroupItem key={s.value} value={s.value} className={PRESSED}>
              {s.label}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <Input
          type="search"
          aria-label="Filter logs by device"
          placeholder="Device…"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          className="h-7 w-36"
        />
        <div className="ml-auto flex items-center gap-2">
          {feed.paused && feed.newWhilePaused > 0 && (
            <span className="rounded-md bg-status-warning/15 px-1.5 py-0.5 text-xs font-medium text-status-warning tabular-nums">
              +{feed.newWhilePaused} new
            </span>
          )}
          <Button size="sm" variant="outline" onClick={togglePause}>
            {feed.paused ? "Resume" : "Pause"}
          </Button>
        </div>
      </div>

      <div className="relative">
        <div ref={scrollRef} onScroll={onScroll} className="h-96 overflow-y-auto font-mono text-xs">
          {count === 0 ? (
            <p className="py-8 text-center font-sans text-sm text-muted-foreground">Waiting for log lines…</p>
          ) : (
            <div role="list" aria-label="Log lines" className="relative" style={{ height: count * ROW_HEIGHT }}>
              {visible.map((i) => {
                const line = feed.at(i);
                return (
                  <div
                    key={logKey(line)}
                    role="listitem"
                    className="absolute inset-x-0 top-0"
                    style={{ height: ROW_HEIGHT, transform: `translateY(${i * ROW_HEIGHT}px)` }}
                  >
                    <LogRow line={line} />
                  </div>
                );
              })}
            </div>
          )}
        </div>
        {!atBottom && (
          <Button
            size="sm"
            variant="secondary"
            className="absolute right-4 bottom-3 shadow-md"
            onClick={goLive}
          >
            Jump to latest
          </Button>
        )}
      </div>
    </section>
  );
}

function useDebounced<T>(value: T, ms: number): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setDebounced(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return debounced;
}

const levelTone: Record<Level, string> = {
  DEBUG: "text-log-debug",
  INFO: "text-log-info",
  WARN: "text-status-warning",
  ERROR: "text-status-critical",
  CRITICAL: "font-bold text-status-critical",
};

/** One line. Memoized on the line object, which never changes once received. */
const LogRow = memo(function LogRow({ line: l }: { line: LogRecord }) {
  return (
    <div className="flex h-full items-center gap-3 px-3 whitespace-nowrap hover:bg-muted/50">
      <time dateTime={l.ts} className="text-muted-foreground tabular-nums">
        {logTime(l.ts)}
      </time>
      <span className="w-18 shrink-0">{l.drone_id}</span>
      <span className={cn("w-16 shrink-0", levelTone[l.level])}>{l.level}</span>
      <span className="w-12 shrink-0 text-muted-foreground">{l.source}</span>
      <span className="truncate" title={l.message}>
        {l.message}
      </span>
    </div>
  );
});

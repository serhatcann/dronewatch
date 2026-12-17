import type { Level, LogRecord } from "@/lib/contracts";
import { logKey } from "@/lib/live";
import { cn } from "@/lib/utils";

const levelStyle: Record<Level, string> = {
  DEBUG: "text-zinc-500",
  INFO: "text-sky-400",
  WARN: "text-amber-400",
  ERROR: "text-red-400",
  CRITICAL: "font-semibold text-red-300",
};

/**
 * The raw live log: the newest lines first, capped by the caller. Phase 10 replaces it with the
 * ring-buffer, virtualized view with pause, auto-scroll and filters.
 */
export function LiveLog({ lines }: { lines: readonly LogRecord[] }) {
  if (lines.length === 0) {
    return <p className="py-8 text-center text-sm text-muted-foreground">Waiting for log lines…</p>;
  }
  return (
    <ol className="h-112 overflow-y-auto font-mono text-xs leading-5" aria-label="Live log, newest first">
      {lines.map((l) => (
        <li key={logKey(l)} className="flex gap-2 whitespace-nowrap px-1 hover:bg-muted/50">
          <time className="text-muted-foreground" dateTime={l.ts}>
            {new Date(l.ts).toLocaleTimeString()}
          </time>
          <span>{l.drone_id}</span>
          <span className={cn("w-16 shrink-0", levelStyle[l.level])}>{l.level}</span>
          <span className="w-12 shrink-0 text-muted-foreground">{l.source}</span>
          <span className="truncate" title={l.message}>
            {l.message}
          </span>
        </li>
      ))}
    </ol>
  );
}

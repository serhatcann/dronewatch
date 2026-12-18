"use client";

import Link from "next/link";
import { memo, useMemo, useRef, useState } from "react";

import { StatusBadge } from "@/components/status-badge";
import { Input } from "@/components/ui/input";
import { Toggle } from "@/components/ui/toggle";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import type { DroneView } from "@/lib/contracts";
import { type DroneFilter, filterDrones } from "@/lib/fleet";
import { num, opStatusLabel, when } from "@/lib/format";
import { fleet, useStore } from "@/lib/stores";
import { cn, PRESSED } from "@/lib/utils";
import { useVisibleRows } from "@/lib/visible-rows";

const ROW_HEIGHT = 36; // px; every row has this height, so windowing is arithmetic
const COLUMNS = "grid grid-cols-[5.5rem_5.5rem_6rem_7rem_5rem_5rem_3.5rem_minmax(5rem,1fr)] items-center gap-x-3 px-3";

const statusFilters: { value: DroneFilter["status"]; label: string }[] = [
  { value: "ALL", label: "All" },
  { value: "NOMINAL", label: "Nominal" },
  { value: "WARNING", label: "Warning" },
  { value: "OFFLINE", label: "Offline" },
];

/**
 * The drone list. Only the rows in view are in the DOM (useVisibleRows), so a fleet of
 * thousands scrolls smoothly; each row links to the drone's Inspector.
 */
export function DroneList() {
  const drones = useStore(fleet);
  const [filter, setFilter] = useState<DroneFilter>({ status: "ALL", hasAlerts: false, search: "" });
  const rows = useMemo(() => filterDrones(drones.values(), filter), [drones, filter]);

  const scrollRef = useRef<HTMLDivElement>(null);
  const visible = useVisibleRows(scrollRef, rows.length, ROW_HEIGHT, 10);

  return (
    <section aria-labelledby="drones-heading" className="flex min-h-0 flex-col rounded-lg border bg-card">
      <div className="flex flex-wrap items-center gap-2 border-b px-3 py-2">
        <h2 id="drones-heading" className="mr-2 text-sm font-semibold">
          Drones <span className="font-normal text-muted-foreground tabular-nums">({rows.length})</span>
        </h2>
        <ToggleGroup
          aria-label="Status filter"
          size="sm"
          variant="outline"
          spacing={0}
          value={[filter.status]}
          onValueChange={(v) => v.length > 0 && setFilter((f) => ({ ...f, status: v[0] as DroneFilter["status"] }))}
        >
          {statusFilters.map((s) => (
            <ToggleGroupItem key={s.value} value={s.value} className={PRESSED}>
              {s.label}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <Toggle
          size="sm"
          variant="outline"
          className={PRESSED}
          pressed={filter.hasAlerts}
          onPressedChange={(hasAlerts) => setFilter((f) => ({ ...f, hasAlerts }))}
        >
          Has alerts
        </Toggle>
        <Input
          type="search"
          aria-label="Search drones by ID"
          placeholder="Search ID…"
          value={filter.search}
          onChange={(e) => setFilter((f) => ({ ...f, search: e.target.value }))}
          className="ml-auto h-7 w-40"
        />
      </div>

      <div className="overflow-x-auto">
        <div className="min-w-200">
          <div
            aria-hidden
            className={cn(COLUMNS, "h-8 border-b text-xs font-medium text-muted-foreground uppercase")}
          >
            <span>Status</span>
            <span>Drone</span>
            <span>Operation</span>
            <span>Battery</span>
            <span className="text-right">Motor</span>
            <span className="text-right">Signal</span>
            <span className="text-right">Alerts</span>
            <span className="text-right">Last seen</span>
          </div>
          <div ref={scrollRef} className="h-112 overflow-y-auto">
            {rows.length === 0 ? (
              <p className="py-8 text-center text-sm text-muted-foreground">
                {drones.size === 0 ? "Waiting for the fleet…" : "No drones match the filters."}
              </p>
            ) : (
              <div role="list" aria-label="Drones" className="relative" style={{ height: rows.length * ROW_HEIGHT }}>
                {visible.map((i) => (
                  <div
                    key={rows[i].id}
                    role="listitem"
                    aria-posinset={i + 1}
                    aria-setsize={rows.length}
                    className="absolute inset-x-0 top-0"
                    style={{ height: ROW_HEIGHT, transform: `translateY(${i * ROW_HEIGHT}px)` }}
                  >
                    <DroneRow drone={rows[i]} />
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      </div>
    </section>
  );
}

function batteryTone(pct: number | null): string {
  if (pct === null) return "bg-status-offline";
  return pct >= 50 ? "bg-status-nominal" : pct >= 25 ? "bg-status-warning" : "bg-status-critical";
}

/** One drone. Memoized: a frame re-renders only the rows whose drone changed. */
const DroneRow = memo(function DroneRow({ drone: d }: { drone: DroneView }) {
  return (
    // No prefetch: scrolling past a thousand links must not fetch a thousand pages.
    <Link
      href={`/drones/${d.id}`}
      prefetch={false}
      className={cn(COLUMNS, "h-full border-b border-border/50 text-sm hover:bg-muted/50 focus-visible:bg-muted/50")}
    >
      <StatusBadge status={d.display_status} />
      <span className="font-mono">{d.id}</span>
      <span className="truncate text-muted-foreground">{d.op_status ? opStatusLabel[d.op_status] : "—"}</span>
      <span className="flex items-center gap-2">
        <span aria-hidden className="h-1.5 w-12 overflow-hidden rounded-full bg-muted">
          <span
            className={cn("block h-full rounded-full", batteryTone(d.battery_pct))}
            style={{ width: `${Math.max(0, Math.min(100, d.battery_pct ?? 0))}%` }}
          />
        </span>
        <span className="tabular-nums">{num(d.battery_pct, "%")}</span>
      </span>
      <span className="text-right tabular-nums">{num(d.motor_temp_c, " °C", 1)}</span>
      <span className="text-right tabular-nums">{num(d.signal_dbm, " dBm")}</span>
      <span className={cn("text-right tabular-nums", d.open_alerts > 0 ? "text-status-warning" : "text-muted-foreground")}>
        {d.open_alerts}
      </span>
      <span className="text-right text-muted-foreground tabular-nums">{when(d.last_seen_at)}</span>
    </Link>
  );
});

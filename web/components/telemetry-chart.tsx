"use client";

import { useCallback, useEffect, useState } from "react";
import { CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, type TooltipContentProps, XAxis, YAxis } from "recharts";

import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { fetchTelemetry } from "@/lib/api";
import { appendPoint, historyPoint, livePoint, type Metric, type Point, windowOf, withHistory } from "@/lib/series";
import { fleet } from "@/lib/stores";
import { PRESSED } from "@/lib/utils";
import { useFleetSnapshot } from "@/lib/ws";

const metrics: Record<Metric, { label: string; unit: string; digits: number; tone: string }> = {
  motor_temp_c: { label: "Motor temperature", unit: " °C", digits: 1, tone: "text-status-warning" },
  battery_pct: { label: "Battery", unit: "%", digits: 1, tone: "text-status-nominal" },
  signal_dbm: { label: "Signal", unit: " dBm", digits: 0, tone: "text-log-info" },
};

const toggles: { value: Metric; label: string }[] = [
  { value: "motor_temp_c", label: "Temperature" },
  { value: "battery_pct", label: "Battery" },
  { value: "signal_dbm", label: "Signal" },
];

const tickTime = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", hour12: false });
const tooltipTime = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });

/**
 * The drone's last hour, one metric at a time: the REST history (10 s averages), then a point
 * for every drone_state event that carries a newer frame. Both are by device time.
 */
export function TelemetryChart({ droneId }: { droneId: string }) {
  const [series, setSeries] = useState<readonly Point[]>([]);
  const [metric, setMetric] = useState<Metric>("motor_temp_c");

  const load = useCallback(
    (signal: AbortSignal) =>
      fetchTelemetry(droneId, signal).then((h) => setSeries((s) => withHistory(s, h.map(historyPoint)))),
    [droneId],
  );
  useFleetSnapshot(load);

  // The fleet store changes for every drone; appendPoint keeps the same array unless this
  // drone has a newer frame, so other drones' updates don't render the chart.
  useEffect(() => {
    const off = fleet.subscribe(() => {
      const p = livePoint(fleet.getSnapshot().get(droneId));
      if (p) setSeries((s) => appendPoint(s, p));
    });
    return () => {
      off();
    };
  }, [droneId]);

  const m = metrics[metric];
  const domain = windowOf(series);
  const latest = series.at(-1);

  return (
    <section aria-labelledby="chart-heading" className="flex min-w-0 flex-col rounded-lg border bg-card">
      <div className="flex flex-wrap items-center gap-2 border-b px-3 py-2">
        <h2 id="chart-heading" className="mr-2 text-sm font-semibold">
          Last hour
        </h2>
        <ToggleGroup
          aria-label="Chart metric"
          size="sm"
          variant="outline"
          spacing={0}
          value={[metric]}
          onValueChange={(v) => v.length > 0 && setMetric(v[0] as Metric)}
        >
          {toggles.map((t) => (
            <ToggleGroupItem key={t.value} value={t.value} className={PRESSED}>
              {t.label}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        {latest && (
          <p className="ml-auto text-sm tabular-nums">
            <span className="text-muted-foreground">{m.label}: </span>
            {latest[metric].toFixed(m.digits)}
            {m.unit}
          </p>
        )}
      </div>
      {domain === null ? (
        <p className="py-16 text-center text-sm text-muted-foreground">No telemetry in the last hour.</p>
      ) : (
        <figure aria-label={`${m.label} over the last hour`} className="h-72 px-2 py-3 text-muted-foreground">
          <ResponsiveContainer width="100%" height="100%">
            <LineChart data={series} margin={{ top: 4, right: 12, bottom: 0, left: 0 }}>
              <CartesianGrid stroke="currentColor" strokeOpacity={0.15} vertical={false} />
              <XAxis
                dataKey="t"
                type="number"
                scale="time"
                domain={domain}
                tickFormatter={(t: number) => tickTime.format(t)}
                stroke="currentColor"
                tick={{ fill: "currentColor", fontSize: 11 }}
              />
              <YAxis
                domain={["auto", "auto"]}
                width={40}
                stroke="currentColor"
                tick={{ fill: "currentColor", fontSize: 11 }}
              />
              <Tooltip
                isAnimationActive={false}
                cursor={{ stroke: "currentColor", strokeOpacity: 0.4 }}
                content={(props) => <ChartTooltip {...props} metric={metric} />}
              />
              <Line
                dataKey={metric}
                type="monotone"
                dot={false}
                isAnimationActive={false}
                stroke="currentColor"
                strokeWidth={1.5}
                className={m.tone}
              />
            </LineChart>
          </ResponsiveContainer>
        </figure>
      )}
    </section>
  );
}

function ChartTooltip({ active, payload, metric }: TooltipContentProps & { metric: Metric }) {
  const p = payload[0]?.payload as Point | undefined;
  if (!active || !p) return null;
  const m = metrics[metric];
  return (
    <div className="rounded-md border bg-popover px-2 py-1 text-xs text-popover-foreground tabular-nums shadow-md">
      <p className="text-muted-foreground">{tooltipTime.format(p.t)}</p>
      <p>
        {m.label}: {p[metric].toFixed(m.digits)}
        {m.unit}
      </p>
    </div>
  );
}

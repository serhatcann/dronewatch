import { Badge } from "@/components/ui/badge";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { DisplayStatus, DroneView } from "@/lib/contracts";
import { cn } from "@/lib/utils";

// Status is never shown by color alone: the badge always carries its text.
const statusStyle: Record<DisplayStatus, string> = {
  NOMINAL: "bg-emerald-500/15 text-emerald-400",
  WARNING: "bg-amber-500/15 text-amber-400",
  OFFLINE: "bg-zinc-500/20 text-zinc-400",
};

function fmt(value: number | null, unit: string, digits = 0): string {
  return value === null ? "—" : `${value.toFixed(digits)}${unit}`;
}

function time(iso: string | null): string {
  return iso === null ? "never" : new Date(iso).toLocaleTimeString();
}

/** The drone list. Phase 10 replaces it with the virtualized, filterable fleet table. */
export function DroneTable({ drones }: { drones: readonly DroneView[] }) {
  if (drones.length === 0) {
    return <p className="py-8 text-center text-sm text-muted-foreground">No drones have reported yet.</p>;
  }
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>Drone</TableHead>
          <TableHead>Status</TableHead>
          <TableHead>Operation</TableHead>
          <TableHead className="text-right">Battery</TableHead>
          <TableHead className="text-right">Motor</TableHead>
          <TableHead className="text-right">Signal</TableHead>
          <TableHead className="text-right">Last seen</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {drones.map((d) => (
          <TableRow key={d.id}>
            <TableCell className="font-mono">{d.id}</TableCell>
            <TableCell>
              <Badge variant="outline" className={cn("border-transparent", statusStyle[d.display_status])}>
                {d.display_status}
              </Badge>
            </TableCell>
            <TableCell className="text-muted-foreground">{d.op_status ?? "—"}</TableCell>
            <TableCell className="text-right tabular-nums">{fmt(d.battery_pct, "%")}</TableCell>
            <TableCell className="text-right tabular-nums">{fmt(d.motor_temp_c, " °C", 1)}</TableCell>
            <TableCell className="text-right tabular-nums">{fmt(d.signal_dbm, " dBm")}</TableCell>
            <TableCell className="text-right tabular-nums text-muted-foreground">{time(d.last_seen_at)}</TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

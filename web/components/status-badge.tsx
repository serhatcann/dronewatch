import type { DisplayStatus } from "@/lib/contracts";
import { statusLabel } from "@/lib/format";
import { cn } from "@/lib/utils";

const tone: Record<DisplayStatus, string> = {
  NOMINAL: "text-status-nominal",
  WARNING: "text-status-warning",
  OFFLINE: "text-status-offline",
};

/** A drone's display status: a colored dot and, always, its name. */
export function StatusBadge({ status }: { status: DisplayStatus }) {
  return (
    <span className={cn("inline-flex items-center gap-1.5 text-xs font-medium", tone[status])}>
      <span aria-hidden className="size-2 rounded-full bg-current" />
      {statusLabel[status]}
    </span>
  );
}

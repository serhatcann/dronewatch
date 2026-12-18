"use client";

import { cn } from "@/lib/utils";
import { type LiveStatus, useLiveStatus } from "@/lib/ws";

const view: Record<LiveStatus, { label: string; tone: string }> = {
  connecting: { label: "Connecting", tone: "text-status-offline" },
  live: { label: "Live", tone: "text-status-nominal" },
  reconnecting: { label: "Reconnecting", tone: "text-status-warning" },
};

/** The WebSocket's state, as text with a colored dot. */
export function ConnectionStatus() {
  const { label, tone } = view[useLiveStatus()];
  return (
    <p role="status" aria-label="Live connection" className={cn("flex items-center gap-1.5 text-xs font-medium", tone)}>
      <span aria-hidden className="size-2 rounded-full bg-current" />
      {label}
    </p>
  );
}

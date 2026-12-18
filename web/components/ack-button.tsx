"use client";

import { useState } from "react";

import { Button } from "@/components/ui/button";

/**
 * One-click acknowledge. The button is disabled while the request is in flight, and a failure
 * is shown next to it with the button enabled again. On success the caller stores the returned
 * alert; the alert event that follows changes nothing, as its version is the same.
 */
export function AckButton<T>({ ack, onDone, label }: { ack: () => Promise<T>; onDone: (result: T) => void; label: string }) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function click() {
    setPending(true);
    setError(null);
    try {
      onDone(await ack());
    } catch (e) {
      setError(e instanceof Error ? e.message : "request failed");
    } finally {
      setPending(false);
    }
  }

  return (
    <span className="flex flex-col items-end gap-1">
      <Button size="xs" variant="outline" disabled={pending} aria-label={label} onClick={click}>
        {pending ? "Acknowledging…" : "Acknowledge"}
      </Button>
      {error && (
        <span role="alert" className="text-xs text-status-critical">
          Not acknowledged: {error}
        </span>
      )}
    </span>
  );
}

import { Suspense } from "react";

import { DroneInspector } from "@/components/drone-inspector";

// Drone Inspector. The page is a Server Component; the inspector is a client component that
// reads the live stores. The drone ID is known only at request time, so with Cache Components
// it is read inside Suspense, and the rest of the page is prerendered.
export default function DronePage({ params }: PageProps<"/drones/[id]">) {
  return (
    <main className="flex flex-1 flex-col gap-3 p-3">
      <Suspense fallback={<p className="text-sm text-muted-foreground">Loading…</p>}>
        <Inspector params={params} />
      </Suspense>
    </main>
  );
}

// Keyed by ID, so moving to another drone starts with fresh state.
async function Inspector({ params }: Pick<PageProps<"/drones/[id]">, "params">) {
  const { id } = await params;
  return <DroneInspector key={id} id={id} />;
}

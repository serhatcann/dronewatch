import { AlertFeed } from "@/components/alert-feed";
import { DroneList } from "@/components/drone-list";
import { FleetKpis } from "@/components/fleet-kpis";
import { LogView } from "@/components/log-view";

// Fleet Dashboard. The page is a Server Component; each panel is a client component that reads
// the live stores.
export default function FleetDashboard() {
  return (
    <main className="flex flex-1 flex-col gap-3 p-3">
      <h1 className="sr-only">Fleet Dashboard</h1>
      <FleetKpis />
      <div className="grid gap-3 xl:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
        <DroneList />
        <AlertFeed />
      </div>
      <LogView />
    </main>
  );
}

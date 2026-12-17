import { FleetLive } from "@/components/fleet-live";

// Fleet Dashboard. The page itself is a static Server Component; the live parts are client-side.
export default function Home() {
  return <FleetLive />;
}

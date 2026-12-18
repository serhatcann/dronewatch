import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  // A self-contained server bundle (server.js plus only the node_modules it needs),
  // so the runtime Docker image doesn't need pnpm or the full dependency tree.
  output: "standalone",
  cacheComponents: true,
};

export default nextConfig;

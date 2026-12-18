import type { Metadata } from "next";
import Link from "next/link";
import { Suspense } from "react";

import { AppNav } from "@/components/app-nav";
import { ConnectionStatus } from "@/components/connection-status";
import { LiveConnection } from "@/components/live-connection";

import "./globals.css";

export const metadata: Metadata = {
  title: "Dronewatch",
  description: "Live fleet monitoring: drone telemetry, kernel and agent logs, alerts and commands.",
};

export default function RootLayout({ children }: LayoutProps<"/">) {
  return (
    <html lang="en" className="dark h-full antialiased">
      <body className="flex min-h-full flex-col">
        <LiveConnection />
        <header className="flex h-12 shrink-0 items-center gap-6 border-b px-4">
          <Link href="/" className="font-mono text-sm font-semibold tracking-tight">
            dronewatch
          </Link>
          {/* The path is request data on the Inspector's dynamic route, so the nav streams in. */}
          <Suspense>
            <AppNav />
          </Suspense>
          <div className="ml-auto">
            <ConnectionStatus />
          </div>
        </header>
        {children}
      </body>
    </html>
  );
}

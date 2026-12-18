"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { cn } from "@/lib/utils";

/** Navigation between the views. The Inspector has no link of its own: a drone opens it. */
export function AppNav() {
  const path = usePathname();
  const inspecting = path.startsWith("/drones/");
  return (
    <nav aria-label="Views" className="flex items-center gap-1 text-sm">
      <Link
        href="/"
        aria-current={path === "/" ? "page" : undefined}
        className={cn(
          "rounded-md px-2 py-1 text-muted-foreground hover:text-foreground",
          path === "/" && "bg-muted text-foreground",
        )}
      >
        Fleet
      </Link>
      {inspecting && (
        <span aria-current="page" className="rounded-md bg-muted px-2 py-1 font-mono text-foreground">
          {decodeURIComponent(path.slice("/drones/".length))}
        </span>
      )}
    </nav>
  );
}

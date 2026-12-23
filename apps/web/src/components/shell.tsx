"use client";

import {
  Activity,
  BookOpen,
  CalendarClock,
  Cpu,
  Fingerprint,
  GitBranch,
  Layers,
  ListChecks,
  LogOut,
  MessageSquareText,
  Settings,
  Skull,
} from "lucide-react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { useSession } from "@/lib/session";
import { shortId } from "@/lib/format";
import { cx } from "./ui";

const NAV = [
  { href: "/", label: "Cluster", icon: Activity },
  { href: "/queues", label: "Queues", icon: Layers },
  { href: "/jobs", label: "Jobs", icon: ListChecks },
  { href: "/dlq", label: "Dead letters", icon: Skull },
  { href: "/cron", label: "Schedules", icon: CalendarClock },
  { href: "/workflows", label: "Workflows", icon: GitBranch },
  { href: "/workers", label: "Workers", icon: Cpu },
  { href: "/failures", label: "Failure groups", icon: Fingerprint },
  { href: "/copilot", label: "Copilot", icon: MessageSquareText },
  { href: "/knowledge", label: "Knowledge", icon: BookOpen },
  { href: "/settings", label: "Settings", icon: Settings },
];

function Logo() {
  return (
    <svg viewBox="0 0 24 24" className="size-6" aria-hidden>
      <circle cx="12" cy="12" r="10" fill="none" stroke="#338ced" strokeWidth="2" />
      <path d="M12 6v6l4 2.5" fill="none" stroke="#e8ebf1" strokeWidth="2" strokeLinecap="round" />
    </svg>
  );
}

export function Shell({ children }: { children: React.ReactNode }) {
  const path = usePathname();
  const { claims, logout } = useSession();
  const active = (href: string) => (href === "/" ? path === "/" : path === href || path.startsWith(`${href}/`));

  return (
    <div className="flex min-h-screen flex-col md:flex-row">
      <a href="#main" className="sr-only focus:not-sr-only focus:absolute focus:left-4 focus:top-4 focus:z-50">
        Skip to content
      </a>
      <aside className="border-b border-line bg-sunken md:sticky md:top-0 md:flex md:h-screen md:w-56 md:shrink-0 md:flex-col md:border-b-0 md:border-r">
        <div className="flex items-center gap-2.5 px-4 py-4">
          <Logo />
          <span className="text-[15px] font-semibold tracking-tight">Kairos</span>
        </div>
        <nav aria-label="Main" className="flex gap-1 overflow-x-auto px-2 pb-2 md:flex-1 md:flex-col md:overflow-visible">
          {NAV.map(({ href, label, icon: Icon }) => (
            <Link
              key={href}
              href={href}
              aria-current={active(href) ? "page" : undefined}
              className={cx(
                "flex shrink-0 items-center gap-2.5 rounded-md px-2.5 py-2 text-sm transition-colors",
                active(href) ? "bg-raised text-ink" : "text-ink-2 hover:bg-raised/60 hover:text-ink",
              )}
            >
              <Icon className={cx("size-4", active(href) ? "text-accent" : "text-ink-3")} />
              {label}
            </Link>
          ))}
        </nav>
        <div className="hidden border-t border-line p-3 md:block">
          <div className="mb-2 px-1">
            <p className="text-xs text-ink-3">Tenant</p>
            <p className="font-mono text-xs text-ink-2" title={claims?.tid}>
              {shortId(claims?.tid, 12)}
            </p>
            <p className="mt-1 text-xs capitalize text-ink-2">{claims?.role}</p>
          </div>
          <button
            type="button"
            onClick={() => void logout()}
            className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-sm text-ink-2 hover:bg-raised hover:text-ink"
          >
            <LogOut className="size-4" /> Sign out
          </button>
        </div>
      </aside>
      <main id="main" className="min-w-0 flex-1 px-4 py-6 md:px-8 md:py-8">
        <div className="mx-auto max-w-[1400px]">{children}</div>
      </main>
    </div>
  );
}

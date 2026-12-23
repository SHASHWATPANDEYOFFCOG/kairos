"use client";

import { Loader2 } from "lucide-react";
import { useRouter } from "next/navigation";
import { Suspense, useEffect } from "react";
import { Shell } from "@/components/shell";
import { useSession } from "@/lib/session";

export default function ConsoleLayout({ children }: { children: React.ReactNode }) {
  const { status } = useSession();
  const router = useRouter();

  useEffect(() => {
    if (status === "anonymous") router.replace("/login");
  }, [status, router]);

  // The page always renders (its queries wait for a session), so prerendering
  // and instant navigation see the whole tree; the overlay hides it until the
  // refresh cookie has been exchanged for an access token.
  const loader = (
    <div className="fixed inset-0 z-50 grid place-items-center bg-canvas" role="status">
      <Loader2 className="size-5 animate-spin text-ink-3" aria-label="Restoring session" />
    </div>
  );
  return (
    <Suspense fallback={loader}>
      <Shell>{children}</Shell>
      {status !== "authenticated" && loader}
    </Suspense>
  );
}

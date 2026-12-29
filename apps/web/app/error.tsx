"use client";

import Link from "next/link";
import { useEffect } from "react";
import { PublicPage } from "@/components/PublicPage";

export default function ErrorPage({
  error,
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  useEffect(() => {
    console.error(error);
  }, [error]);

  return (
    <PublicPage
      kicker="Error"
      title="Something broke"
      intro="An unexpected error hit this page. Your VPS and apps keep running — only this view failed."
    >
      <div className="actions-row">
        <button type="button" className="btn btn-primary" onClick={reset}>
          Try again
        </button>
        <Link href="/" className="btn btn-ghost">Back home</Link>
        <Link href="/status" className="btn btn-ghost">Check status</Link>
      </div>
    </PublicPage>
  );
}

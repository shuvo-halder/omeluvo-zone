import type { Metadata } from "next";
import Link from "next/link";
import { PublicPage } from "@/components/PublicPage";

export const metadata: Metadata = {
  title: "Page not found",
  description: "This page does not exist in the zone.",
};

export default function NotFound() {
  return (
    <PublicPage
      kicker="404"
      title="Lost in the zone"
      intro="This page does not exist — it may have moved, or the link is wrong."
    >
      <div className="actions-row">
        <Link href="/" className="btn btn-primary">Back home</Link>
        <Link href="/dashboard" className="btn btn-ghost">Open panel</Link>
        <Link href="/docs" className="btn btn-ghost">Read the docs</Link>
      </div>
    </PublicPage>
  );
}

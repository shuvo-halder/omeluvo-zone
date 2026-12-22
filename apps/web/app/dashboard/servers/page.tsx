import { redirect } from "next/navigation";

// Real HTTP redirect instead of a prerendered shell.
export const dynamic = "force-dynamic";

/** Phase 2: servers are now called apps. */
export default function ServersRedirectPage() {
  redirect("/dashboard/apps");
}

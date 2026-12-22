import { redirect } from "next/navigation";

// Real HTTP redirect instead of a prerendered shell.
export const dynamic = "force-dynamic";

/** Phase 2: nodes are now called VPS. */
export default function NodesRedirectPage() {
  redirect("/dashboard/vps");
}

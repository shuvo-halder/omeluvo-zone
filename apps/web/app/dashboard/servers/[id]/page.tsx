import { redirect } from "next/navigation";

// Real HTTP redirect instead of a prerendered shell.
export const dynamic = "force-dynamic";

/** Phase 2: a server detail page is now an app detail page (same id). */
export default async function ServerDetailRedirectPage({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = await params;
  redirect(`/dashboard/apps/${id}`);
}

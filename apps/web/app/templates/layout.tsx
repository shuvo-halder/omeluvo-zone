import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Templates",
  description: "One-click app templates for your VPS: WordPress, Ghost, n8n, Nextcloud, Uptime Kuma, Node.js, static sites and databases.",
  openGraph: { title: "Templates · Omeluvo Zone", description: "One-click app templates for your VPS: WordPress, Ghost, n8n, Nextcloud, Uptime Kuma, Node.js, static sites and databases." },
};

export default function Layout({ children }: { children: ReactNode }) {
  return <>{children}</>;
}

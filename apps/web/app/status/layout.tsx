import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Status",
  description: "Live health of the Omeluvo Zone panel, database and agent channel, with 90-day uptime history.",
  openGraph: { title: "Status · Omeluvo Zone", description: "Live health of the Omeluvo Zone panel, database and agent channel, with 90-day uptime history." },
};

export default function Layout({ children }: { children: ReactNode }) {
  return <>{children}</>;
}

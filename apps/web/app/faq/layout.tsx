import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "FAQ",
  description: "Answers about Omeluvo Zone: bring your own VPS, supported operating systems, isolation, team roles, backups and payments.",
  openGraph: { title: "FAQ · Omeluvo Zone", description: "Answers about Omeluvo Zone: bring your own VPS, supported operating systems, isolation, team roles, backups and payments." },
};

export default function Layout({ children }: { children: ReactNode }) {
  return <>{children}</>;
}

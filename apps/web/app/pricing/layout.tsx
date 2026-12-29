import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Pricing",
  description: "Free for 1 VPS. Paid plans in BDT (bKash/Nagad) or USD (card) add more VPS, apps, team seats and backups.",
  openGraph: { title: "Pricing · Omeluvo Zone", description: "Free for 1 VPS. Paid plans in BDT (bKash/Nagad) or USD (card) add more VPS, apps, team seats and backups." },
};

export default function Layout({ children }: { children: ReactNode }) {
  return <>{children}</>;
}

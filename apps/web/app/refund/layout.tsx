import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Refund Policy",
  description: "Fair refund rules for Omeluvo Zone paid plans, in plain language.",
  openGraph: { title: "Refund Policy · Omeluvo Zone", description: "Fair refund rules for Omeluvo Zone paid plans, in plain language." },
};

export default function Layout({ children }: { children: ReactNode }) {
  return <>{children}</>;
}

import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Terms of Service",
  description: "The rules for using Omeluvo Zone, the panel for the VPS you already own.",
  openGraph: { title: "Terms of Service · Omeluvo Zone", description: "The rules for using Omeluvo Zone, the panel for the VPS you already own." },
};

export default function Layout({ children }: { children: ReactNode }) {
  return <>{children}</>;
}

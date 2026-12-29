import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Privacy Policy",
  description: "What Omeluvo Zone collects, why, and what we never do with it.",
  openGraph: { title: "Privacy Policy · Omeluvo Zone", description: "What Omeluvo Zone collects, why, and what we never do with it." },
};

export default function Layout({ children }: { children: ReactNode }) {
  return <>{children}</>;
}

import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Docs",
  description: "Step-by-step guides in English and Bangla: connect a VPS, deploy an app, domain + HTTPS, backups, console, billing and API keys.",
  openGraph: { title: "Docs · Omeluvo Zone", description: "Step-by-step guides in English and Bangla: connect a VPS, deploy an app, domain + HTTPS, backups, console, billing and API keys." },
};

export default function Layout({ children }: { children: ReactNode }) {
  return <>{children}</>;
}

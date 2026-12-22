import type { Metadata } from "next";
import type { ReactNode } from "react";
import "./globals.css";
import "@xterm/xterm/css/xterm.css";

export const metadata: Metadata = {
  title: {
    default: "Omeluvo Zone",
    template: "%s · Omeluvo Zone",
  },
  description:
    "Omeluvo Zone — connect your own VPS and run apps, websites and databases from one panel. One-click apps, automatic HTTPS, backups, bKash/Nagad payments.",
  metadataBase: new URL("https://zone.omeluvo.online"),
  openGraph: {
    title: "Omeluvo Zone — your VPS, your zone",
    description:
      "One-click apps, domains with auto-SSL, backups and alerts on the VPS you already own.",
    type: "website",
    siteName: "Omeluvo Zone",
  },
  twitter: { card: "summary" },
};

export default function RootLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="en">
      <body>{children}</body>
    </html>
  );
}

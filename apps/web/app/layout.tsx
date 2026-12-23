import type { Metadata } from "next";
import type { ReactNode } from "react";
import "./globals.css";
import { LanguageProvider } from "@/lib/i18n";
import PixelCursor from "@/components/PixelCursor";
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
      <head>
        <link rel="preconnect" href="https://fonts.googleapis.com" />
        <link rel="preconnect" href="https://fonts.gstatic.com" crossOrigin="anonymous" />
        <link href="https://fonts.googleapis.com/css2?family=Inter:wght@400;500;600;700;800&family=JetBrains+Mono:wght@400;500;700;800&family=Silkscreen:wght@400;700&family=Noto+Sans+Bengali:wght@400;500;600;700&display=swap" rel="stylesheet" />
      </head>
      <body><LanguageProvider><PixelCursor />{children}</LanguageProvider></body>
    </html>
  );
}

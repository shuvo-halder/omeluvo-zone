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
    "Omeluvo Zone panel — connect your own VPS and run apps, websites and databases from one place.",
};

export default function RootLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="en">
      <body>{children}</body>
    </html>
  );
}

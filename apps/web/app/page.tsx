import type { Metadata } from "next";
import "./_landing/landing.css";
import { OriginalLanding } from "./_landing/original";

export const metadata: Metadata = {
  title: "Omeluvo Zone — All your servers. One zone.",
  description:
    "Connect your own VPS and run WordPress, n8n, Nextcloud, websites and databases from one panel — one-click apps, automatic HTTPS, backups and monitoring. Free for 1 VPS.",
  openGraph: {
    title: "Omeluvo Zone — All your servers. One zone.",
    description:
      "BYOS VPS management panel + one-click app store. Bangla support, bKash/Nagad and card payments.",
    type: "website",
  },
};

export default function Home() {
  return <OriginalLanding />;
}

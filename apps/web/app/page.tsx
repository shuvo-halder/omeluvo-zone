import Link from "next/link";
import { BrandMark } from "@/components/PanelShell";

/**
 * Panel root stub. The public marketing landing lives on the main
 * site; this app is only the authenticated panel, so "/" just routes
 * people to login / dashboard.
 */
export default function HomePage() {
  return (
    <main className="stub-page">
      <BrandMark />
      <h1>
        Your server. <span className="brand-accent">Your zone.</span>
      </h1>
      <p className="tagline">
        Omeluvo Zone is a bring-your-own-server game panel: connect your VPS
        or dedicated machine, then manage your game servers from one dark,
        fast dashboard.
      </p>
      <div className="actions-row">
        <Link href="/login" className="btn btn-primary">
          Log in to the panel
        </Link>
        <Link href="/register" className="btn btn-ghost">
          Create a free account
        </Link>
        <Link href="/dashboard" className="btn btn-ghost">
          Go to dashboard
        </Link>
      </div>
      <p className="small muted mono">
        Looking for the marketing site? It lives separately — this is the panel.
      </p>
    </main>
  );
}

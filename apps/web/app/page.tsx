import type { Metadata } from "next";
import Link from "next/link";
import { BrandMark } from "@/components/PanelShell";

export const metadata: Metadata = {
  title: "Omeluvo Zone — manage your own VPS from one panel",
  description:
    "Connect your own VPS and run WordPress, n8n, Nextcloud, websites and databases with one-click apps, automatic HTTPS, backups and monitoring. Free for 1 VPS. bKash/Nagad and card payments.",
  openGraph: {
    title: "Omeluvo Zone — your VPS, your zone",
    description:
      "One-click apps, domains with auto-SSL, backups and alerts on the VPS you already own. No SSH needed.",
    type: "website",
  },
};

const FEATURES = [
  { title: "One-click apps", body: "WordPress, n8n, Nextcloud, Ghost, Uptime Kuma, static sites and Node.js — installed as Docker stacks with generated passwords, no SSH." },
  { title: "Domains + automatic HTTPS", body: "Point an A record at your VPS, attach the domain in the panel, and Caddy issues the Let's Encrypt certificate for you." },
  { title: "Databases included", body: "MySQL, PostgreSQL and Redis with private-by-default ports and a connection string shown once." },
  { title: "Files, terminal, logs", body: "Browse and edit app files, open a web terminal into any container, and stream live logs from the browser." },
  { title: "Backups that restore", body: "Scheduled volume + database backups to your VPS or your own S3 bucket, with one-click restore and plan-based retention." },
  { title: "Monitoring + alerts", body: "CPU, RAM and disk charts per VPS and app, with Telegram and email alerts when a server goes offline or fills up." },
];

const CATALOG = ["WordPress", "n8n", "Nextcloud", "Ghost", "Uptime Kuma", "Static website", "Node.js", "MySQL", "PostgreSQL", "Redis", "Custom Docker image"];

const PLANS = [
  { name: "Free", price: "৳0", usd: "$0", detail: "1 VPS · 3 apps · 3 backups" },
  { name: "Pro", price: "৳599/mo", usd: "$4.99/mo", detail: "3 VPS · 15 apps · 10 backups" },
  { name: "Team", price: "৳1,499/mo", usd: "$12.99/mo", detail: "10 VPS · 50 apps · 30 backups" },
];

const FAQ = [
  { q: "Do you sell VPS hosting?", a: "No — Omeluvo Zone is bring-your-own-server. You rent a VPS anywhere (Hetzner, Contabo, DigitalOcean, a local provider), run one install command, and manage it from our panel. We never hold your root password." },
  { q: "What do I need to get started?", a: "A VPS with Ubuntu 22.04/24.04 or Debian 12 and root SSH access for the one-time install command. The installer sets up Docker and the agent for you." },
  { q: "How do payments work?", a: "Bangladesh customers pay with bKash or Nagad in BDT; global customers pay by card in USD. The free plan needs no payment method." },
  { q: "What happens if I stop paying?", a: "You get a 7-day grace period, then the account drops to Free limits. Your apps and data are never deleted — you just cannot create new ones beyond the free limits." },
  { q: "Is support available in Bangla?", a: "Yes. Bangla support and bKash payment are exactly why Omeluvo Zone exists — global panels do not offer either." },
];

export default function HomePage() {
  return (
    <main className="landing">
      <header className="landing-nav">
        <BrandMark />
        <nav className="landing-nav-links">
          <a href="#features">Features</a>
          <a href="#apps">Apps</a>
          <a href="#pricing">Pricing</a>
          <a href="#faq">FAQ</a>
          <Link href="/login" className="btn btn-ghost btn-sm">Log in</Link>
          <Link href="/register" className="btn btn-primary btn-sm">Start free</Link>
        </nav>
      </header>

      <section className="landing-hero">
        <h1>Your VPS. <span className="brand-accent">Your zone.</span></h1>
        <p className="tagline">
          Connect the VPS you already own and run websites, apps and
          databases from one panel — one-click installs, automatic HTTPS,
          backups and alerts, without touching SSH again.
        </p>
        <div className="actions-row">
          <Link href="/register" className="btn btn-primary">Create a free account</Link>
          <Link href="/login" className="btn btn-ghost">Log in to the panel</Link>
        </div>
        <p className="small muted mono">Free for 1 VPS · bKash / Nagad / card · Bangla support</p>
        <pre className="landing-install mono">curl -sSL https://zone.omeluvo.online/install-agent.sh | sudo bash -s -- --token &lt;your-join-token&gt;</pre>
      </section>

      <section id="features" className="landing-section">
        <h2>Everything your VPS needs</h2>
        <div className="landing-grid">
          {FEATURES.map((f) => (
            <article className="card" key={f.title}>
              <h3>{f.title}</h3>
              <p className="muted">{f.body}</p>
            </article>
          ))}
        </div>
      </section>

      <section id="apps" className="landing-section">
        <h2>One-click app catalog</h2>
        <p className="muted">Each app installs as an isolated Docker stack on your VPS with its own network, volumes and resource limits.</p>
        <ul className="landing-catalog">
          {CATALOG.map((name) => (<li className="badge" key={name}>{name}</li>))}
        </ul>
      </section>

      <section id="pricing" className="landing-section">
        <h2>Pricing</h2>
        <div className="landing-grid">
          {PLANS.map((plan) => (
            <article className="card" key={plan.name}>
              <h3>{plan.name}</h3>
              <p className="landing-price">{plan.price}</p>
              <p className="muted small">or {plan.usd} by card</p>
              <p>{plan.detail}</p>
            </article>
          ))}
        </div>
        <p className="small muted">Draft launch pricing — final prices are confirmed before paid plans open. Limits count VPS and apps, never your hardware.</p>
      </section>

      <section id="faq" className="landing-section">
        <h2>Frequently asked questions</h2>
        {FAQ.map((item) => (
          <details className="card landing-faq" key={item.q}>
            <summary>{item.q}</summary>
            <p className="muted">{item.a}</p>
          </details>
        ))}
      </section>

      <footer className="landing-footer muted small">
        <p>Omeluvo Zone — bring-your-own-server VPS panel. Your servers stay yours; we just make them easy to run.</p>
        <p><Link href="/register">Start free</Link> · <Link href="/login">Log in</Link></p>
      </footer>
    </main>
  );
}

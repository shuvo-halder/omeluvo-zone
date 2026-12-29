import Link from "next/link";
import type { ReactNode } from "react";
import { AuthArt } from "./AuthArt";

export function SiteNav() {
  return (
    <div className="site-nav-shell">
      <nav className="site-nav" aria-label="Main">
        <Link href="/" className="site-brand">
          <span className="site-mark" aria-hidden="true">Z</span>
          <span>Omeluvo Zone<small>ZONE.OMELUVO.ONLINE</small></span>
        </Link>
        <div className="site-nav-links">
          <Link href="/#panel">Panel</Link>
          <Link href="/#features">Features</Link>
          <Link href="/#security">Security</Link>
          <Link href="/templates">Templates</Link>
          <Link href="/pricing">Pricing</Link>
          <Link href="/faq">FAQ</Link>
          <Link href="/docs">Docs</Link>
        </div>
        <Link href="/login" className="site-login">Log in</Link>
        <Link href="/register" className="site-cta">Get started free</Link>
        <details className="site-burger">
          <summary aria-label="Open menu">☰</summary>
          <div className="site-mobile-menu">
            <Link href="/#panel">Panel</Link><Link href="/#features">Features</Link>
            <Link href="/#security">Security</Link><Link href="/templates">Templates</Link>
            <Link href="/pricing">Pricing</Link><Link href="/faq">FAQ</Link><Link href="/docs">Docs</Link>
            <Link href="/login">Log in</Link><Link href="/register">Get started free</Link>
          </div>
        </details>
      </nav>
    </div>
  );
}

export function SiteFooter() {
  return (
    <footer className="site-footer">
      <div className="site-foot-grid">
        <div>
          <Link href="/" className="site-brand">
            <span className="site-mark" aria-hidden="true">Z</span>
            <span>Omeluvo Zone<small>ZONE.OMELUVO.ONLINE</small></span>
          </Link>
          <p>All your VPS, apps, websites and databases — one zone, one login, zero terminal gymnastics.</p>
        </div>
        <div><h4>Panel</h4><Link href="/#panel">Live console</Link><Link href="/#panel">Performance</Link><Link href="/#panel">File manager</Link><Link href="/templates">Templates</Link></div>
        <div><h4>Product</h4><Link href="/#features">Features</Link><Link href="/#security">Security</Link><Link href="/pricing">Pricing</Link><Link href="/faq">FAQ</Link><Link href="/docs">Docs</Link></div>
        <div><h4>Zone</h4><Link href="/status">Status</Link><Link href="/terms">Terms</Link><Link href="/privacy">Privacy</Link><Link href="/refund">Refunds</Link><Link href="/login">Log in</Link></div>
      </div>
      <div className="site-foot-bottom">
        <span>© {new Date().getFullYear()} Omeluvo Zone. Built for zone.omeluvo.online.</span>
        <span className="site-mono">● panel live</span>
      </div>
    </footer>
  );
}

/** Shared shell for public pages (FAQ, Pricing) — homepage pixel identity. */
export function PublicPage({
  kicker,
  title,
  intro,
  children,
}: {
  kicker: string;
  title: string;
  intro?: string;
  children: ReactNode;
}) {
  return (
    <main className="public-page">
      <SiteNav />
      <section className="public-hero">
        <span className="public-kicker">{kicker}</span>
        <h1>{title}</h1>
        {intro ? <p>{intro}</p> : null}
        <AuthArt />
      </section>
      <section className="public-body">{children}</section>
      <SiteFooter />
    </main>
  );
}

export function AuthNav() { return <SiteNav />; }

export function AuthFooter() { return <SiteFooter />; }

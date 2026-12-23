"use client";

/**
 * Sidebar + topbar shell shared by the customer panel (/dashboard/*)
 * and the admin panel (/admin/*). Also owns the auth guard:
 * unauthenticated visitors are redirected to /login, and when
 * `requireAdmin` is set, non-admins get a forbidden message instead
 * of the page content.
 */

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { useEffect, type ReactNode } from "react";
import { useAuth } from "@/lib/auth-context";
import { LanguageToggle, useT } from "@/lib/i18n";

export interface NavItem {
  href: string;
  label: string;
  /** Match this item only on an exact path (for index pages). */
  exact?: boolean;
}

export interface NavSection {
  heading?: string;
  items: NavItem[];
}

interface PanelShellProps {
  sections: NavSection[];
  requireAdmin?: boolean;
  children: ReactNode;
}

export function BrandMark() {
  return (
    <Link href="/dashboard" className="brand" aria-label="Omeluvo Zone home">
      <span className="brand-mark" aria-hidden="true">
        OZ
      </span>
      <span className="brand-name">
        Omeluvo<span className="brand-accent"> Zone</span>
      </span>
    </Link>
  );
}

export default function PanelShell({
  sections,
  requireAdmin = false,
  children,
}: PanelShellProps) {
  const { status, user, plan, signOut } = useAuth();
  const { t } = useT();
  const router = useRouter();
  const pathname = usePathname();

  useEffect(() => {
    if (status === "unauthenticated") {
      router.replace("/login");
    }
  }, [status, router]);

  if (status === "loading") {
    return (
      <div className="shell-loading" role="status">
        <span className="spinner" aria-hidden="true" />
        {t("shell.loading")}
      </div>
    );
  }

  if (status === "unauthenticated" || !user) {
    // Redirect is in flight (effect above); render nothing meanwhile.
    return (
      <div className="shell-loading" role="status">
        <span className="spinner" aria-hidden="true" />
        {t("shell.redirecting")}
      </div>
    );
  }

  const isAdmin = user.role === "admin";

  function handleLogout(): void {
    signOut();
    router.replace("/login");
  }

  function isActive(item: NavItem): boolean {
    if (item.exact) return pathname === item.href;
    return pathname === item.href || pathname.startsWith(`${item.href}/`);
  }

  return (
    <div className="shell">
      <aside className="sidebar">
        <BrandMark />
        <nav className="sidebar-nav" aria-label="Panel">
          {sections.map((section, sectionIndex) => (
            <div className="nav-section" key={section.heading ?? sectionIndex}>
              {section.heading ? (
                <p className="nav-heading">{section.heading}</p>
              ) : null}
              {section.items.map((item) => (
                <Link
                  key={item.href}
                  href={item.href}
                  className={`nav-link${isActive(item) ? " nav-link-active" : ""}`}
                  aria-current={isActive(item) ? "page" : undefined}
                >
                  {item.label}
                </Link>
              ))}
            </div>
          ))}
        </nav>
        <p className="sidebar-foot mono">zone.omeluvo.online</p>
      </aside>

      <div className="shell-main">
        <header className="topbar">
          <div className="topbar-user">
            <span className="topbar-email">{user.email}</span>
            {plan ? (
              <span className="badge badge-plan">{t("shell.plan", { name: plan.name })}</span>
            ) : null}
            {isAdmin ? <span className="badge badge-admin">admin</span> : null}
          </div>
          <div className="topbar-actions">
            <LanguageToggle />
            <button type="button" className="btn btn-ghost btn-sm" onClick={handleLogout}>
              {t("shell.logout")}
            </button>
          </div>
        </header>

        <main className="content">
          {requireAdmin && !isAdmin ? (
            <section className="card empty-state">
              <h1>{t("shell.adminRequired")}</h1>
              <p>{t("shell.adminRequiredBody", { email: user.email })}</p>
              <Link href="/dashboard" className="btn btn-primary">
                {t("shell.backToDashboard")}
              </Link>
            </section>
          ) : (
            children
          )}
        </main>
      </div>
    </div>
  );
}

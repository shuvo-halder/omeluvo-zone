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
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useAuth } from "@/lib/auth-context";
import { LanguageToggle, useT } from "@/lib/i18n";
import { PanelUIProvider } from "@/components/ui";
import {
  announcements, apps, formatDateTime, listAlerts, vps,
  type AlertItem, type Announcement,
} from "@/lib/api";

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
  variant?: "customer" | "admin";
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

export default function PanelShell(props: PanelShellProps) {
  return (
    <PanelUIProvider>
      <PanelShellInner {...props} />
    </PanelUIProvider>
  );
}

function PanelShellInner({
  sections,
  requireAdmin = false,
  variant,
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
    <div className={`shell${(variant ?? (requireAdmin ? "admin" : "customer")) === "customer" ? " shell-customer" : ""}`}>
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
        <div className="sidebar-foot mono">
          <span className="sidebar-ascii" aria-hidden="true">{"┌─[ zone ]─┐\n│ ● online │\n└──────────┘"}</span>
          zone.omeluvo.online
        </div>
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
            <CommandPalette sections={sections} />
            <NotificationBell />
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

/* ------------------------------------------------------------------ */
/* Command palette (Ctrl+K): jump to pages, apps and VPS               */
/* ------------------------------------------------------------------ */

interface PaletteItem {
  label: string;
  hint: string;
  href: string;
}

function CommandPalette({ sections }: { sections: NavSection[] }) {
  const { t } = useT();
  const router = useRouter();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [remote, setRemote] = useState<PaletteItem[]>([]);
  const inputRef = useRef<HTMLInputElement>(null);

  const pages = useMemo<PaletteItem[]>(
    () =>
      sections.flatMap((section) =>
        section.items.map((item) => ({ label: item.label, hint: item.href, href: item.href })),
      ),
    [sections],
  );

  const loadRemote = useCallback(async () => {
    const items: PaletteItem[] = [];
    try {
      const [appRes, vpsRes] = await Promise.allSettled([apps(), vps()]);
      if (appRes.status === "fulfilled") {
        for (const app of appRes.value.apps) {
          items.push({
            label: app.name,
            hint: `${app.template_slug ?? "app"} · ${app.status}`,
            href: `/dashboard/apps/${app.id}`,
          });
        }
      }
      if (vpsRes.status === "fulfilled") {
        for (const node of vpsRes.value.vps) {
          items.push({ label: node.name, hint: `VPS · ${node.status}`, href: "/dashboard/vps" });
        }
      }
    } catch {
      /* palette still works with pages only */
    }
    setRemote(items);
  }, []);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setOpen((prev) => !prev);
      }
      if (e.key === "Escape") setOpen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  useEffect(() => {
    if (open) {
      setQuery("");
      void loadRemote();
      window.setTimeout(() => inputRef.current?.focus(), 30);
    }
  }, [open, loadRemote]);

  const results = [...pages, ...remote]
    .filter((item) =>
      `${item.label} ${item.hint}`.toLowerCase().includes(query.trim().toLowerCase()),
    )
    .slice(0, 12);

  return (
    <>
      <button
        type="button"
        className="btn btn-ghost btn-sm palette-trigger"
        onClick={() => setOpen(true)}
        aria-label={t("ui.searchHint")}
      >
        <span aria-hidden="true">⌕</span>
        <span className="palette-trigger-text">{t("ui.search")}</span>
        <kbd>Ctrl K</kbd>
      </button>
      {open ? (
        <div className="modal-backdrop palette-backdrop" role="presentation" onClick={() => setOpen(false)}>
          <div
            className="palette-card"
            role="dialog"
            aria-modal="true"
            aria-label={t("ui.searchHint")}
            onClick={(e) => e.stopPropagation()}
          >
            <input
              ref={inputRef}
              className="input palette-input"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t("ui.searchHint")}
              onKeyDown={(e) => {
                if (e.key === "Enter" && results[0]) {
                  setOpen(false);
                  router.push(results[0].href);
                }
              }}
            />
            <div className="palette-results">
              {results.length === 0 ? (
                <p className="muted palette-empty">{t("apps.noMatch")}</p>
              ) : (
                results.map((item) => (
                  <button
                    key={`${item.href}-${item.label}`}
                    type="button"
                    className="palette-item"
                    onClick={() => {
                      setOpen(false);
                      router.push(item.href);
                    }}
                  >
                    <span>{item.label}</span>
                    <span className="small muted mono">{item.hint}</span>
                  </button>
                ))
              )}
            </div>
          </div>
        </div>
      ) : null}
    </>
  );
}

/* ------------------------------------------------------------------ */
/* Notification bell: announcements + recent alerts                    */
/* ------------------------------------------------------------------ */

function NotificationBell() {
  const { t } = useT();
  const [open, setOpen] = useState(false);
  const [notes, setNotes] = useState<Announcement[]>([]);
  const [alertItems, setAlertItems] = useState<AlertItem[]>([]);
  const wrapRef = useRef<HTMLDivElement>(null);

  const load = useCallback(async () => {
    const [ann, al] = await Promise.allSettled([announcements(), listAlerts()]);
    if (ann.status === "fulfilled") setNotes(ann.value.announcements);
    if (al.status === "fulfilled") setAlertItems(al.value.alerts.slice(0, 10));
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (!open) return;
    const onClick = (e: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", onClick);
    return () => document.removeEventListener("mousedown", onClick);
  }, [open]);

  const count = notes.length + alertItems.length;

  return (
    <div className="bell-wrap" ref={wrapRef}>
      <button
        type="button"
        className="btn btn-ghost btn-sm bell-btn"
        aria-label={t("ui.notifications")}
        aria-expanded={open}
        onClick={() => {
          setOpen((prev) => !prev);
          void load();
        }}
      >
        <span aria-hidden="true">🔔</span>
        {count > 0 ? <span className="bell-count">{count > 9 ? "9+" : count}</span> : null}
      </button>
      {open ? (
        <div className="bell-dropdown" role="menu" aria-label={t("ui.notifications")}>
          <h3>{t("ui.notifications")}</h3>
          {count === 0 ? (
            <p className="muted small">{t("ui.noNotifications")}</p>
          ) : (
            <>
              {notes.map((a) => (
                <div className="bell-item" key={a.id}>
                  <strong>{a.title}</strong>
                  {a.body ? <p className="small muted">{a.body}</p> : null}
                  <p className="small muted mono">{formatDateTime(a.created_at)}</p>
                </div>
              ))}
              {alertItems.map((a) => (
                <div className="bell-item" key={a.id}>
                  <strong>{a.kind}</strong>
                  <p className="small muted">{a.message}</p>
                  <p className="small muted mono">{formatDateTime(a.created_at)}</p>
                </div>
              ))}
            </>
          )}
        </div>
      ) : null}
    </div>
  );
}

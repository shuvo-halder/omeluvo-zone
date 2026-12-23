"use client";

import type { ReactNode } from "react";
import PanelShell, { type NavSection } from "@/components/PanelShell";
import { useEffect, useState } from "react";
import { AuthProvider, useAuth } from "@/lib/auth-context";
import { announcements, type Announcement } from "@/lib/api";
import { useT } from "@/lib/i18n";

function DashboardShell({ children }: { children: ReactNode }) {
  const { user } = useAuth();
  const { t } = useT();

  const sections: NavSection[] = [
    {
      items: [
        { href: "/dashboard", label: t("nav.dashboard"), exact: true },
        { href: "/dashboard/vps", label: t("nav.myVps") },
        { href: "/dashboard/apps", label: t("nav.apps") },
        { href: "/dashboard/billing", label: t("nav.billing") },
        { href: "/dashboard/support", label: t("nav.support") },
        { href: "/dashboard/settings", label: t("nav.settings") },
        { href: "/docs", label: t("nav.docs") },
      ],
    },
  ];

  if (user?.role === "admin") {
    sections.push({
      heading: t("nav.admin"),
      items: [{ href: "/admin", label: t("nav.adminPanel") }],
    });
  }

  const [banner, setBanner] = useState("");
  const [notes, setNotes] = useState<Announcement[]>([]);
  useEffect(() => {
    announcements()
      .then((r) => { setBanner(r.banner); setNotes(r.announcements); })
      .catch(() => undefined);
  }, []);
  const suspended = user?.suspended;
  return (
    <PanelShell sections={sections}>
      {suspended ? (
        <div className="alert alert-error" role="alert">
          {t("shell.suspended")}{user?.suspension_reason ? `: ${user.suspension_reason}` : ""}.{" "}
          {t("shell.suspendedBody")}
        </div>
      ) : null}
      {banner ? <div className="alert alert-info" role="status">{banner}</div> : null}
      {notes.map((a) => (
        <div key={a.id} className="alert alert-info" role="status">
          <strong>{a.title}</strong>{a.body ? ` — ${a.body}` : ""}
        </div>
      ))}
      {children}
    </PanelShell>
  );
}

export default function DashboardLayout({ children }: { children: ReactNode }) {
  return (
    <AuthProvider>
      <DashboardShell>{children}</DashboardShell>
    </AuthProvider>
  );
}

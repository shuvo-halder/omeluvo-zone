"use client";

import type { ReactNode } from "react";
import PanelShell, { type NavSection } from "@/components/PanelShell";
import { useEffect, useState } from "react";
import { AuthProvider, useAuth } from "@/lib/auth-context";
import { announcements, type Announcement } from "@/lib/api";

function DashboardShell({ children }: { children: ReactNode }) {
  const { user } = useAuth();

  const sections: NavSection[] = [
    {
      items: [
        { href: "/dashboard", label: "Dashboard", exact: true },
        { href: "/dashboard/vps", label: "My VPS" },
        { href: "/dashboard/apps", label: "Apps" },
        { href: "/dashboard/billing", label: "Billing" },
        { href: "/dashboard/support", label: "Support" },
        { href: "/dashboard/settings", label: "Settings" },
      ],
    },
  ];

  if (user?.role === "admin") {
    sections.push({
      heading: "Admin",
      items: [{ href: "/admin", label: "Admin Panel" }],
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
          Your account is suspended{user?.suspension_reason ? `: ${user.suspension_reason}` : ""}.
          Existing apps keep running; creating new VPS/apps is disabled.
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

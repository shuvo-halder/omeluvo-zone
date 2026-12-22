"use client";

import type { ReactNode } from "react";
import PanelShell, { type NavSection } from "@/components/PanelShell";
import { AuthProvider } from "@/lib/auth-context";

const SECTIONS: NavSection[] = [
  {
    heading: "Admin",
    items: [
      { href: "/admin", label: "Overview", exact: true },
      { href: "/admin/users", label: "Users" },
      { href: "/admin/nodes", label: "VPS" },
      { href: "/admin/templates", label: "Catalog" },
      { href: "/admin/plans", label: "Plans" },
      { href: "/admin/payments", label: "Payments" },
      { href: "/admin/tickets", label: "Tickets" },
      { href: "/admin/announcements", label: "Announcements" },
      { href: "/admin/audit", label: "Audit" },
      { href: "/admin/settings", label: "Settings" },
    ],
  },
  {
    heading: "Customer panel",
    items: [{ href: "/dashboard", label: "← Back to Dashboard" }],
  },
];

export default function AdminLayout({ children }: { children: ReactNode }) {
  return (
    <AuthProvider>
      <PanelShell sections={SECTIONS} requireAdmin>
        {children}
      </PanelShell>
    </AuthProvider>
  );
}

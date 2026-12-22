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
      { href: "/admin/nodes", label: "Nodes" },
      { href: "/admin/templates", label: "Templates" },
      { href: "/admin/plans", label: "Plans" },
      { href: "/admin/audit", label: "Audit" },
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

"use client";

import type { ReactNode } from "react";
import PanelShell, { type NavSection } from "@/components/PanelShell";
import { AuthProvider, useAuth } from "@/lib/auth-context";

function DashboardShell({ children }: { children: ReactNode }) {
  const { user } = useAuth();

  const sections: NavSection[] = [
    {
      items: [
        { href: "/dashboard", label: "Dashboard", exact: true },
        { href: "/dashboard/nodes", label: "My Nodes" },
        { href: "/dashboard/servers", label: "Servers" },
        { href: "/dashboard/billing", label: "Billing" },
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

  return <PanelShell sections={sections}>{children}</PanelShell>;
}

export default function DashboardLayout({ children }: { children: ReactNode }) {
  return (
    <AuthProvider>
      <DashboardShell>{children}</DashboardShell>
    </AuthProvider>
  );
}

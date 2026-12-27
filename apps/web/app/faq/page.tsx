"use client";
import { useState } from "react";
import { PublicPage } from "@/components/PublicPage";

const FAQS: [string, string][] = [
  ["What is Omeluvo Zone?", "Omeluvo Zone is a control panel for the VPS you already own. Connect your server with one command, then run WordPress, n8n, Nextcloud, websites and databases side by side — each app in its own isolated container, managed from one dark, fast dashboard."],
  ["Do you sell hosting?", "No — bring your own VPS from any provider. You keep full control of the server and pay your provider directly; Omeluvo Zone gives you the panel, agent, one-click apps, monitoring and backups. Free for 1 VPS, paid plans add more."],
  ["Which operating systems are supported?", "Ubuntu 20.04+, Debian 11/12/13, RHEL/Rocky/AlmaLinux/CentOS Stream 8/9/10 and Fedora. The agent installs Docker for you and connects outbound only — no inbound panel port, and your root password is never stored."],
  ["Is each app really isolated?", "Yes. Every app runs in its own container with separate CPU, memory and disk limits, its own network and its own files. Databases stay private by default — ports open only if you ask."],
  ["Can my team help manage a VPS?", "Yes. Invite teammates with viewer, member or admin roles, scoped per account. Billing stays owner-only, and every action lands in the audit log."],
  ["What about backups and payments?", "Snapshots run on a schedule or on demand, include database dumps, and restore in a couple of clicks. Pay with bKash/Nagad in BDT or card in USD — see the Pricing page for plans."],
];

export default function FaqPage() {
  const [open, setOpen] = useState(0);
  return (
    <PublicPage kicker="Questions" title="Before you enter the zone" intro="Everything people ask before connecting their first VPS.">
      <div className="public-faq">
        {FAQS.map(([q, a], i) => (
          <div key={q} className={"public-faq-item" + (open === i ? " open" : "")}>
            <button type="button" aria-expanded={open === i} onClick={() => setOpen(open === i ? -1 : i)}>
              <span>{q}</span><span aria-hidden="true">{open === i ? "−" : "+"}</span>
            </button>
            {open === i ? <p>{a}</p> : null}
          </div>
        ))}
      </div>
    </PublicPage>
  );
}

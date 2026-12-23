"use client";
import Link from "next/link";
import { useState } from "react";
import { PublicPage } from "@/components/PublicPage";

const TEMPLATES = [
  { name: "WordPress", cat: "web", ico: "W", desc: "WordPress + MySQL stack with generated passwords, domain and auto-HTTPS." },
  { name: "Ghost", cat: "web", ico: "G", desc: "Ghost publishing platform with MySQL, ready for your domain." },
  { name: "n8n", cat: "auto", ico: "N", desc: "Workflow automation with webhooks, schedules and 400+ integrations." },
  { name: "Uptime Kuma", cat: "auto", ico: "U", desc: "Uptime monitoring and status pages for everything you run." },
  { name: "Nextcloud", cat: "apps", ico: "C", desc: "Your own cloud files, calendar and contacts on your VPS." },
  { name: "Node.js App", cat: "apps", ico: "J", desc: "Deploy from a Git repo or Docker image with env vars and logs." },
  { name: "Static Website", cat: "web", ico: "S", desc: "NGINX-served site with HTTPS, custom domains and instant rollbacks." },
  { name: "PostgreSQL", cat: "data", ico: "P", desc: "Private-by-default PostgreSQL with dumps included in backups." },
];
const CAT: Record<string, string> = { web: "Website", auto: "Automation", apps: "Application", data: "Database" };
const COVER: Record<string, string> = {
  web: "  ▓▓        ☁\n ▓▓▓▓   ⚑\n▓▓▓▓▓▓ ▓▓▓\n░░▓▓░░░░░░\n▓▓░░▓▓▓░░▓",
  auto: " ┌─────────┐\n │ /start  │\n └─────────┘\n   ┌───────┐\n   │ ● ● ● │",
  apps: " ┌───────────┐\n │ ● ● ●     │\n │ > npm run │\n │   build ✓ │\n └───────────┘",
  data: "   ╭─────╮\n  │ ▓▓▓▓▓ │\n  │ ░░░░░ │\n  │ ▓▓▓▓▓ │\n   ╰─────╯",
};
const FILTERS = [["all", "All"], ["web", "Websites"], ["auto", "Automation"], ["apps", "Apps"], ["data", "Databases"]];

export default function TemplatesPage() {
  const [filter, setFilter] = useState("all");
  const shown = TEMPLATES.filter((t) => filter === "all" || t.cat === filter);
  return (
    <PublicPage kicker="Template gallery" title="Deploy in minutes, not weekends" intro="Start from a ready-made template instead of a blank terminal. Filter by what you're building.">
      <div className="public-filters" role="group" aria-label="Filter templates">
        {FILTERS.map(([value, label]) => (
          <button key={value} type="button" aria-pressed={filter === value} className={filter === value ? "active" : ""} onClick={() => setFilter(value)}>{label}</button>
        ))}
      </div>
      <div className="public-tpl-grid">
        {shown.map((t) => (
          <article key={t.name} className="public-tpl" data-cat={t.cat}>
            <div className="public-tpl-cover" aria-hidden="true"><pre>{COVER[t.cat]}</pre></div>
            <div className="public-tpl-top"><span className="public-tpl-ico">{t.ico}</span><span><span className="public-tpl-cat">{CAT[t.cat]}</span><h3>{t.name}</h3></span></div>
            <p>{t.desc}</p>
            <Link href="/register" className="public-tpl-deploy">Deploy template</Link>
          </article>
        ))}
      </div>
    </PublicPage>
  );
}

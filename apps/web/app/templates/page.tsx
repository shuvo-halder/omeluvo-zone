"use client";

/**
 * Public template gallery (issue #68): renders the static fallback
 * instantly, then swaps in the live catalog from the public
 * GET /api/v1/public/templates when it answers. Any API error/empty
 * response keeps the fallback.
 */

import Link from "next/link";
import { useEffect, useState } from "react";
import { PublicPage } from "@/components/PublicPage";
import { publicTemplates, type PublicTemplate } from "@/lib/api";

interface DisplayTemplate {
  name: string;
  cat: string;
  ico: string;
  desc: string;
}

const FALLBACK_TEMPLATES: DisplayTemplate[] = [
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

/** API categories (website/app/database) -> gallery filter buckets. */
function toDisplayTemplate(t: PublicTemplate): DisplayTemplate {
  const cat =
    t.slug === "n8n" || t.slug === "uptime-kuma"
      ? "auto"
      : t.category === "website"
        ? "web"
        : t.category === "database"
          ? "data"
          : "apps";
  return {
    name: t.name,
    cat,
    ico: (t.name.trim()[0] ?? "?").toUpperCase(),
    desc: t.description,
  };
}

export default function TemplatesPage() {
  const [filter, setFilter] = useState("all");
  const [templates, setTemplates] = useState<DisplayTemplate[]>(FALLBACK_TEMPLATES);

  useEffect(() => {
    let cancelled = false;
    publicTemplates()
      .then((result) => {
        const live = (result.templates ?? []).map(toDisplayTemplate);
        if (!cancelled && live.length > 0) setTemplates(live);
      })
      .catch(() => {
        // Static fallback stays.
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const shown = templates.filter((t) => filter === "all" || t.cat === filter);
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

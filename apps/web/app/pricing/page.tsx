"use client";

/**
 * Public pricing (issue #68): renders the static fallback instantly,
 * then swaps in live plans from the public GET /api/v1/plans when it
 * answers. Any API error/empty response keeps the fallback, so the
 * page never goes blank because the API is down.
 */

import Link from "next/link";
import { useEffect, useState } from "react";
import { PublicPage } from "@/components/PublicPage";
import { formatBdt, formatUsd, publicPlans, type Plan } from "@/lib/api";

interface DisplayPlan {
  name: string;
  price: string;
  usd: string;
  features: string[];
}

const FALLBACK_PLANS: DisplayPlan[] = [
  { name: "Free", price: "৳0", usd: "$0", features: ["1 VPS", "3 apps", "2 team members", "3 backups", "Bangla support"] },
  { name: "Pro", price: "৳599/mo", usd: "$4.99/mo", features: ["3 VPS", "15 apps", "10 team members", "10 backups", "Scheduled backups + alerts"] },
  { name: "Team", price: "৳1,499/mo", usd: "$12.99/mo", features: ["10 VPS", "50 apps", "50 team members", "30 backups", "Priority support"] },
];

function toDisplayPlan(plan: Plan): DisplayPlan {
  const bdt = plan.price_bdt_paisa ?? 0;
  const usd = plan.price_usd_cents ?? 0;
  return {
    name: plan.name,
    price: bdt > 0 ? `${formatBdt(bdt)}/mo` : "৳0",
    usd: usd > 0 ? `${formatUsd(usd)}/mo` : "$0",
    features: [
      `${plan.node_limit} VPS`,
      `${plan.server_limit} apps`,
      `${plan.subuser_limit} team members`,
      `${plan.backup_limit ?? 0} backups`,
    ],
  };
}

export default function PricingPage() {
  const [plans, setPlans] = useState<DisplayPlan[]>(FALLBACK_PLANS);

  useEffect(() => {
    let cancelled = false;
    publicPlans()
      .then((result) => {
        const live = (result.plans ?? [])
          .filter((p) => p.is_active !== false)
          .map(toDisplayPlan);
        if (!cancelled && live.length > 0) setPlans(live);
      })
      .catch(() => {
        // Static fallback stays.
      });
    return () => {
      cancelled = true;
    };
  }, []);

  return (
    <PublicPage kicker="Pricing" title="Free for your first VPS" intro="Pay with bKash/Nagad in BDT or card in USD. Your VPS stays yours — you pay your provider directly.">
      <div className="public-plans">
        {plans.map((p) => (
          <article key={p.name} className="public-plan">
            <h2>{p.name}</h2>
            <p className="public-price">{p.price} <span>· {p.usd}</span></p>
            <ul>{p.features.map((f) => <li key={f}>{f}</li>)}</ul>
            <Link href="/register" className="public-cta">Start with {p.name}</Link>
          </article>
        ))}
      </div>
    </PublicPage>
  );
}

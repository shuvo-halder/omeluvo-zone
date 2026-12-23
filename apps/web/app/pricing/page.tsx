import Link from "next/link";
import { PublicPage } from "@/components/PublicPage";

const PLANS = [
  { name: "Free", price: "৳0", usd: "$0", features: ["1 VPS", "3 apps", "2 team members", "3 backups", "Bangla support"] },
  { name: "Pro", price: "৳599/mo", usd: "$4.99/mo", features: ["3 VPS", "15 apps", "10 team members", "10 backups", "Scheduled backups + alerts"] },
  { name: "Team", price: "৳1,499/mo", usd: "$12.99/mo", features: ["10 VPS", "50 apps", "50 team members", "30 backups", "Priority support"] },
];

export default function PricingPage() {
  return (
    <PublicPage kicker="Pricing" title="Free for your first VPS" intro="Pay with bKash/Nagad in BDT or card in USD. Your VPS stays yours — you pay your provider directly.">
      <div className="public-plans">
        {PLANS.map((p) => (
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

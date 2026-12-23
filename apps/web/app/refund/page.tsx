import { LegalPage } from "@/components/LegalPage";

export default function RefundPage() {
  return <LegalPage kicker="Legal" title="Refund Policy"
    intro="Fair rules for paid plans, in plain language."
    sections={[
      ["7-day money-back", "If a paid plan is not for you, email samshuvo00@gmail.com within 7 days of your first payment for that plan and we refund it in full to the original payment method (bKash/Nagad number or card)."],
      ["Renewals", "Renewal payments are refundable within 7 days if the plan was not used after renewal (no new VPS or apps above Free limits). After that, cancelling stops the next renewal and the plan runs to the end of the paid month."],
      ["Downgrades", "Downgrading mid-cycle takes effect at the next cycle; we do not prorate partial months. Your apps and data are never deleted on downgrade — only limits return to the lower plan."],
      ["Service problems", "If the panel is unavailable for more than 24 continuous hours due to our fault, affected paid accounts get the downtime credited as extra days, or a pro-rata refund on request."],
      ["How refunds are paid", "Refunds go back through the same gateway you paid with, normally within 7–14 business days depending on the gateway. Fees charged by gateways on the original transaction may not be returnable."],
      ["Not refundable", "Payments for accounts suspended for abuse, and charges older than 60 days, are not refundable."],
    ]} />;
}

import { LegalPage } from "@/components/LegalPage";

export default function TermsPage() {
  return <LegalPage kicker="Legal" title="Terms of Service"
    intro="The rules for using Omeluvo Zone, the panel for the VPS you already own."
    sections={[
      ["What Omeluvo Zone is", "Omeluvo Zone is a management panel and agent for virtual private servers you own or control. We do not sell hosting: your VPS, its provider contract and everything running on it remain yours. The agent connects outbound to the panel; we never store your VPS root password."],
      ["Your account", "You are responsible for your account credentials, for the people you invite to your team, and for everything done through your account. Enable two-factor authentication. Tell us immediately if you suspect unauthorized access."],
      ["Acceptable use", "Do not use Omeluvo Zone to run malware, spam, phishing, crypto-mining on servers you do not own, or anything illegal under the laws that apply to you or to us. Do not attack, overload or probe the panel or other customers. We may suspend accounts that break these rules, with notice where practical."],
      ["Plans and billing", "The Free plan covers 1 VPS with limited apps. Paid plans raise those limits and are billed monthly in BDT (bKash/Nagad) or USD (card). If a payment fails there is a 7-day grace period, after which the account returns to Free limits. Your data and apps are not deleted on downgrade, but features above Free limits stop working until you upgrade again."],
      ["Your data and backups", "Your apps, files and databases live on your VPS. Backups you configure are stored where you configure them (locally on the VPS or in your own S3-compatible storage). You are responsible for keeping backups that matter to you; test your restores."],
      ["Availability", "We aim for high panel availability but do not guarantee uninterrupted service. If the panel is down, your apps keep running on your VPS; only management features pause. Maintenance windows are announced in the panel where practical."],
      ["Liability", "The service is provided \"as is\". To the maximum extent allowed by law, our total liability is limited to the fees you paid us in the 3 months before the claim. We are not liable for data loss on your VPS, provider outages, or actions taken through your account."],
      ["Changes and termination", "We may update these terms; material changes are announced in the panel or by email at least 14 days before they apply. You may stop using the service and delete your account at any time. We may terminate accounts that break these terms."],
    ]} />;
}

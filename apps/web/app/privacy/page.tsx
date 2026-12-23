import { LegalPage } from "@/components/LegalPage";

export default function PrivacyPage() {
  return <LegalPage kicker="Legal" title="Privacy Policy"
    intro="What we collect, why, and what we never do with it."
    sections={[
      ["What we collect", "Account data (name, email, hashed password, optional 2FA secret), billing records (plan, invoices, payment references — never full card numbers; gateways handle those), and operational data your agent reports: VPS hostname, OS, CPU/RAM/disk capacity, app status, metrics and audit events."],
      ["What we never collect", "Your VPS root password. The contents of your apps, files or databases — the agent only touches them when you run a panel action such as a backup, file operation or terminal session, and those actions are audit-logged on your account."],
      ["How we use data", "To run the panel: authentication, plan limits, monitoring, alerts you configure, backups you schedule, support and abuse prevention. We do not sell personal data and we do not use it for advertising."],
      ["Secrets handling", "App secrets, TOTP secrets and stored storage/alert credentials are encrypted at rest (AES-256-GCM). Agent credentials are hashed or certificate-based; join tokens are single-use and expire."],
      ["Sharing", "Data is shared only with processors needed to run the service (payment gateways you pay through, email delivery if configured) and where required by law. Team members you invite see what their role allows."],
      ["Retention and deletion", "Account data is kept while your account exists. Deleting your account removes your panel records; data on your own VPS and in your own backup storage stays under your control. Billing records may be retained where tax law requires."],
      ["Your rights", "You can access and correct your account data in the panel, export invoices, and request deletion by emailing samshuvo00@gmail.com. We respond within 30 days."],
      ["Cookies", "We use only the session cookie needed to keep you logged in. No advertising or cross-site tracking cookies."],
    ]} />;
}

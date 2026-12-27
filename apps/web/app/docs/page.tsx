"use client";

/**
 * Help docs — bilingual (English / বাংলা) step guides.
 * Language follows the same toggle as the customer panel (lib/i18n),
 * persisted in localStorage.
 */

import { PublicPage } from "@/components/PublicPage";
import { LanguageToggle, useT } from "@/lib/i18n";

interface Guide {
  id: string;
  title: { en: string; bn: string };
  steps: { en: string[]; bn: string[] };
}

const GUIDES: Guide[] = [
  {
    id: "connect-vps",
    title: { en: "Connect a VPS", bn: "VPS যোগ করুন" },
    steps: {
      en: [
        "Log in and open Dashboard → My VPS.",
        "Name your server (e.g. dhaka-vps-1) and click “Generate install command”.",
        "SSH into your VPS as root and paste the install command. It installs Docker and the Omeluvo Zone agent — your root password is never stored.",
        "Within a few seconds the VPS shows as online in the panel. Supported: Ubuntu 20.04+, Debian 11/12/13, RHEL/Rocky/AlmaLinux/CentOS Stream 8/9/10 and Fedora.",
        "No inbound panel port is needed: the agent connects outbound to the panel. Only your app ports and 80/443 are used.",
      ],
      bn: [
        "লগইন করে Dashboard → আমার VPS পেজে যান।",
        "সার্ভারের নাম দিন (যেমন dhaka-vps-1) আর “Join token তৈরি করুন” বাটনে ক্লিক করুন।",
        "আপনার VPS-এ root হিসেবে SSH করে install command-টি paste করুন। এটি Docker আর Omeluvo Zone agent install করবে — আপনার root password কখনো সেভ হয় না।",
        "কয়েক সেকেন্ডেই VPS প্যানেলে অনলাইন দেখাবে। সাপোর্টেড: Ubuntu 20.04+, Debian 11/12/13, RHEL/Rocky/AlmaLinux/CentOS Stream 8/9/10, Fedora।",
        "Inbound panel port লাগে না: agent নিজেই প্যানেলের সাথে connect করে। শুধু আপনার অ্যাপের port আর 80/443 ব্যবহার হয়।",
      ],
    },
  },
  {
    id: "deploy-app",
    title: { en: "Deploy an app", bn: "অ্যাপ ডিপ্লয় করুন" },
    steps: {
      en: [
        "Open Dashboard → Apps and pick from the app store: WordPress, n8n, Nextcloud, Ghost, Uptime Kuma, databases and more — or deploy a custom Docker image.",
        "Choose which VPS it runs on and give it a name. Secrets (database passwords etc.) are generated for you and shown once — save them.",
        "Click Deploy. The image is pulled and the container starts; status turns “online” when it is ready.",
        "Open the app page for logs, terminal, files, environment variables and backups. Start / stop / restart from the same page.",
        "Databases stay private by default. Only open a public port if you really need external access.",
      ],
      bn: [
        "Dashboard → অ্যাপস পেজে গিয়ে অ্যাপ স্টোর থেকে বেছে নিন: WordPress, n8n, Nextcloud, Ghost, Uptime Kuma, ডাটাবেস আরও অনেক কিছু — অথবা custom Docker image ডিপ্লয় করুন।",
        "কোন VPS-এ চলবে তা বেছে নাম দিন। Secret (ডাটাবেস password ইত্যাদি) অটোমেটিক তৈরি হয় আর একবারই দেখানো হয় — সেভ করে রাখুন।",
        "ডিপ্লয় বাটনে ক্লিক করুন। Image pull হয়ে container চালু হবে; ready হলে status “online” দেখাবে।",
        "অ্যাপের পেজে লগস, টার্মিনাল, ফাইল, environment variables আর ব্যাকআপ পাবেন। চালু / বন্ধ / রিস্টার্টও একই পেজ থেকে।",
        "ডাটাবেস ডিফল্টভাবে private থাকে। বাইরে থেকে access সত্যিই দরকার হলেই public port খুলুন।",
      ],
    },
  },
  {
    id: "domain-https",
    title: { en: "Domain + HTTPS", bn: "ডোমেইন + HTTPS" },
    steps: {
      en: [
        "At your DNS provider, add an A record for your domain (e.g. blog.example.com) pointing to your VPS public IP.",
        "Wait for DNS to propagate (usually a few minutes; check with a DNS lookup tool).",
        "In the panel, open the app → Domains → add the domain.",
        "Omeluvo Zone configures the reverse proxy and gets a free Let's Encrypt certificate automatically — HTTPS just works, and renewal is automatic.",
        "Make sure ports 80 and 443 are open on the VPS (cloud firewall / security group included).",
      ],
      bn: [
        "আপনার DNS provider-এ ডোমেইনের (যেমন blog.example.com) জন্য একটি A record যোগ করুন, যেটি আপনার VPS-এর public IP-র দিকে পয়েন্ট করবে।",
        "DNS propagate হওয়ার জন্য অপেক্ষা করুন (সাধারণত কয়েক মিনিট; DNS lookup tool দিয়ে চেক করুন)।",
        "প্যানেলে অ্যাপটি খুলুন → ডোমেইন → ডোমেইনটি যোগ করুন।",
        "Omeluvo Zone reverse proxy configure করে ফ্রি Let's Encrypt certificate অটোমেটিক নিয়ে নেবে — HTTPS নিজে নিজেই চালু হবে, renewal-ও অটোমেটিক।",
        "VPS-এ 80 আর 443 port খোলা আছে কিনা নিশ্চিত করুন (cloud firewall / security group সহ)।",
      ],
    },
  },
  {
    id: "backup-restore",
    title: { en: "Backup & restore", bn: "ব্যাকআপ ও রিস্টোর" },
    steps: {
      en: [
        "Open the app → Backups. Take a manual backup any time, or set a schedule (daily/weekly).",
        "Backups include app files and a database dump, stored on the VPS or your own S3-compatible storage.",
        "Retention follows your plan (Free 3, Pro 10, Team 30 backups).",
        "To restore, pick a backup and click Restore — files and database return to that point. Take a fresh backup first if you might need the current state.",
        "Test a restore once before you rely on it. A backup you never restored is a hope, not a backup.",
      ],
      bn: [
        "অ্যাপটি খুলুন → ব্যাকআপ। যেকোনো সময় manual ব্যাকআপ নিন, অথবা schedule সেট করুন (প্রতিদিন/প্রতি সপ্তাহে)।",
        "ব্যাকআপে অ্যাপের ফাইল আর ডাটাবেস dump থাকে; VPS-এ অথবা আপনার নিজের S3-compatible storage-এ সেভ হয়।",
        "কয়টি ব্যাকআপ থাকবে তা প্ল্যান অনুযায়ী (Free ৩টি, Pro ১০টি, Team ৩০টি)।",
        "রিস্টোর করতে একটি ব্যাকআপ বেছে Restore-এ ক্লিক করুন — ফাইল আর ডাটাবেস সেই সময়ের অবস্থায় ফিরে যাবে। বর্তমান অবস্থা দরকার হতে পারে মনে হলে আগে নতুন ব্যাকআপ নিন।",
        "নির্ভর করার আগে একবার রিস্টোর টেস্ট করুন। যে ব্যাকআপ কখনো রিস্টোর করা হয়নি, সেটি ব্যাকআপ নয় — আশা মাত্র।",
      ],
    },
  },
  {
    id: "vps-console",
    title: { en: "VPS console", bn: "VPS কনসোল" },
    steps: {
      en: [
        "Open Dashboard → My VPS and find your server.",
        "Turn on Host tools (owner/admin only). This is opt-in per VPS — off by default.",
        "Click VPS Console → Connect console for a full root shell in your browser (top, vim and job control work).",
        "Sessions last up to 30 minutes and are audit-logged. Disconnect when you are done.",
        "For a single command without a shell, use Host tools → exec. Firewall rules and SSH keys are managed in the same place.",
      ],
      bn: [
        "Dashboard → আমার VPS পেজে গিয়ে আপনার সার্ভারটি খুঁজুন।",
        "Host tools চালু করুন (শুধু owner/admin পারবেন)। এটি প্রতি VPS-এর জন্য opt-in — ডিফল্টভাবে বন্ধ থাকে।",
        "VPS কনসোল → Connect console-এ ক্লিক করলেই ব্রাউজারেই full root shell পাবেন (top, vim, job control সব চলবে)।",
        "Session সর্বোচ্চ ৩০ মিনিট থাকে আর audit log-এ রেকর্ড হয়। কাজ শেষে disconnect করুন।",
        "Shell ছাড়া একটি মাত্র command চালাতে Host tools → exec ব্যবহার করুন। Firewall rule আর SSH key-ও একই জায়গা থেকে ম্যানেজ করা যায়।",
      ],
    },
  },
  {
    id: "billing",
    title: { en: "Billing (bKash / Nagad)", bn: "বিলিং (বিকাশ / নগদ)" },
    steps: {
      en: [
        "Free plan: 1 VPS, 3 apps — no card needed. Paid plans add more VPS, apps, team members and backups.",
        "Open Dashboard → Billing → Upgrade and pick a plan.",
        "Pay with bKash or Nagad in BDT, or by card in USD. You will be redirected to the gateway to confirm.",
        "Invoices and payment history live on the same page; receipts can be downloaded any time.",
        "If a payment fails, there is a 7-day grace period before downgrading to Free — your apps and data are never deleted on downgrade.",
      ],
      bn: [
        "Free প্ল্যান: ১টি VPS, ৩টি অ্যাপ — কার্ড লাগে না। Paid প্ল্যানে আরও VPS, অ্যাপ, টিম মেম্বার আর ব্যাকআপ পাবেন।",
        "Dashboard → বিলিং → আপগ্রেড পেজে গিয়ে প্ল্যান বেছে নিন।",
        "বিকাশ বা নগদে BDT-তে, অথবা কার্ডে USD-তে পেমেন্ট করুন। Confirm করতে gateway-র পেজে নিয়ে যাওয়া হবে।",
        "ইনভয়েস আর পেমেন্টের ইতিহাস একই পেজে থাকে; receipt যেকোনো সময় download করা যায়।",
        "পেমেন্ট fail হলে Free-তে downgrade হওয়ার আগে ৭ দিনের grace period থাকে — downgrade-এ আপনার অ্যাপ বা ডাটা কখনো মুছে যায় না।",
      ],
    },
  },
  {
    id: "api-keys-webhooks",
    title: { en: "API keys & webhooks", bn: "API keys ও webhooks" },
    steps: {
      en: [
        "Open Dashboard → Settings → Developer to create an API key. The key is shown once — store it somewhere safe.",
        "Use it as a Bearer token: Authorization: Bearer oz_… against the panel API (apps, VPS, backups and more).",
        "Keys can be revoked instantly from the same page if one leaks.",
        "Webhooks: add an HTTPS endpoint in Settings → Developer and pick events (app deployed, backup finished, VPS offline…).",
        "Each webhook delivery is signed — verify the signature header with your webhook secret before trusting the payload.",
      ],
      bn: [
        "Dashboard → সেটিংস → Developer পেজে গিয়ে API key তৈরি করুন। Key একবারই দেখানো হয় — নিরাপদ জায়গায় সেভ করে রাখুন।",
        "Bearer token হিসেবে ব্যবহার করুন: Authorization: Bearer oz_… — panel API দিয়ে অ্যাপ, VPS, ব্যাকআপ আরও অনেক কিছু ম্যানেজ করা যায়।",
        "Key leak হলে একই পেজ থেকে সঙ্গে সঙ্গে revoke করা যায়।",
        "Webhooks: সেটিংস → Developer-এ একটি HTTPS endpoint যোগ করে event বেছে নিন (অ্যাপ ডিপ্লয়, ব্যাকআপ শেষ, VPS অফলাইন…)।",
        "প্রতিটি webhook delivery signed থাকে — payload বিশ্বাস করার আগে webhook secret দিয়ে signature header verify করুন।",
      ],
    },
  },
];

export default function DocsPage() {
  const { locale } = useT();
  const bn = locale === "bn";
  return (
    <PublicPage
      kicker={bn ? "হেল্প ডকস" : "Help docs"}
      title={bn ? "কীভাবে কাজ করে" : "How it works"}
      intro={
        bn
          ? "VPS যোগ করা থেকে বিলিং পর্যন্ত — ধাপে ধাপে গাইড, বাংলায়।"
          : "Step-by-step guides, from connecting a VPS to billing — in English and Bangla."
      }
    >
      <div className="docs-toolbar">
        <LanguageToggle />
      </div>
      <nav className="docs-toc" aria-label={bn ? "গাইডের তালিকা" : "Guide list"}>
        {GUIDES.map((g) => (
          <a key={g.id} href={`#${g.id}`}>
            {bn ? g.title.bn : g.title.en}
          </a>
        ))}
      </nav>
      {GUIDES.map((g) => (
        <section className="docs-guide" id={g.id} key={g.id}>
          <h2>{bn ? g.title.bn : g.title.en}</h2>
          <ol>
            {(bn ? g.steps.bn : g.steps.en).map((step) => (
              <li key={step}>{step}</li>
            ))}
          </ol>
        </section>
      ))}
      <p className="docs-foot">
        {bn
          ? "আরও সাহায্য লাগলে প্যানেল থেকে সাপোর্ট টিকেট খুলুন — বাংলায় লিখলেও চলবে।"
          : "Still stuck? Open a support ticket from the panel — Bangla or English, both fine."}
      </p>
    </PublicPage>
  );
}

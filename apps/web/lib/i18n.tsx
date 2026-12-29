"use client";

/**
 * Tiny i18n for the customer panel: English + Bangla, no dependencies.
 *
 * Locale persists in localStorage ("oz-locale"). The provider starts as
 * English on both server and first client render, then applies the saved
 * locale in an effect — so there is no hydration mismatch.
 *
 * Usage: const { t, locale, setLocale } = useT();  t("nav.dashboard")
 * Interpolation: t("home.welcome", { name }) fills "{name}".
 * Missing Bangla keys fall back to English, then to the key itself.
 */

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";

export type Locale = "en" | "bn";

const STORAGE_KEY = "oz-locale";

type Dict = Record<string, string>;

const en: Dict = {
  // Panel chrome
  "nav.dashboard": "Dashboard",
  "nav.myVps": "My VPS",
  "nav.apps": "Apps",
  "nav.billing": "Billing",
  "nav.support": "Support",
  "nav.settings": "Settings",
  "nav.docs": "Help / Docs",
  "nav.admin": "Admin",
  "nav.adminPanel": "Admin Panel",
  "shell.loading": "Loading your panel…",
  "shell.redirecting": "Redirecting to login…",
  "shell.plan": "{name} plan",
  "shell.logout": "Log out",
  "shell.adminRequired": "Admin access required",
  "shell.adminRequiredBody":
    "Your account ({email}) does not have admin access, so this area is off limits.",
  "shell.backToDashboard": "Back to dashboard",
  "shell.suspended": "Your account is suspended",
  "shell.suspendedBody":
    "Existing apps keep running; creating new VPS/apps is disabled.",
  "lang.label": "Language",

  // Dashboard home
  "home.title": "Dashboard",
  "home.welcome": "Welcome back{name}. You are on the {plan} plan.",
  "home.used": "/ {limit} used",
  "home.vpsFull": "VPS limit reached — upgrade your plan to connect more servers.",
  "home.vpsSub": "Your own servers running the Omeluvo Zone agent.",
  "home.appsFull": "App limit reached — upgrade your plan to deploy more apps.",
  "home.appsSub": "Websites, apps and databases deployed on your VPS.",
  "home.noVps": "No VPS yet",
  "home.noVpsBody":
    "Omeluvo Zone runs on your own server. Connect your first VPS to get an install command, run it on your machine, then deploy apps onto it in one click.",
  "home.connectFirst": "Connect your first VPS",
  "home.quickActions": "Quick actions",
  "home.summary": "You have {vps} VPS and {apps} app(s) on the {plan} plan.",
  "home.deployApp": "Deploy an app",
  "home.manageVps": "Manage my VPS",
  "home.plansBilling": "Plans & billing",

  // My VPS
  "vps.title": "My VPS",
  "vps.subtitle":
    "Connect your own servers — the agent dials out to the panel, no inbound port needed.",
  "vps.add": "Add a VPS",
  "vps.none": "No VPS connected yet",
  "vps.noneBody":
    "Generate a join token above, run the install command on your server, and it will appear here within seconds.",
  "vps.name": "Name",
  "vps.status": "Status",
  "vps.capacity": "Capacity",
  "vps.lastSeen": "Last seen",
  "vps.actions": "Actions",
  "vps.online": "online",
  "vps.offline": "offline",
  "vps.pending": "pending",
  "vps.remove": "Remove",
  "vps.generateToken": "Generate join token",
  "vps.installCommand": "Install command (run as root on your VPS)",
  "vps.copy": "Copy",
  "vps.copied": "Copied",
  "vps.tokenOnce":
    "This token is shown once and expires soon — copy the command now.",
  "vps.hostTools": "Host tools",
  "vps.console": "VPS Console",

  // Apps
  "apps.title": "Apps",
  "apps.subtitle": "One-click apps and databases on your VPS.",
  "apps.store": "App store",
  "apps.yours": "Your apps",
  "apps.none": "No apps yet — pick one from the app store above.",
  "apps.deploy": "Deploy",
  "apps.customImage": "Custom Docker image",
  "apps.name": "Name",
  "apps.status": "Status",
  "apps.vps": "VPS",
  "apps.open": "Open",
  "apps.pointDomain": "Point your domain at {name}",
  "apps.connect": "Connect",
  "apps.logs": "Logs",
  "apps.domains": "Domains",
  "apps.env": "Environment variables",
  "apps.backups": "Backups",
  "apps.terminal": "Terminal",
  "apps.files": "Files",
  "apps.start": "Start",
  "apps.stop": "Stop",
  "apps.restart": "Restart",
  "apps.delete": "Delete",
  "apps.save": "Save",
  "apps.addDomain": "Add domain",

  // Billing
  "billing.title": "Billing",
  "billing.subtitle": "Your plan, invoices and payments — bKash/Nagad in BDT, card in USD.",
  "billing.currentPlan": "Current plan",
  "billing.upgrade": "Upgrade",
  "billing.invoices": "Invoices",
  "billing.payments": "Payment history",
  "billing.noInvoices": "No invoices yet.",
  "billing.noPayments": "No payments yet.",
  "billing.pay": "Pay",
  "billing.perMonth": "/month",

  // Settings
  "settings.title": "Settings",
  "settings.subtitle": "Your account details and security options.",
  "settings.account": "Account",
  "settings.name": "Name",
  "settings.email": "Email",
  "settings.role": "Role",
  "settings.plan": "Plan",
  "settings.userId": "User ID",
  "settings.language": "Language / ভাষা",
  "settings.languageBody":
    "Panel language. Saved on this device; applies to the customer panel and help docs.",

  // Support
  "support.title": "Support",
  "support.subtitle": "Open a ticket — Bangla or English, both fine.",
  "support.newTicket": "New ticket",
  "support.subject": "Subject",
  "support.describe": "Describe the problem…",
  "support.openTicket": "Open ticket",
  "support.yourTickets": "Your tickets",
  "support.noTickets": "No tickets yet.",
  "support.status": "Status",
  "support.updated": "Updated",
  "support.open": "Open",
  "support.reply": "Reply…",
  "support.sendReply": "Send reply",
  "support.closeTicket": "Close ticket",

  // Common
  "common.loading": "Loading…",
  "common.error": "Something went wrong.",
  "ui.confirmTitle": "Are you sure?",
  "ui.confirm": "Confirm",
  "ui.cancel": "Cancel",
  "ui.search": "Search…",
  "ui.searchHint": "Search apps, VPS and pages (Ctrl+K)",
  "ui.notifications": "Notifications",
  "ui.noNotifications": "No notifications yet.",
  "ui.alerts": "Alerts",
  "ui.announcements": "Announcements",
  "home.onboarding": "Get started",
  "home.onboardingBody": "Finish these steps to get your zone fully running.",
  "home.stepVerify": "Verify your email",
  "home.stepVps": "Connect your first VPS",
  "home.stepApp": "Deploy your first app",
  "home.stepDomain": "Add a domain with HTTPS",
  "home.step2fa": "Turn on two-factor authentication",
  "home.team": "Team members",
  "home.teamSub": "People you invited to help manage this account.",
  "home.recentApps": "Your apps",
  "home.recentActivity": "Recent activity",
  "home.noActivity": "Nothing yet — actions you take will show up here.",
  "home.verifyBanner": "Your email is not verified yet. Check your inbox or resend the verification mail from Settings.",
  "home.twoFaBanner": "Protect your account: turn on two-factor authentication in Settings.",
  "settings.profile": "Profile",
  "settings.displayName": "Display name",
  "settings.saveName": "Save name",
  "settings.nameSaved": "Profile updated.",
  "support.filterAll": "All",
  "support.filterOpen": "Open",
  "support.filterClosed": "Closed",
  "apps.searchApps": "Search your apps…",
  "apps.noMatch": "No apps match your search.",
  "billing.printInvoice": "Print invoice",
  "stepup.hint": "For security, confirm your current password to continue.",
  "stepup.hintTotp": "For security, confirm your current password and a current authenticator (or recovery) code to continue.",
  "stepup.password": "Current password",
  "stepup.code": "Authenticator code",
  "stepup.codePlaceholder": "6-digit code or recovery code",
  "stepup.required": "Confirm your current password (and authenticator code if 2FA is on) to continue. Check both and try again.",
  "stepup.emailNotVerified": "Verify your email address first (check your inbox for the verification link, or resend it from Settings), then try again.",
  "stepup.adminInviteHint": "Granting admin gives host-level access to your VPS, so confirm your current password (and authenticator code if 2FA is on).",
  "settings.smtpSecretClearWarning": "Warning: if you change the SMTP host or username without re-entering the password, the saved password is cleared for security — enter it again before saving.",
  "settings.s3SecretClearWarning": "Warning: if you change the S3 endpoint without re-entering the secret key, the saved secret key is cleared for security — enter it again before saving.",
  "settings.passwordKeysRevoked": "Changing or resetting your password also revokes all your API keys.",
  "home.loadError": "Could not load your apps and activity. Your data is safe — this is a connection problem.",
  "home.retry": "Retry",
  "common.copyFailed": "Copy failed — select the text above and copy it manually before clicking Done.",
  "settings.passwordChangedKeysRevoked": "Password changed. Other sessions have been signed out and all API keys have been revoked.",
};

const bn: Dict = {
  "nav.dashboard": "ড্যাশবোর্ড",
  "nav.myVps": "আমার VPS",
  "nav.apps": "অ্যাপস",
  "nav.billing": "বিলিং",
  "nav.support": "সাপোর্ট",
  "nav.settings": "সেটিংস",
  "nav.docs": "হেল্প / ডকস",
  "nav.admin": "অ্যাডমিন",
  "nav.adminPanel": "অ্যাডমিন প্যানেল",
  "shell.loading": "প্যানেল লোড হচ্ছে…",
  "shell.redirecting": "লগইন পেজে নিয়ে যাওয়া হচ্ছে…",
  "shell.plan": "{name} প্ল্যান",
  "shell.logout": "লগ আউট",
  "shell.adminRequired": "অ্যাডমিন অ্যাক্সেস দরকার",
  "shell.adminRequiredBody":
    "আপনার অ্যাকাউন্টে ({email}) অ্যাডমিন অ্যাক্সেস নেই, তাই এই অংশে ঢোকা যাবে না।",
  "shell.backToDashboard": "ড্যাশবোর্ডে ফিরুন",
  "shell.suspended": "আপনার অ্যাকাউন্ট সাসপেন্ড করা হয়েছে",
  "shell.suspendedBody":
    "চালু অ্যাপগুলো চলতে থাকবে; নতুন VPS/অ্যাপ তৈরি বন্ধ আছে।",
  "lang.label": "ভাষা",

  "home.title": "ড্যাশবোর্ড",
  "home.welcome": "আবার স্বাগতম{name}। আপনি {plan} প্ল্যানে আছেন।",
  "home.used": "/ {limit} ব্যবহৃত",
  "home.vpsFull": "VPS লিমিট শেষ — আরও সার্ভার যোগ করতে প্ল্যান আপগ্রেড করুন।",
  "home.vpsSub": "আপনার নিজের সার্ভার, যেখানে Omeluvo Zone agent চলছে।",
  "home.appsFull": "অ্যাপ লিমিট শেষ — আরও অ্যাপ ডিপ্লয় করতে প্ল্যান আপগ্রেড করুন।",
  "home.appsSub": "আপনার VPS-এ ডিপ্লয় করা ওয়েবসাইট, অ্যাপ আর ডাটাবেস।",
  "home.noVps": "এখনো কোনো VPS নেই",
  "home.noVpsBody":
    "Omeluvo Zone আপনার নিজের সার্ভারেই চলে। প্রথম VPS যোগ করলেই একটি install command পাবেন — সেটি আপনার মেশিনে চালান, তারপর এক ক্লিকে অ্যাপ ডিপ্লয় করুন।",
  "home.connectFirst": "প্রথম VPS যোগ করুন",
  "home.quickActions": "দ্রুত কাজ",
  "home.summary": "{plan} প্ল্যানে আপনার {vps}টি VPS আর {apps}টি অ্যাপ আছে।",
  "home.deployApp": "অ্যাপ ডিপ্লয় করুন",
  "home.manageVps": "আমার VPS ম্যানেজ করুন",
  "home.plansBilling": "প্ল্যান ও বিলিং",

  "vps.title": "আমার VPS",
  "vps.subtitle":
    "নিজের সার্ভার যোগ করুন — agent নিজেই প্যানেলের সাথে connect করে, inbound port খোলা লাগে না।",
  "vps.add": "VPS যোগ করুন",
  "vps.none": "এখনো কোনো VPS যোগ হয়নি",
  "vps.noneBody":
    "উপরে join token তৈরি করে install command-টি আপনার সার্ভারে চালান — কয়েক সেকেন্ডেই VPS এখানে দেখা যাবে।",
  "vps.name": "নাম",
  "vps.status": "অবস্থা",
  "vps.capacity": "ক্যাপাসিটি",
  "vps.lastSeen": "শেষ দেখা",
  "vps.actions": "অ্যাকশন",
  "vps.online": "অনলাইন",
  "vps.offline": "অফলাইন",
  "vps.pending": "অপেক্ষমাণ",
  "vps.remove": "সরিয়ে ফেলুন",
  "vps.generateToken": "Join token তৈরি করুন",
  "vps.installCommand": "Install command (আপনার VPS-এ root হিসেবে চালান)",
  "vps.copy": "কপি করুন",
  "vps.copied": "কপি হয়েছে",
  "vps.tokenOnce":
    "এই token একবারই দেখানো হয় আর শীঘ্রই expire হবে — command-টি এখনই কপি করুন।",
  "vps.hostTools": "Host tools",
  "vps.console": "VPS কনসোল",

  "apps.title": "অ্যাপস",
  "apps.subtitle": "আপনার VPS-এ এক ক্লিকের অ্যাপ আর ডাটাবেস।",
  "apps.store": "অ্যাপ স্টোর",
  "apps.yours": "আপনার অ্যাপস",
  "apps.none": "এখনো কোনো অ্যাপ নেই — উপরের অ্যাপ স্টোর থেকে বেছে নিন।",
  "apps.deploy": "ডিপ্লয় করুন",
  "apps.customImage": "Custom Docker image",
  "apps.name": "নাম",
  "apps.status": "অবস্থা",
  "apps.vps": "VPS",
  "apps.open": "খুলুন",
  "apps.pointDomain": "আপনার ডোমেইন {name}-এর দিকে পয়েন্ট করুন",
  "apps.connect": "কানেক্ট",
  "apps.logs": "লগস",
  "apps.domains": "ডোমেইন",
  "apps.env": "Environment variables",
  "apps.backups": "ব্যাকআপ",
  "apps.terminal": "টার্মিনাল",
  "apps.files": "ফাইল",
  "apps.start": "চালু করুন",
  "apps.stop": "বন্ধ করুন",
  "apps.restart": "রিস্টার্ট",
  "apps.delete": "মুছে ফেলুন",
  "apps.save": "সেভ করুন",
  "apps.addDomain": "ডোমেইন যোগ করুন",

  "billing.title": "বিলিং",
  "billing.subtitle": "আপনার প্ল্যান, ইনভয়েস আর পেমেন্ট — বিকাশ/নগদে BDT, কার্ডে USD।",
  "billing.currentPlan": "বর্তমান প্ল্যান",
  "billing.upgrade": "আপগ্রেড",
  "billing.invoices": "ইনভয়েস",
  "billing.payments": "পেমেন্টের ইতিহাস",
  "billing.noInvoices": "এখনো কোনো ইনভয়েস নেই।",
  "billing.noPayments": "এখনো কোনো পেমেন্ট নেই।",
  "billing.pay": "পেমেন্ট করুন",
  "billing.perMonth": "/মাস",

  "settings.title": "সেটিংস",
  "settings.subtitle": "আপনার অ্যাকাউন্টের তথ্য আর নিরাপত্তা অপশন।",
  "settings.account": "অ্যাকাউন্ট",
  "settings.name": "নাম",
  "settings.email": "ইমেইল",
  "settings.role": "রোল",
  "settings.plan": "প্ল্যান",
  "settings.userId": "User ID",
  "settings.language": "ভাষা / Language",
  "settings.languageBody":
    "প্যানেলের ভাষা। এই ডিভাইসে সেভ থাকে; customer panel আর help docs-এ কাজ করে।",

  "support.title": "সাপোর্ট",
  "support.subtitle": "টিকেট খুলুন — বাংলা বা ইংরেজি, দুটোই চলবে।",
  "support.newTicket": "নতুন টিকেট",
  "support.subject": "বিষয়",
  "support.describe": "সমস্যাটা লিখুন…",
  "support.openTicket": "টিকেট খুলুন",
  "support.yourTickets": "আপনার টিকেট",
  "support.noTickets": "এখনো কোনো টিকেট নেই।",
  "support.status": "অবস্থা",
  "support.updated": "আপডেট",
  "support.open": "খুলুন",
  "support.reply": "উত্তর লিখুন…",
  "support.sendReply": "উত্তর পাঠান",
  "support.closeTicket": "টিকেট বন্ধ করুন",

  "common.loading": "লোড হচ্ছে…",
  "common.error": "কিছু একটা সমস্যা হয়েছে।",
  "ui.confirmTitle": "আপনি কি নিশ্চিত?",
  "ui.confirm": "নিশ্চিত করুন",
  "ui.cancel": "বাতিল",
  "ui.search": "খুঁজুন…",
  "ui.searchHint": "অ্যাপ, VPS আর পেজ খুঁজুন (Ctrl+K)",
  "ui.notifications": "নোটিফিকেশন",
  "ui.noNotifications": "এখনো কোনো নোটিফিকেশন নেই।",
  "ui.alerts": "অ্যালার্ট",
  "ui.announcements": "ঘোষণা",
  "home.onboarding": "শুরু করুন",
  "home.onboardingBody": "আপনার zone পুরোপুরি চালু করতে এই ধাপগুলো শেষ করুন।",
  "home.stepVerify": "ইমেইল যাচাই করুন",
  "home.stepVps": "প্রথম VPS যোগ করুন",
  "home.stepApp": "প্রথম অ্যাপ ডিপ্লয় করুন",
  "home.stepDomain": "HTTPS সহ ডোমেইন যোগ করুন",
  "home.step2fa": "Two-factor authentication চালু করুন",
  "home.team": "টিম মেম্বার",
  "home.teamSub": "যাদের আপনি এই অ্যাকাউন্ট ম্যানেজ করতে আমন্ত্রণ জানিয়েছেন।",
  "home.recentApps": "আপনার অ্যাপ",
  "home.recentActivity": "সাম্প্রতিক কার্যকলাপ",
  "home.noActivity": "এখনো কিছু নেই — আপনার কাজগুলো এখানে দেখা যাবে।",
  "home.verifyBanner": "আপনার ইমেইল এখনো যাচাই হয়নি। ইনবক্স দেখুন অথবা Settings থেকে আবার verification mail পাঠান।",
  "home.twoFaBanner": "অ্যাকাউন্ট সুরক্ষিত রাখুন: Settings থেকে two-factor authentication চালু করুন।",
  "settings.profile": "প্রোফাইল",
  "settings.displayName": "ডিসপ্লে নাম",
  "settings.saveName": "নাম সংরক্ষণ করুন",
  "settings.nameSaved": "প্রোফাইল আপডেট হয়েছে।",
  "support.filterAll": "সব",
  "support.filterOpen": "খোলা",
  "support.filterClosed": "বন্ধ",
  "apps.searchApps": "আপনার অ্যাপ খুঁজুন…",
  "apps.noMatch": "খোঁজার সাথে মিলে এমন অ্যাপ নেই।",
  "billing.printInvoice": "ইনভয়েস প্রিন্ট করুন",
  "stepup.hint": "নিরাপত্তার জন্য চালিয়ে যেতে আপনার বর্তমান পাসওয়ার্ড নিশ্চিত করুন।",
  "stepup.hintTotp": "নিরাপত্তার জন্য চালিয়ে যেতে আপনার বর্তমান পাসওয়ার্ড এবং authenticator (বা recovery) কোড নিশ্চিত করুন।",
  "stepup.password": "বর্তমান পাসওয়ার্ড",
  "stepup.code": "Authenticator কোড",
  "stepup.codePlaceholder": "6-সংখ্যার কোড বা recovery কোড",
  "stepup.required": "চালিয়ে যেতে আপনার বর্তমান পাসওয়ার্ড (এবং 2FA চালু থাকলে authenticator কোড) নিশ্চিত করুন। দুটোই যাচাই করে আবার চেষ্টা করুন।",
  "stepup.emailNotVerified": "আগে আপনার ইমেইল ঠিকানা যাচাই করুন (ইনবক্সে verification link দেখুন, অথবা Settings থেকে আবার পাঠান), তারপর আবার চেষ্টা করুন।",
  "stepup.adminInviteHint": "Admin দিলে আপনার VPS-এ host-level access পাওয়া যায়, তাই আপনার বর্তমান পাসওয়ার্ড (এবং 2FA চালু থাকলে authenticator কোড) নিশ্চিত করুন।",
  "settings.smtpSecretClearWarning": "সতর্কতা: পাসওয়ার্ড আবার না দিয়ে SMTP host বা username বদলালে নিরাপত্তার জন্য সংরক্ষিত পাসওয়ার্ড মুছে যাবে — সেভ করার আগে আবার পাসওয়ার্ড দিন।",
  "settings.s3SecretClearWarning": "সতর্কতা: secret key আবার না দিয়ে S3 endpoint বদলালে নিরাপত্তার জন্য সংরক্ষিত secret key মুছে যাবে — সেভ করার আগে আবার secret key দিন।",
  "settings.passwordKeysRevoked": "পাসওয়ার্ড বদলালে বা reset করলে আপনার সব API key-ও বাতিল হয়ে যাবে।",
  "home.loadError": "আপনার অ্যাপ ও কার্যকলাপ লোড করা যায়নি। আপনার ডেটা নিরাপদ আছে — এটি একটি সংযোগ সমস্যা।",
  "home.retry": "আবার চেষ্টা করুন",
  "common.copyFailed": "কপি ব্যর্থ হয়েছে — Done ক্লিক করার আগে উপরের লেখাটি select করে নিজে কপি করুন।",
  "settings.passwordChangedKeysRevoked": "পাসওয়ার্ড বদলানো হয়েছে। অন্য সব session sign out হয়েছে এবং সব API key বাতিল হয়েছে।",
};

const dictionaries: Record<Locale, Dict> = { en, bn };

export type Translate = (
  key: string,
  vars?: Record<string, string | number>,
) => string;

interface I18nContextValue {
  locale: Locale;
  setLocale: (locale: Locale) => void;
  t: Translate;
}

const I18nContext = createContext<I18nContextValue>({
  locale: "en",
  setLocale: () => undefined,
  t: (key) => en[key] ?? key,
});

export function LanguageProvider({ children }: { children: ReactNode }) {
  // Start as English everywhere (SSR + first paint), then apply the saved
  // locale after mount to avoid hydration mismatches.
  const [locale, setLocaleState] = useState<Locale>("en");

  useEffect(() => {
    try {
      const saved = window.localStorage.getItem(STORAGE_KEY);
      if (saved === "bn" || saved === "en") setLocaleState(saved);
    } catch {
      // localStorage unavailable (private mode etc.) — stay English.
    }
  }, []);

  useEffect(() => {
    document.documentElement.lang = locale === "bn" ? "bn" : "en";
  }, [locale]);

  const setLocale = useCallback((next: Locale) => {
    setLocaleState(next);
    try {
      window.localStorage.setItem(STORAGE_KEY, next);
    } catch {
      // Non-fatal: locale still applies for this session.
    }
  }, []);

  const t = useCallback<Translate>(
    (key, vars) => {
      let text = dictionaries[locale][key] ?? en[key] ?? key;
      if (vars) {
        for (const [name, value] of Object.entries(vars)) {
          text = text.replaceAll(`{${name}}`, String(value));
        }
      }
      return text;
    },
    [locale],
  );

  const value = useMemo(
    () => ({ locale, setLocale, t }),
    [locale, setLocale, t],
  );
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useT(): I18nContextValue {
  return useContext(I18nContext);
}

/** EN | বাংলা segmented toggle for the panel topbar / settings / docs. */
export function LanguageToggle({ className }: { className?: string }) {
  const { locale, setLocale, t } = useT();
  return (
    <div
      className={`lang-toggle${className ? ` ${className}` : ""}`}
      role="group"
      aria-label={t("lang.label")}
    >
      <button
        type="button"
        className={locale === "en" ? "lang-toggle-active" : undefined}
        aria-pressed={locale === "en"}
        onClick={() => setLocale("en")}
      >
        EN
      </button>
      <button
        type="button"
        className={locale === "bn" ? "lang-toggle-active" : undefined}
        aria-pressed={locale === "bn"}
        onClick={() => setLocale("bn")}
      >
        বাংলা
      </button>
    </div>
  );
}

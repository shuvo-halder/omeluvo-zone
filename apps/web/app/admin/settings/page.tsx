"use client";
import { useCallback, useEffect, useState } from "react";
import {
  ApiError,
  adminClearGateways,
  adminClearSMTP,
  adminGateways,
  adminUpdateGateways,
  adminSMTP,
  adminSettings,
  adminTestEmail,
  adminUpdateSMTP,
  adminUpdateSettings,
  type AdminGatewaysView,
  type AdminSMTPSettings,
} from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { useT } from "@/lib/i18n";
import { SkeletonRows, useConfirm, useToast } from "@/components/ui";

const SMTP_PRESETS = [
  { label: "Gmail", host: "smtp.gmail.com", port: 587 },
  { label: "Brevo", host: "smtp-relay.brevo.com", port: 587 },
  { label: "Resend", host: "smtp.resend.com", port: 465, user: "resend" },
] as const;

function SMTPSection() {
  const { t } = useT();
  const { user } = useAuth();
  const toast = useToast();
  const confirm = useConfirm();
  const [smtp, setSmtp] = useState<AdminSMTPSettings | null>(null);
  const [host, setHost] = useState("");
  const [port, setPort] = useState("587");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [from, setFrom] = useState("");
  const [testTo, setTestTo] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const apply = useCallback((s: AdminSMTPSettings) => {
    setSmtp(s);
    setHost(s.host);
    setPort(s.port ? String(s.port) : "587");
    setUsername(s.user);
    setFrom(s.from);
    setPassword("");
  }, []);

  useEffect(() => {
    adminSMTP()
      .then(apply)
      .catch((e) => setError(e instanceof ApiError ? e.message : "Could not load SMTP settings."));
  }, [apply]);

  useEffect(() => {
    if (user?.email && !testTo) setTestTo(user.email);
  }, [user, testTo]);

  const statusLine = !smtp
    ? "Loading…"
    : smtp.source === "db"
      ? `Configured from panel settings (${smtp.host}:${smtp.port}).`
      : smtp.source === "env"
        ? `Configured from server env (${smtp.host}:${smtp.port}). Saving here overrides env.`
        : "Not configured — verification, password reset and alert emails are not being sent.";

  return (
    <section className="card" style={{ marginTop: "1.25rem" }}>
      <h2>Email (SMTP)</h2>
      <p className="small muted">{statusLine}</p>
      <p className="alert" role="alert">{t("settings.smtpSecretClearWarning")}</p>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {notice ? <div className="alert alert-success" role="status">{notice}</div> : null}
      <p>
        {SMTP_PRESETS.map((p) => (
          <button
            key={p.label}
            type="button"
            className="btn btn-ghost btn-sm"
            style={{ marginRight: "0.5rem" }}
            onClick={() => {
              setHost(p.host);
              setPort(String(p.port));
              if ("user" in p && p.user) setUsername(p.user);
            }}
          >
            {p.label}
          </button>
        ))}
      </p>
      <form
        onSubmit={async (e) => {
          e.preventDefault();
          setBusy(true); setError(null); setNotice(null);
          try {
            const saved = await adminUpdateSMTP({
              host: host.trim(),
              port: Number(port),
              user: username.trim(),
              from: from.trim(),
              password: password || undefined,
            });
            apply(saved);
            setNotice("SMTP settings saved. Send a test email to verify."); toast("SMTP settings saved.");
          } catch (err) {
            setError(err instanceof ApiError ? err.message : "Save failed.");
          } finally { setBusy(false); }
        }}
      >
        <p><label>SMTP host<br />
          <input value={host} onChange={(e) => setHost(e.target.value)} placeholder="smtp.gmail.com" required style={{ width: "100%" }} /></label></p>
        <p><label>Port<br />
          <input value={port} onChange={(e) => setPort(e.target.value)} inputMode="numeric" required /></label></p>
        <p><label>Username<br />
          <input value={username} onChange={(e) => setUsername(e.target.value)} placeholder="you@gmail.com" autoComplete="off" style={{ width: "100%" }} /></label></p>
        <p><label>Password / app password<br />
          <input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder={smtp?.password_set ? "•••••• (saved — blank keeps it only if host/username unchanged)" : "App password"}
            autoComplete="new-password"
            style={{ width: "100%" }}
          /></label></p>
        <p><label>From email<br />
          <input value={from} onChange={(e) => setFrom(e.target.value)} placeholder="no-reply@omeluvo.online" style={{ width: "100%" }} /></label></p>
        <button type="submit" className="btn btn-primary btn-sm" disabled={busy}>Save SMTP settings</button>{" "}
        {smtp?.source === "db" ? (
          <button
            type="button"
            className="btn btn-danger btn-sm"
            disabled={busy}
            onClick={async () => {
              if (!(await confirm({ title: "Remove SMTP settings?", danger: true, confirmLabel: "Remove",
                message: "Panel SMTP settings will be deleted; server env (if any) takes over." }))) return;
              setBusy(true); setError(null); setNotice(null);
              try {
                apply(await adminClearSMTP());
                setNotice("Panel SMTP settings removed. Server env (if any) is used again.");
              } catch (err) {
                setError(err instanceof ApiError ? err.message : "Clear failed.");
              } finally { setBusy(false); }
            }}
          >
            Remove panel settings
          </button>
        ) : null}
      </form>
      <p className="small muted">
        Gmail: use an App Password (not your account password) — create one at{" "}
        <a href="https://myaccount.google.com/apppasswords" target="_blank" rel="noreferrer">
          myaccount.google.com/apppasswords
        </a>{" "}
        (2-Step Verification must be on), host <code>smtp.gmail.com</code>, port 587,
        username and From = your Gmail address. The password is stored encrypted and never shown again.
      </p>
      <hr />
      <p><label>Send test email to<br />
        <input value={testTo} onChange={(e) => setTestTo(e.target.value)} style={{ width: "100%" }} /></label></p>
      <button
        type="button"
        className="btn btn-ghost btn-sm"
        disabled={busy || !testTo.trim()}
        onClick={async () => {
          setBusy(true); setError(null); setNotice(null);
          try {
            const r = await adminTestEmail(testTo.trim());
            setNotice(`Test email sent to ${r.to ?? testTo.trim()}. Check the inbox (and spam folder).`); toast("Test email sent.");
          } catch (err) {
            setError(err instanceof ApiError ? err.message : "Test email failed.");
          } finally { setBusy(false); }
        }}
      >
        Send test email
      </button>
    </section>
  );
}

const GATEWAY_FIELDS: Record<string, Array<{ key: string; label: string; secret?: boolean; textarea?: boolean; options?: string[] }>> = {
  stripe: [
    { key: "stripe_secret_key", label: "Secret key", secret: true },
    { key: "stripe_webhook_secret", label: "Webhook secret", secret: true },
  ],
  bkash: [
    { key: "bkash_username", label: "Username" },
    { key: "bkash_password", label: "Password", secret: true },
    { key: "bkash_app_key", label: "App key" },
    { key: "bkash_app_secret", label: "App secret", secret: true },
    { key: "bkash_base_url", label: "Base URL (blank = env/default)" },
  ],
  nagad: [
    { key: "nagad_merchant_id", label: "Merchant ID" },
    { key: "nagad_public_key_pem", label: "Nagad public key PEM", secret: true, textarea: true },
    { key: "nagad_private_key_pem", label: "Merchant private key PEM", secret: true, textarea: true },
    { key: "nagad_base_url", label: "Base URL (blank = env/default)" },
  ],
  lemonsqueezy: [
    { key: "lemonsqueezy_api_key", label: "API key", secret: true },
    { key: "lemonsqueezy_store_id", label: "Store ID" },
    { key: "lemonsqueezy_variant_pro", label: "Variant ID (Pro)" },
    { key: "lemonsqueezy_variant_team", label: "Variant ID (Team)" },
    { key: "lemonsqueezy_webhook_secret", label: "Webhook secret", secret: true },
  ],
  paddle: [
    { key: "paddle_api_key", label: "API key", secret: true },
    { key: "paddle_price_pro", label: "Price ID (Pro)" },
    { key: "paddle_price_team", label: "Price ID (Team)" },
    { key: "paddle_webhook_secret", label: "Webhook secret", secret: true },
    { key: "paddle_env", label: "Environment", options: ["sandbox", "production"] },
  ],
};

function GatewaysSection() {
  const toast = useToast();
  const confirm = useConfirm();
  const [view, setView] = useState<AdminGatewaysView | null>(null);
  const [values, setValues] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const apply = useCallback((v: AdminGatewaysView) => {
    setView(v);
    const next: Record<string, string> = {};
    for (const g of v.gateways) {
      for (const f of GATEWAY_FIELDS[g.name] ?? []) {
        if (!f.secret) next[f.key] = String(g.fields[f.key] ?? "");
        else next[f.key] = "";
      }
    }
    setValues(next);
  }, []);

  useEffect(() => {
    adminGateways().then(apply)
      .catch((e) => setError(e instanceof ApiError ? e.message : "Could not load gateway settings."));
  }, [apply]);

  return (
    <section className="card" style={{ marginTop: "1.25rem" }}>
      <h2>Payment gateways</h2>
      <p className="small muted">
        Configure merchant credentials here — panel settings override server env per field and apply
        immediately (no restart). Secrets are stored encrypted and never shown again; leave a secret
        blank to keep the saved one.
      </p>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {view === null ? <SkeletonRows /> : (
        <form onSubmit={async (e) => {
          e.preventDefault();
          if (busy) return; setBusy(true); setError(null);
          try {
            apply(await adminUpdateGateways(values));
            toast("Gateway settings saved.");
          } catch (err) {
            setError(err instanceof ApiError ? err.message : "Save failed.");
          } finally { setBusy(false); }
        }}>
          {view.gateways.map((g) => (
            <fieldset key={g.name} style={{ border: "1px solid var(--border)", borderRadius: 8, margin: "0 0 1rem", padding: "0.75rem 1rem" }}>
              <legend style={{ padding: "0 0.4rem" }}>
                <strong style={{ textTransform: "capitalize" }}>{g.name}</strong>{" "}
                <span className={g.configured ? "badge badge-online" : "badge badge-muted"}>
                  {g.configured ? "configured" : "not configured"}
                </span>{" "}
                <span className="small muted">{g.currency} · source: {g.source === "db" ? "panel" : g.source}</span>
              </legend>
              {(GATEWAY_FIELDS[g.name] ?? []).map((f) => (
                <p key={f.key}><label>{f.label}<br />
                  {f.options ? (
                    <select value={values[f.key] || "sandbox"}
                      onChange={(e) => setValues({ ...values, [f.key]: e.target.value })}>
                      {f.options.map((o) => <option key={o} value={o}>{o}</option>)}
                    </select>
                  ) : f.textarea ? (
                    <textarea rows={4} value={values[f.key] ?? ""} autoComplete="off"
                      placeholder={g.fields[f.key + "_set"] ? "•••••• (saved — blank keeps it)" : "-----BEGIN ...-----"}
                      onChange={(e) => setValues({ ...values, [f.key]: e.target.value })}
                      style={{ width: "100%" }} />
                  ) : (
                    <input type={f.secret ? "password" : "text"} value={values[f.key] ?? ""}
                      autoComplete={f.secret ? "new-password" : "off"}
                      placeholder={f.secret && g.fields[f.key + "_set"] ? "•••••• (saved — blank keeps it)" : ""}
                      onChange={(e) => setValues({ ...values, [f.key]: e.target.value })}
                      style={{ width: "100%" }} />
                  )}
                </label></p>
              ))}
            </fieldset>
          ))}
          <button type="submit" className="btn btn-primary btn-sm" disabled={busy}>Save gateway settings</button>{" "}
          {view.has_panel ? (
            <button type="button" className="btn btn-danger btn-sm" disabled={busy} onClick={async () => {
              if (!(await confirm({ title: "Remove gateway settings?", danger: true, confirmLabel: "Remove",
                message: "All panel gateway credentials will be deleted; server env (if any) takes over." }))) return;
              setBusy(true); setError(null);
              try { apply(await adminClearGateways()); toast("Panel gateway settings removed."); }
              catch (err) { setError(err instanceof ApiError ? err.message : "Clear failed."); }
              finally { setBusy(false); }
            }}>Remove panel settings</button>
          ) : null}
          <h3>Webhook URLs (register these)</h3>
          <dl className="kv-grid">
            {Object.entries(view.webhook_urls).map(([k, v]) => (
              <span key={k} style={{ display: "contents" }}>
                <dt className="mono">{k}</dt><dd className="mono small">{v}</dd>
              </span>
            ))}
          </dl>
          <p className="small muted">Setup steps: docs/PHASE4.md in the repo.</p>
        </form>
      )}
    </section>
  );
}

export default function AdminSettingsPage() {
  const toast = useToast();
  const [settings, setSettings] = useState<Record<string, any> | null>(null);
  const [siteName, setSiteName] = useState("");
  const [banner, setBanner] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const load = useCallback(async () => {
    try {
      const s = await adminSettings();
      setSettings(s); setSiteName(s.site_name ?? ""); setBanner(s.announcement_banner ?? "");
    } catch (e) { setError(e instanceof ApiError ? e.message : "Could not load settings."); }
  }, []);
  useEffect(() => { void load(); }, [load]);
  return (
    <>
      <div className="page-head"><h1>System Settings</h1>
        <p>SMTP and payment gateways are configurable below (panel settings override env); banner/site name are editable.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {notice ? <div className="alert alert-success" role="status">{notice}</div> : null}
      <section className="card"><h2>Panel</h2>
        <form onSubmit={async (e) => {
          e.preventDefault();
          try {
            setSettings(await adminUpdateSettings({ site_name: siteName, announcement_banner: banner }));
            setNotice("Settings saved."); toast("Settings saved.");
          } catch (err) { setError(err instanceof ApiError ? err.message : "Save failed."); }
        }}>
          <p><label>Site name<br /><input value={siteName} onChange={(e) => setSiteName(e.target.value)} /></label></p>
          <p><label>Announcement banner (customer panel)<br />
            <input value={banner} onChange={(e) => setBanner(e.target.value)} style={{ width: "100%" }} /></label></p>
          <button type="submit" className="btn btn-primary btn-sm">Save</button>
        </form>
      </section>
      <SMTPSection />
      <GatewaysSection />
      {settings === null ? <section className="card" style={{ marginTop: "1.25rem" }}><SkeletonRows /></section> : (
        <>
        <section className="card" style={{ marginTop: "1.25rem" }}>
          <h2>System</h2>
          <dl className="kv-grid">
            <dt>Panel version</dt><dd className="mono">{settings.system?.version ?? "—"}</dd>
            <dt>Environment</dt><dd>{settings.app_env}</dd>
            <dt>API uptime</dt><dd>{settings.system ? `${Math.floor(settings.system.uptime_seconds / 3600)}h ${Math.floor((settings.system.uptime_seconds % 3600) / 60)}m` : "—"}</dd>
            <dt>Database</dt><dd><span className={settings.system?.database === "ok" ? "badge badge-online" : "badge badge-error"}>{settings.system?.database ?? "unknown"}</span></dd>
            <dt>Agent mTLS</dt><dd><span className={settings.system?.mtls_issuance ? "badge badge-online" : "badge badge-muted"}>{settings.system?.mtls_issuance ? "on" : "off"}</span></dd>
            <dt>SMTP</dt><dd><span className={settings.system?.smtp_configured ? "badge badge-online" : "badge badge-error"}>{settings.system?.smtp_configured ? "configured" : "not configured"}</span></dd>
            <dt>Latest agent</dt><dd className="mono">{settings.system?.agent_latest_version || "not set (AGENT_LATEST_VERSION)"}</dd>
          </dl>
        </section>
        </>
      )}
    </>
  );
}

"use client";
import { useCallback, useEffect, useState } from "react";
import {
  ApiError,
  adminClearSMTP,
  adminSMTP,
  adminSettings,
  adminTestEmail,
  adminUpdateSMTP,
  adminUpdateSettings,
  type AdminSMTPSettings,
} from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { SkeletonRows, useConfirm, useToast } from "@/components/ui";

const SMTP_PRESETS = [
  { label: "Gmail", host: "smtp.gmail.com", port: 587 },
  { label: "Brevo", host: "smtp-relay.brevo.com", port: 587 },
  { label: "Resend", host: "smtp.resend.com", port: 465, user: "resend" },
] as const;

function SMTPSection() {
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
            placeholder={smtp?.password_set ? "•••••• (saved — blank keeps it)" : "App password"}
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
        <p>Email (SMTP) is editable below; gateway credentials live in server env (masked here); banner/site name are editable.</p></div>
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
        <section className="card" style={{ marginTop: "1.25rem" }}>
          <h2>Payment gateways (env-configured)</h2>
          <div className="table-wrap"><table>
            <thead><tr><th>Gateway</th><th>Currency</th><th>Status</th></tr></thead>
            <tbody>{(settings.gateways ?? []).map((g: any) => (
              <tr key={g.name}><td>{g.name}</td><td>{g.currency || "BDT/USD"}</td>
                <td><span className={g.configured ? "badge badge-online" : "badge badge-muted"}>{g.configured ? "configured" : "not configured"}</span></td></tr>
            ))}</tbody>
          </table></div>
          <h3>Masked credentials</h3>
          <dl className="kv-grid">
            {Object.entries(settings.gateway_config_masked ?? {}).map(([k, v]) => (
              <span key={k} style={{ display: "contents" }}>
                <dt className="mono">{k}</dt><dd className="mono">{String(v) || "—"}</dd>
              </span>
            ))}
          </dl>
          <h3>Webhook URLs (register these)</h3>
          <dl className="kv-grid">
            {Object.entries(settings.webhook_urls ?? {}).map(([k, v]) => (
              <span key={k} style={{ display: "contents" }}>
                <dt className="mono">{k}</dt><dd className="mono small">{String(v)}</dd>
              </span>
            ))}
          </dl>
          <p className="small muted">Setup steps: docs/PHASE4.md in the repo.</p>
        </section>
        </>
      )}
    </>
  );
}

"use client";

/** Phase 3 settings: S3 backup target + Telegram/email alerts. */

import { useEffect, useState, type FormEvent } from "react";
import {
  ApiError,
  formatDateTime,
  getAlertSettings,
  getStorageSettings,
  listAlerts,
  putAlertSettings,
  putStorageSettings,
  testAlert,
  type AlertItem,
} from "@/lib/api";
import { useT } from "@/lib/i18n";

export default function SettingsPhase3() {
  const { t } = useT();
  const [storage, setStorage] = useState({
    s3_endpoint: "", s3_bucket: "", s3_region: "us-east-1",
    s3_access_key: "", s3_secret_key: "", secretSet: false,
  });
  const [alertsForm, setAlertsForm] = useState({
    telegram_bot_token: "", telegram_chat_id: "", email: "",
    enabled: true, tokenSet: false, smtp: false,
  });
  const [alerts, setAlerts] = useState<AlertItem[]>([]);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busyStorage, setBusyStorage] = useState(false);
  const [busyAlerts, setBusyAlerts] = useState(false);
  const [busyTest, setBusyTest] = useState(false);

  useEffect(() => {
    void (async () => {
      try {
        const [s, a, list] = await Promise.all([
          getStorageSettings(), getAlertSettings(), listAlerts(),
        ]);
        setStorage((prev) => ({
          ...prev,
          s3_endpoint: s.storage.s3_endpoint,
          s3_bucket: s.storage.s3_bucket,
          s3_region: s.storage.s3_region || "us-east-1",
          s3_access_key: s.storage.s3_access_key,
          secretSet: s.storage.s3_secret_set,
        }));
        setAlertsForm((prev) => ({
          ...prev,
          telegram_chat_id: a.alerts.telegram_chat_id,
          email: a.alerts.email,
          enabled: a.alerts.enabled,
          tokenSet: a.alerts.telegram_token_set,
          smtp: a.alerts.smtp_configured,
        }));
        setAlerts(list.alerts ?? []);
      } catch {
        /* settings are optional */
      }
    })();
  }, []);

  async function saveStorage(e: FormEvent) {
    e.preventDefault();
    if (busyStorage) return;
    setBusyStorage(true);
    setError(null);
    try {
      await putStorageSettings({
        s3_endpoint: storage.s3_endpoint, s3_bucket: storage.s3_bucket,
        s3_region: storage.s3_region, s3_access_key: storage.s3_access_key,
        s3_secret_key: storage.s3_secret_key,
      });
      setNotice("Backup storage saved.");
      setStorage((p) => ({ ...p, s3_secret_key: "", secretSet: p.secretSet || Boolean(p.s3_secret_key) }));
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Save failed.");
    } finally {
      setBusyStorage(false);
    }
  }

  async function saveAlerts(e: FormEvent) {
    e.preventDefault();
    if (busyAlerts) return;
    setBusyAlerts(true);
    setError(null);
    try {
      await putAlertSettings({
        telegram_bot_token: alertsForm.telegram_bot_token,
        telegram_chat_id: alertsForm.telegram_chat_id,
        email: alertsForm.email,
        enabled: alertsForm.enabled,
      });
      setNotice("Alert settings saved.");
      setAlertsForm((p) => ({ ...p, telegram_bot_token: "", tokenSet: p.tokenSet || Boolean(p.telegram_bot_token) }));
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Save failed.");
    } finally {
      setBusyAlerts(false);
    }
  }

  async function onTest() {
    if (busyTest) return;
    setBusyTest(true);
    setError(null);
    try {
      const res = await testAlert();
      setNotice(
        res.alert.status === "sent"
          ? `Test alert sent via ${res.alert.delivered_via}.`
          : "Test alert queued — no delivery channel is configured/working yet (check Telegram token/chat or SMTP).",
      );
      const list = await listAlerts();
      setAlerts(list.alerts ?? []);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Test alert failed.");
    } finally {
      setBusyTest(false);
    }
  }

  return (
    <>
      {notice ? <div className="alert alert-success">{notice}</div> : null}
      {error ? <div className="alert alert-error">{error}</div> : null}

      <section className="card">
        <h2>Backup storage (S3)</h2>
        <p className="muted small">
          Your own S3-compatible bucket (AWS, Cloudflare R2, Backblaze, MinIO…).
          The secret key is encrypted at rest and never shown again.
        </p>
        <p className="alert" role="alert">{t("settings.s3SecretClearWarning")}</p>
        <form className="form" onSubmit={saveStorage}>
          <input className="input mono" placeholder="Endpoint e.g. https://<account>.r2.cloudflarestorage.com"
            value={storage.s3_endpoint}
            onChange={(e) => setStorage({ ...storage, s3_endpoint: e.target.value })} />
          <div className="actions-row">
            <input className="input" placeholder="Bucket" value={storage.s3_bucket}
              onChange={(e) => setStorage({ ...storage, s3_bucket: e.target.value })} />
            <input className="input" placeholder="Region" value={storage.s3_region}
              onChange={(e) => setStorage({ ...storage, s3_region: e.target.value })} style={{ maxWidth: 160 }} />
          </div>
          <input className="input mono" placeholder="Access key" value={storage.s3_access_key}
            onChange={(e) => setStorage({ ...storage, s3_access_key: e.target.value })} />
          <input className="input mono" type="password"
            placeholder={storage.secretSet ? "Secret key (saved — blank keeps it only if endpoint unchanged)" : "Secret key"}
            value={storage.s3_secret_key}
            onChange={(e) => setStorage({ ...storage, s3_secret_key: e.target.value })} />
          <button type="submit" className="btn btn-primary btn-sm" disabled={busyStorage}>{busyStorage ? "Saving…" : "Save storage"}</button>
        </form>
      </section>

      <section className="card">
        <h2>Alerts</h2>
        <p className="muted small">
          Get notified when a VPS goes offline, disk passes 85%, CPU/memory stay
          above 90%, or an app goes down. Telegram: create a bot with
          @BotFather, message it once, then paste the bot token and your chat ID.
          {alertsForm.smtp ? "" : " Email delivery needs SMTP configured on the panel server."}
        </p>
        <form className="form" onSubmit={saveAlerts}>
          <input className="input mono" type="password"
            placeholder={alertsForm.tokenSet ? "Telegram bot token (saved — leave blank to keep)" : "Telegram bot token"}
            value={alertsForm.telegram_bot_token}
            onChange={(e) => setAlertsForm({ ...alertsForm, telegram_bot_token: e.target.value })} />
          <div className="actions-row">
            <input className="input mono" placeholder="Telegram chat ID" value={alertsForm.telegram_chat_id}
              onChange={(e) => setAlertsForm({ ...alertsForm, telegram_chat_id: e.target.value })} />
            <input className="input" placeholder="Alert email" value={alertsForm.email}
              onChange={(e) => setAlertsForm({ ...alertsForm, email: e.target.value })} />
          </div>
          <label className="toggle-row">
            <input type="checkbox" checked={alertsForm.enabled}
              onChange={(e) => setAlertsForm({ ...alertsForm, enabled: e.target.checked })} />
            Alerts enabled
          </label>
          <div className="actions-row">
            <button type="submit" className="btn btn-primary btn-sm" disabled={busyAlerts}>{busyAlerts ? "Saving…" : "Save alerts"}</button>
            <button type="button" className="btn btn-ghost btn-sm" disabled={busyTest} onClick={() => void onTest()}>
              {busyTest ? "Sending…" : "Send test alert"}
            </button>
          </div>
        </form>
        {alerts.length > 0 ? (
          <div style={{ marginTop: "1rem" }}>
            <h3>Recent alerts</h3>
            {alerts.slice(0, 10).map((a) => (
              <p key={a.id} className="small">
                <span className="badge badge-muted">{a.kind}</span> {a.message}{" "}
                <span className="muted">
                  {a.status}{a.delivered_via ? ` via ${a.delivered_via}` : ""} · {formatDateTime(a.created_at)}
                </span>
              </p>
            ))}
          </div>
        ) : null}
      </section>
    </>
  );
}

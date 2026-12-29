"use client";

/** Developer settings: personal API keys + outbound webhooks. */

import { useCallback, useEffect, useState } from "react";
import {
  ApiError,
  createApiKey,
  createWebhook,
  deleteWebhook,
  listApiKeys,
  listWebhookDeliveries,
  listWebhooks,
  revokeApiKey,
  twoFactorStatus,
  rotateWebhookSecret,
  testWebhook,
  updateWebhook,
  type ApiKeyInfo,
  type WebhookDeliveryInfo,
  type WebhookInfo,
} from "@/lib/api";
import { useT } from "@/lib/i18n";
import StepUpFields, { emptyStepUp, stepUpErrText } from "@/components/StepUpFields";

function CopyOnce({ label, value, onDone }: { label: string; value: string; onDone: () => void }) {
  const { t } = useT();
  const [copied, setCopied] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);
  return (
    <div className="alert" role="status">
      <p>
        <strong>{label}</strong> — copy it now, it will not be shown again.
      </p>
      <p className="mono" style={{ wordBreak: "break-all" }}>{value}</p>
      <button
        type="button"
        className="btn btn-ghost"
        onClick={() => {
          void (async () => {
            try {
              if (!navigator.clipboard?.writeText) throw new Error("clipboard unavailable");
              await navigator.clipboard.writeText(value);
              setCopied(true);
              setCopyFailed(false);
            } catch {
              setCopied(false);
              setCopyFailed(true);
            }
          })();
        }}
      >
        {copied ? "Copied" : "Copy"}
      </button>{" "}
      <button type="button" className="btn btn-ghost" onClick={onDone}>
        Done
      </button>
      {copyFailed ? <p className="small" role="alert">{t("common.copyFailed")}</p> : null}
    </div>
  );
}

export default function DeveloperSettings() {
  const { t } = useT();
  const errText = (err: unknown) => stepUpErrText(err, t);
  const [totpEnabled, setTotpEnabled] = useState(false);
  const [keyStepUp, setKeyStepUp] = useState(emptyStepUp);
  const [keys, setKeys] = useState<ApiKeyInfo[]>([]);
  const [hooks, setHooks] = useState<WebhookInfo[]>([]);
  const [allEvents, setAllEvents] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const [keyName, setKeyName] = useState("");
  const [keyScopes, setKeyScopes] = useState<"read" | "write">("read");
  const [keyExpiry, setKeyExpiry] = useState("");
  const [newKey, setNewKey] = useState<string | null>(null);

  const [hookURL, setHookURL] = useState("");
  const [hookEvents, setHookEvents] = useState<string[]>([]);
  const [newSecret, setNewSecret] = useState<string | null>(null);
  const [deliveries, setDeliveries] = useState<Record<string, WebhookDeliveryInfo[]>>({});

  const refresh = useCallback(async () => {
    try {
      const [k, w, tf] = await Promise.all([listApiKeys(), listWebhooks(), twoFactorStatus().catch(() => null)]);
      setTotpEnabled(Boolean(tf?.enabled));
      setKeys(k.api_keys);
      setHooks(w.webhooks);
      setAllEvents(w.events);
    } catch (err) {
      setError(errText(err));
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  async function run(fn: () => Promise<void>) {
    setError(null);
    setNotice(null);
    setBusy(true);
    try {
      await fn();
    } catch (err) {
      setError(errText(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <section className="card">
        <h2>API keys</h2>
        <p className="muted">
          Personal keys for automating your VPS and apps. Send as{" "}
          <span className="mono">Authorization: Bearer oz_live_…</span>. Read keys can
          only GET; write keys cannot change password/2FA, pay, or manage keys.
        </p>
        {error && <p className="alert alert-error" role="alert">{error}</p>}
        {notice && <p className="alert" role="status">{notice}</p>}
        {newKey && (
          <CopyOnce label="New API key" value={newKey} onDone={() => setNewKey(null)} />
        )}
        <div className="form-row">
          <input
            className="input"
            value={keyName}
            onChange={(e) => setKeyName(e.target.value)}
            placeholder="Key name (e.g. CI deploy)"
            maxLength={64}
          />
          <select className="input" value={keyScopes} onChange={(e) => setKeyScopes(e.target.value as "read" | "write")}>
            <option value="read">Read only</option>
            <option value="write">Read + write</option>
          </select>
          <select className="input" value={keyExpiry} onChange={(e) => setKeyExpiry(e.target.value)}>
            <option value="">No expiry</option>
            <option value="30d">30 days</option>
            <option value="90d">90 days</option>
            <option value="365d">1 year</option>
          </select>
          <button
            type="button"
            className="btn btn-primary"
            disabled={busy || !keyName.trim() || !keyStepUp.password}
            onClick={() =>
              run(async () => {
                const res = await createApiKey({
                  name: keyName.trim(),
                  scopes: keyScopes,
                  expires_in: keyExpiry || undefined,
                }, keyStepUp);
                setNewKey(res.api_key.key ?? null);
                setKeyName("");
                setKeyStepUp(emptyStepUp);
                await refresh();
              })
            }
          >
            Create API key
          </button>
        </div>
        <div className="form">
          <StepUpFields idPrefix="apikey" value={keyStepUp} onChange={setKeyStepUp}
            totpEnabled={totpEnabled}
            hint={totpEnabled ? t("stepup.hintTotp") : undefined} />
        </div>
        {keys.length === 0 ? (
          <p className="muted">No API keys yet.</p>
        ) : (
          <table >
            <thead>
              <tr><th>Name</th><th>Key</th><th>Scope</th><th>Last used</th><th>Expires</th><th /></tr>
            </thead>
            <tbody>
              {keys.map((k) => (
                <tr key={k.id}>
                  <td>{k.name}{k.revoked && <span className="badge badge-muted"> revoked</span>}</td>
                  <td className="mono">{k.prefix}…</td>
                  <td>{k.scopes}</td>
                  <td>{k.last_used_at ? new Date(k.last_used_at).toLocaleString() : "never"}</td>
                  <td>{k.expires_at ? new Date(k.expires_at).toLocaleDateString() : "—"}</td>
                  <td>
                    {!k.revoked && (
                      <button
                        type="button"
                        className="btn btn-ghost"
                        disabled={busy}
                        onClick={() =>
                          run(async () => {
                            await revokeApiKey(k.id);
                            setNotice("API key revoked.");
                            await refresh();
                          })
                        }
                      >
                        Revoke
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>

      <section className="card">
        <h2>Webhooks</h2>
        <p className="muted">
          We POST signed JSON events to your https endpoint. Verify{" "}
          <span className="mono">X-Omeluvo-Signature: sha256=&lt;hmac&gt;</span> with your
          signing secret. Failed deliveries retry after 1m, 5m and 30m.
        </p>
        {newSecret && (
          <CopyOnce label="Webhook signing secret" value={newSecret} onDone={() => setNewSecret(null)} />
        )}
        <div className="form-row">
          <input
            className="input"
            value={hookURL}
            onChange={(e) => setHookURL(e.target.value)}
            placeholder="https://example.com/hooks/omeluvo"
            style={{ minWidth: 280 }}
          />
          <button
            type="button"
            className="btn btn-primary"
            disabled={busy || !hookURL.trim() || hookEvents.length === 0}
            onClick={() =>
              run(async () => {
                const res = await createWebhook({ url: hookURL.trim(), events: hookEvents });
                setNewSecret(res.webhook.secret ?? null);
                setHookURL("");
                setHookEvents([]);
                await refresh();
              })
            }
          >
            Add webhook
          </button>
        </div>
        <div className="form-row" style={{ flexWrap: "wrap", gap: 12 }}>
          {allEvents.map((ev) => (
            <label key={ev} className="mono" style={{ fontSize: 13 }}>
              <input
                type="checkbox"
                checked={hookEvents.includes(ev)}
                onChange={(e) =>
                  setHookEvents((prev) =>
                    e.target.checked ? [...prev, ev] : prev.filter((x) => x !== ev),
                  )
                }
              />{" "}
              {ev}
            </label>
          ))}
        </div>
        {hooks.length === 0 ? (
          <p className="muted">No webhooks yet.</p>
        ) : (
          hooks.map((w) => (
            <div key={w.id} style={{ borderTop: "1px solid var(--border, #223)", paddingTop: 10, marginTop: 10 }}>
              <p className="mono" style={{ wordBreak: "break-all" }}>
                {w.url}{" "}
                <span className="badge">{w.enabled ? "enabled" : "disabled"}</span>
              </p>
              <p className="muted mono" style={{ fontSize: 13 }}>{w.events.join(", ")}</p>
              <div className="form-row">
                <button
                  type="button" className="btn btn-ghost" disabled={busy}
                  onClick={() =>
                    run(async () => {
                      const res = await testWebhook(w.id);
                      setNotice(`Test delivery: ${res.delivery.status} (HTTP ${res.delivery.response_code || "—"})`);
                      const d = await listWebhookDeliveries(w.id);
                      setDeliveries((prev) => ({ ...prev, [w.id]: d.deliveries }));
                    })
                  }
                >
                  Send test
                </button>
                <button
                  type="button" className="btn btn-ghost" disabled={busy}
                  onClick={() =>
                    run(async () => {
                      await updateWebhook(w.id, { enabled: !w.enabled });
                      await refresh();
                    })
                  }
                >
                  {w.enabled ? "Disable" : "Enable"}
                </button>
                <button
                  type="button" className="btn btn-ghost" disabled={busy}
                  onClick={() =>
                    run(async () => {
                      const res = await rotateWebhookSecret(w.id);
                      setNewSecret(res.webhook.secret ?? null);
                    })
                  }
                >
                  Rotate secret
                </button>
                <button
                  type="button" className="btn btn-ghost" disabled={busy}
                  onClick={() =>
                    run(async () => {
                      const d = await listWebhookDeliveries(w.id);
                      setDeliveries((prev) => ({ ...prev, [w.id]: d.deliveries }));
                    })
                  }
                >
                  Deliveries
                </button>
                <button
                  type="button" className="btn btn-ghost" disabled={busy}
                  onClick={() =>
                    run(async () => {
                      await deleteWebhook(w.id);
                      setNotice("Webhook deleted.");
                      await refresh();
                    })
                  }
                >
                  Delete
                </button>
              </div>
              {deliveries[w.id] && (
                <table >
                  <thead>
                    <tr><th>Event</th><th>Status</th><th>HTTP</th><th>Attempts</th><th>When</th></tr>
                  </thead>
                  <tbody>
                    {deliveries[w.id].map((d) => (
                      <tr key={d.id}>
                        <td className="mono">{d.event}</td>
                        <td>{d.status}</td>
                        <td>{d.response_code || "—"}</td>
                        <td>{d.attempts}</td>
                        <td>{new Date(d.created_at).toLocaleString()}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </div>
          ))
        )}
      </section>
    </>
  );
}

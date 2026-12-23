"use client";

/** Phase 5 account security: email verification, TOTP 2FA, sessions. */

import { useCallback, useEffect, useState } from "react";
import {
  ApiError,
  changePassword,
  listSessions,
  resendVerification,
  revokeSession,
  twoFactorDisable,
  twoFactorEnroll,
  twoFactorStatus,
  twoFactorVerify,
  type PanelSession,
  type TwoFactorStatus,
} from "@/lib/api";

function errText(err: unknown): string {
  return err instanceof ApiError ? err.message : "Something went wrong. Please try again.";
}

export default function SecuritySettings() {
  const [status, setStatus] = useState<TwoFactorStatus | null>(null);
  const [sessions, setSessions] = useState<PanelSession[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [enrollSecret, setEnrollSecret] = useState<string | null>(null);
  const [otpauth, setOtpauth] = useState<string | null>(null);
  const [code, setCode] = useState("");
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [disablePassword, setDisablePassword] = useState("");
  const [disableCode, setDisableCode] = useState("");
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [changeCode, setChangeCode] = useState("");
  const [busy, setBusy] = useState(false);

  const refresh = useCallback(async () => {
    try {
      const [s, sess] = await Promise.all([twoFactorStatus(), listSessions()]);
      setStatus(s);
      setSessions(sess.sessions.filter((x) => !x.revoked && !x.expired));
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
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {notice ? <div className="alert" role="status">{notice}</div> : null}

      <section className="card">
        <h2>Email verification</h2>
        {status?.email_verified ? (
          <p className="muted">Your email address is verified.</p>
        ) : (
          <>
            <p className="muted">
              Your email is not verified yet. Verification protects account
              recovery and billing notices.
            </p>
            <button
              type="button"
              className="btn btn-ghost"
              disabled={busy}
              onClick={() => run(async () => {
                await resendVerification();
                setNotice("Verification email sent. Check your inbox.");
              })}
            >
              Resend verification email
            </button>
          </>
        )}
      </section>

      <section className="card">
        <h2>
          Two-factor authentication{" "}
          <span className="badge">{status?.enabled ? "on" : "off"}</span>
        </h2>
        {status?.enabled ? (
          <>
            <p className="muted">
              Authenticator 2FA is on. {status.recovery_codes_left} recovery
              code(s) left. To disable, confirm your password and a current
              authenticator code.
            </p>
            <div className="form">
              <div className="field">
                <label htmlFor="disable-password">Password</label>
                <input id="disable-password" className="input" type="password"
                  autoComplete="current-password" value={disablePassword}
                  onChange={(e) => setDisablePassword(e.target.value)} />
              </div>
              <div className="field">
                <label htmlFor="disable-code">Authenticator code</label>
                <input id="disable-code" className="input" type="text"
                  inputMode="numeric" autoComplete="one-time-code" value={disableCode}
                  onChange={(e) => setDisableCode(e.target.value)} placeholder="6-digit code" />
              </div>
              <button type="button" className="btn btn-danger" disabled={busy}
                onClick={() => run(async () => {
                  await twoFactorDisable(disablePassword, disableCode.trim());
                  setDisablePassword(""); setDisableCode("");
                  setNotice("Two-factor authentication disabled.");
                  await refresh();
                })}>
                Disable 2FA
              </button>
            </div>
          </>
        ) : enrollSecret ? (
          <>
            <p className="muted">
              Add this secret to your authenticator app (Google Authenticator,
              Authy, 1Password), then enter the 6-digit code it shows.
            </p>
            <p className="mono">{enrollSecret}</p>
            {otpauth ? <p className="small muted mono">{otpauth}</p> : null}
            <div className="form">
              <div className="field">
                <label htmlFor="enroll-code">Authenticator code</label>
                <input id="enroll-code" className="input" type="text"
                  inputMode="numeric" autoComplete="one-time-code" value={code}
                  onChange={(e) => setCode(e.target.value)} placeholder="6-digit code" />
              </div>
              <button type="button" className="btn btn-primary" disabled={busy}
                onClick={() => run(async () => {
                  const result = await twoFactorVerify(code.trim());
                  setRecoveryCodes(result.recovery_codes);
                  setEnrollSecret(null); setOtpauth(null); setCode("");
                  await refresh();
                })}>
                Confirm and enable 2FA
              </button>
            </div>
          </>
        ) : (
          <>
            <p className="muted">
              Protect your panel login with an authenticator app. You will
              also get one-time recovery codes.
            </p>
            <button type="button" className="btn btn-primary" disabled={busy}
              onClick={() => run(async () => {
                const result = await twoFactorEnroll();
                setEnrollSecret(result.secret);
                setOtpauth(result.otpauth_url);
              })}>
              Enable 2FA
            </button>
          </>
        )}
        {recoveryCodes ? (
          <div className="alert" role="status">
            <p><strong>Save these recovery codes now.</strong> Each works once if you lose your authenticator. They will not be shown again.</p>
            <pre className="mono">{recoveryCodes.join("\n")}</pre>
            <button type="button" className="btn btn-ghost btn-sm"
              onClick={() => setRecoveryCodes(null)}>
              I saved them
            </button>
          </div>
        ) : null}
      </section>

      <section className="card">
        <h2>Change password</h2>
        <p className="muted">
          At least 10 characters with letters and numbers. Changing your
          password signs out every other session; this one stays logged in.
          {status?.enabled
            ? " Two-factor authentication is on, so a current authenticator (or recovery) code is required."
            : ""}
        </p>
        <div className="form">
          <div className="field">
            <label htmlFor="current-password">Current password</label>
            <input id="current-password" className="input" type="password"
              autoComplete="current-password" value={currentPassword}
              onChange={(e) => setCurrentPassword(e.target.value)} />
          </div>
          <div className="field">
            <label htmlFor="new-password">New password</label>
            <input id="new-password" className="input" type="password"
              autoComplete="new-password" value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)} />
          </div>
          <div className="field">
            <label htmlFor="confirm-password">Confirm new password</label>
            <input id="confirm-password" className="input" type="password"
              autoComplete="new-password" value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)} />
          </div>
          {status?.enabled ? (
            <div className="field">
              <label htmlFor="change-code">Authenticator code</label>
              <input id="change-code" className="input" type="text"
                inputMode="numeric" autoComplete="one-time-code" value={changeCode}
                onChange={(e) => setChangeCode(e.target.value)}
                placeholder="6-digit code or recovery code" />
            </div>
          ) : null}
          <button type="button" className="btn btn-primary" disabled={busy}
            onClick={() => run(async () => {
              if (newPassword !== confirmPassword) {
                throw new ApiError("validation_error", "New passwords do not match.", 400);
              }
              const code = changeCode.trim();
              await changePassword({
                currentPassword,
                newPassword,
                totpCode: /^\d{6}$/.test(code) ? code : undefined,
                recoveryCode: code && !/^\d{6}$/.test(code) ? code : undefined,
              });
              setCurrentPassword(""); setNewPassword("");
              setConfirmPassword(""); setChangeCode("");
              setNotice("Password changed. Other sessions have been signed out.");
              await refresh();
            })}>
            Change password
          </button>
        </div>
      </section>

      <section className="card">
        <h2>Active sessions</h2>
        {sessions.length === 0 ? (
          <p className="muted">No active sessions found.</p>
        ) : (
          <ul>
            {sessions.map((sess) => (
              <li key={sess.id}>
                <span className="mono">{sess.ip || "unknown IP"}</span>{" "}
                <span className="muted small">{sess.user_agent || "unknown device"}</span>{" "}
                <span className="muted small">since {new Date(sess.created_at).toLocaleString()}</span>
                {sess.current ? <span className="badge">this session</span> : (
                  <button type="button" className="btn btn-ghost btn-sm" disabled={busy}
                    onClick={() => run(async () => {
                      await revokeSession(sess.id);
                      setNotice("Session revoked.");
                      await refresh();
                    })}>
                    Revoke
                  </button>
                )}
              </li>
            ))}
          </ul>
        )}
      </section>
    </>
  );
}

"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useState, type FormEvent } from "react";
import { BrandMark } from "@/components/PanelShell";
import { AuthArt } from "@/components/AuthArt";
import { AuthFooter, AuthNav } from "@/components/PublicPage";
import { ApiError, resetPassword } from "@/lib/api";

function ResetPasswordInner() {
  const params = useSearchParams();
  const token = params.get("token") ?? "";
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [done, setDone] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  async function handleSubmit(event: FormEvent<HTMLFormElement>): Promise<void> {
    event.preventDefault();
    setError(null);
    if (password !== confirm) {
      setError("Passwords do not match.");
      return;
    }
    setSubmitting(true);
    try {
      await resetPassword(token, password);
      setDone(true);
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : "Something went wrong. Please try again.",
      );
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <section className="card auth-card">
      <h1>Choose a new password</h1>
      {done ? (
        <>
          <div className="alert" role="status">
            Your password has been updated, every session has been
            signed out, and all API keys have been revoked. Log in with
            your new password.
          </div>
          <p className="auth-switch">
            <Link href="/login">Go to log in</Link>
          </p>
        </>
      ) : !token ? (
        <>
          <div className="alert alert-error" role="alert">
            This reset link is missing its token. Request a new link and
            open it exactly as sent.
          </div>
          <p className="auth-switch">
            <Link href="/forgot-password">Request a reset link</Link>
          </p>
        </>
      ) : (
        <>
          <p className="muted">
            At least 10 characters with letters and numbers. Resetting
            signs out every session on your account and revokes all
            your API keys.
          </p>
          {error ? (
            <div className="alert alert-error" role="alert">
              {error}
            </div>
          ) : null}
          <form className="form" onSubmit={handleSubmit}>
            <div className="field">
              <label htmlFor="password">New password</label>
              <input
                id="password"
                className="input"
                type="password"
                autoComplete="new-password"
                required
                value={password}
                onChange={(event) => setPassword(event.target.value)}
                placeholder="New password"
              />
            </div>
            <div className="field">
              <label htmlFor="confirm">Confirm new password</label>
              <input
                id="confirm"
                className="input"
                type="password"
                autoComplete="new-password"
                required
                value={confirm}
                onChange={(event) => setConfirm(event.target.value)}
                placeholder="Repeat new password"
              />
            </div>
            <button
              type="submit"
              className="btn btn-primary btn-block"
              disabled={submitting}
            >
              {submitting ? "Updating…" : "Set new password"}
            </button>
          </form>
          <p className="auth-switch">
            Link expired? <Link href="/forgot-password">Request a new one</Link>
          </p>
        </>
      )}
    </section>
  );
}

export default function ResetPasswordPage() {
  return (
    <main className="auth-page">
      <AuthNav />
      <AuthArt />
      <Suspense fallback={<p className="muted">Loading…</p>}>
        <ResetPasswordInner />
      </Suspense>
    <AuthFooter />
    </main>
  );
}

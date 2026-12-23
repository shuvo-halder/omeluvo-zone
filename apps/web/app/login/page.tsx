"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState, type FormEvent } from "react";
import { BrandMark } from "@/components/PanelShell";
import { AuthArt } from "@/components/AuthArt";
import { AuthFooter, AuthNav } from "@/components/PublicPage";
import { ApiError, login } from "@/lib/api";

export default function LoginPage() {
  const router = useRouter();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [needsTotp, setNeedsTotp] = useState(false);
  const [totpCode, setTotpCode] = useState("");

  async function handleSubmit(event: FormEvent<HTMLFormElement>): Promise<void> {
    event.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      const code = totpCode.trim();
      await login(email.trim(), password, {
        // 6 digits = authenticator code; anything else = recovery code.
        totpCode: /^\d{6}$/.test(code) ? code : undefined,
        recoveryCode: code && !/^\d{6}$/.test(code) ? code : undefined,
      });
      router.push("/dashboard");
    } catch (err) {
      if (err instanceof ApiError && err.code === "totp_required") {
        setNeedsTotp(true);
        setError(null);
      } else {
        setError(
          err instanceof ApiError
            ? err.message
            : "Something went wrong. Please try again.",
        );
      }
      setSubmitting(false);
    }
  }

  return (
    <main className="auth-page">
      <AuthNav />
      <AuthArt />
      <section className="card auth-card">
        <h1>Welcome back</h1>
        <p className="muted">Log in to manage your VPS and apps.</p>

        {error ? (
          <div className="alert alert-error" role="alert">
            {error}
          </div>
        ) : null}

        <form className="form" onSubmit={handleSubmit}>
          <div className="field">
            <label htmlFor="email">Email</label>
            <input
              id="email"
              className="input"
              type="email"
              autoComplete="email"
              required
              value={email}
              onChange={(event) => setEmail(event.target.value)}
              placeholder="you@example.com"
            />
          </div>
          <div className="field">
            <label htmlFor="password">Password</label>
            <input
              id="password"
              className="input"
              type="password"
              autoComplete="current-password"
              required
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              placeholder="Your password"
            />
          </div>
          {needsTotp ? (
            <div className="field">
              <label htmlFor="totp">Authenticator code</label>
              <input
                id="totp"
                className="input"
                type="text"
                inputMode="numeric"
                autoComplete="one-time-code"
                autoFocus
                required
                value={totpCode}
                onChange={(event) => setTotpCode(event.target.value)}
                placeholder="6-digit code or recovery code"
              />
              <p className="small muted">
                Two-factor authentication is on for this account. Lost your
                authenticator? Enter one of your recovery codes instead.
              </p>
            </div>
          ) : null}
          <button
            type="submit"
            className="btn btn-primary btn-block"
            disabled={submitting}
          >
            {submitting ? "Logging in…" : needsTotp ? "Verify and log in" : "Log in"}
          </button>
        </form>

        <p className="auth-switch">
          Forgot your password? <Link href="/forgot-password">Reset it</Link>
        </p>
        <p className="auth-switch">
          New to Omeluvo Zone? <Link href="/register">Create an account</Link>
        </p>
      </section>
    <AuthFooter />
    </main>
  );
}

"use client";

import Link from "next/link";
import { useState, type FormEvent } from "react";
import { BrandMark } from "@/components/PanelShell";
import { AuthArt } from "@/components/AuthArt";
import { AuthFooter, AuthNav } from "@/components/PublicPage";
import { ApiError, forgotPassword } from "@/lib/api";

export default function ForgotPasswordPage() {
  const [email, setEmail] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [sent, setSent] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  async function handleSubmit(event: FormEvent<HTMLFormElement>): Promise<void> {
    event.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      // The API answers identically whether or not the account exists.
      await forgotPassword(email.trim());
      setSent(true);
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
    <main className="auth-page">
      <AuthNav />
      <AuthArt />
      <section className="card auth-card">
        <h1>Forgot your password?</h1>
        <p className="muted">
          Enter your account email and we will send you a link to choose a
          new password. The link expires in 1 hour.
        </p>

        {error ? (
          <div className="alert alert-error" role="alert">
            {error}
          </div>
        ) : null}
        {sent ? (
          <div className="alert" role="status">
            If an account exists for that email, a password reset link has
            been sent. Check your inbox (and spam folder).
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
          <button
            type="submit"
            className="btn btn-primary btn-block"
            disabled={submitting}
          >
            {submitting ? "Sending…" : "Send reset link"}
          </button>
        </form>

        <p className="auth-switch">
          Remembered it? <Link href="/login">Log in</Link>
        </p>
      </section>
    <AuthFooter />
    </main>
  );
}

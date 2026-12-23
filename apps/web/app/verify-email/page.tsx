"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useEffect, useState } from "react";
import { BrandMark } from "@/components/PanelShell";
import { AuthArt } from "@/components/AuthArt";
import { AuthFooter, AuthNav } from "@/components/PublicPage";
import { ApiError, verifyEmail } from "@/lib/api";

function VerifyEmailInner() {
  const params = useSearchParams();
  const token = params.get("token") ?? "";
  const [state, setState] = useState<"working" | "done" | "error">("working");
  const [message, setMessage] = useState("");

  useEffect(() => {
    if (!token) {
      setState("error");
      setMessage("This verification link is missing its token.");
      return;
    }
    verifyEmail(token)
      .then(() => setState("done"))
      .catch((err: unknown) => {
        setState("error");
        setMessage(err instanceof ApiError ? err.message : "Verification failed.");
      });
  }, [token]);

  return (
    <section className="card auth-card">
      <h1>Email verification</h1>
      {state === "working" ? <p className="muted">Verifying your email…</p> : null}
      {state === "done" ? (
        <p>Your email is verified. You can now use every panel feature.</p>
      ) : null}
      {state === "error" ? (
        <div className="alert alert-error" role="alert">{message}</div>
      ) : null}
      <p className="auth-switch">
        <Link href="/login">Go to log in</Link>
      </p>
    </section>
  );
}

export default function VerifyEmailPage() {
  return (
    <main className="auth-page">
      <AuthNav />
      <AuthArt />
      <Suspense fallback={<p className="muted">Loading…</p>}>
        <VerifyEmailInner />
      </Suspense>
    <AuthFooter />
    </main>
  );
}

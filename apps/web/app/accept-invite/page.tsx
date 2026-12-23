"use client";

/**
 * Accept a team invite (audit #11). The invitee must be logged in with
 * the invited email; if they have no account yet they register first
 * (with that email), then return to this link.
 */

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useState } from "react";
import { BrandMark } from "@/components/PanelShell";
import { AuthArt } from "@/components/AuthArt";
import { AuthFooter, AuthNav } from "@/components/PublicPage";
import { ApiError, acceptTeamInvite, getToken, type TeamMember } from "@/lib/api";

function AcceptInviteInner() {
  const params = useSearchParams();
  const token = params.get("token") ?? "";
  const [state, setState] = useState<"idle" | "working" | "done" | "error">("idle");
  const [message, setMessage] = useState("");
  const [member, setMember] = useState<TeamMember | null>(null);
  const loggedIn = typeof window !== "undefined" && Boolean(getToken());

  async function accept() {
    setState("working");
    try {
      const res = await acceptTeamInvite(token);
      setMember(res.member);
      setState("done");
    } catch (err) {
      setState("error");
      setMessage(err instanceof ApiError ? err.message : "Could not accept the invite.");
    }
  }

  return (
    <section className="card auth-card">
      <h1>Team invite</h1>
      {!token ? (
        <div className="alert alert-error" role="alert">
          This invite link is missing its token.
        </div>
      ) : state === "done" && member ? (
        <>
          <p>
            You joined <strong>{member.owner_email ?? "the account"}</strong> as{" "}
            <strong>{member.role}</strong>. Their VPS and apps now appear in your
            dashboard, marked shared.
          </p>
          <p className="auth-switch">
            <Link href="/dashboard">Go to dashboard</Link>
          </p>
        </>
      ) : (
        <>
          <p className="muted">
            You were invited to another Omeluvo Zone account. Accept while
            logged in with the email address the invite was sent to.
          </p>
          {state === "error" ? (
            <div className="alert alert-error" role="alert">{message}</div>
          ) : null}
          {loggedIn ? (
            <button
              type="button"
              className="btn"
              disabled={state === "working"}
              onClick={() => void accept()}
            >
              {state === "working" ? "Accepting…" : "Accept invite"}
            </button>
          ) : (
            <p>
              <Link href="/login">Log in</Link> or{" "}
              <Link href="/register">register</Link> with the invited email,
              then open this link again.
            </p>
          )}
        </>
      )}
    </section>
  );
}

export default function AcceptInvitePage() {
  return (
    <main className="auth-page">
      <AuthNav />
      <AuthArt />
      <Suspense fallback={<p className="muted">Loading…</p>}>
        <AcceptInviteInner />
      </Suspense>
    <AuthFooter />
    </main>
  );
}

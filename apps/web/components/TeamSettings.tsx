"use client";

/**
 * Team members / subusers (audit #11). Owner manages their own team
 * here; memberships in other accounts are listed with a leave action.
 * Roles: viewer read-only, member operates apps, admin also manages
 * member/viewer team roles. Billing stays owner-only.
 */

import { useCallback, useEffect, useState } from "react";
import {
  ApiError,
  inviteTeamMember,
  removeTeamMember,
  revokeTeamInvite,
  team,
  teamMemberships,
  twoFactorStatus,
  updateTeamMemberRole,
  type TeamMember,
  type TeamResponse,
  type TeamRole,
} from "@/lib/api";
import { useT } from "@/lib/i18n";
import StepUpFields, { emptyStepUp, stepUpErrText } from "@/components/StepUpFields";

type GrantableRole = Exclude<TeamRole, "owner">;

export default function TeamSettings() {
  const { t } = useT();
  const errText = (err: unknown) => stepUpErrText(err, t);
  const [totpEnabled, setTotpEnabled] = useState(false);
  const [inviteStepUp, setInviteStepUp] = useState(emptyStepUp);
  const [data, setData] = useState<TeamResponse | null>(null);
  const [memberships, setMemberships] = useState<TeamMember[]>([]);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<GrantableRole>("member");
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const refresh = useCallback(async () => {
    try {
      const [t, m, tf] = await Promise.all([team(), teamMemberships(), twoFactorStatus().catch(() => null)]);
      setTotpEnabled(Boolean(tf?.enabled));
      setData(t);
      setMemberships(m.memberships);
    } catch (err) {
      setError(errText(err));
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  async function run(fn: () => Promise<void>, ok?: string) {
    setError(null);
    setNotice(null);
    setBusy(true);
    try {
      await fn();
      if (ok) setNotice(ok);
      await refresh();
    } catch (err) {
      setError(errText(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="card">
      <h2>Team</h2>
      <p className="muted">
        Invite people to your account. <strong>Viewer</strong> is read-only,{" "}
        <strong>member</strong> can operate your VPS/apps, <strong>admin</strong>{" "}
        can also manage member/viewer roles. Billing and account security
        stay yours only.
        {data ? ` Using ${data.subuser_count} of ${data.subuser_limit} team seats (pending invites count).` : ""}
      </p>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {notice ? <div className="alert" role="status">{notice}</div> : null}

      <div className="form-row">
        <label>
          Invite by email
          <input
            type="email"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            placeholder="teammate@example.com"
          />
        </label>
        <label>
          Role
          <select value={role} onChange={(e) => setRole(e.target.value as GrantableRole)}>
            <option value="viewer">Viewer (read-only)</option>
            <option value="member">Member (operate)</option>
            <option value="admin">Admin</option>
          </select>
        </label>
        <button
          type="button"
          className="btn"
          disabled={busy || !email.trim() || (role === "admin" && !inviteStepUp.password)}
          onClick={() =>
            void run(async () => {
              await inviteTeamMember(email.trim(), role, undefined, role === "admin" ? inviteStepUp : undefined);
              setEmail("");
              setInviteStepUp(emptyStepUp);
            }, "Invite sent. It expires in 7 days; the invitee must accept while logged in with that email.")
          }
        >
          Send invite
        </button>
      </div>

      {role === "admin" ? (
        <div className="form">
          <StepUpFields idPrefix="invite-admin" value={inviteStepUp}
            onChange={setInviteStepUp} totpEnabled={totpEnabled}
            hint={t("stepup.adminInviteHint")} />
        </div>
      ) : null}

      {data && data.members.length > 0 ? (
        <ul className="plain-list">
          {data.members.map((m) => (
            <li key={m.id}>
              <span className="mono">{m.email}</span>{" "}
              <select
                aria-label={`Role for ${m.email}`}
                value={m.role}
                disabled={busy}
                onChange={(e) =>
                  void run(async () => {
                    await updateTeamMemberRole(m.id, e.target.value as GrantableRole);
                  })
                }
              >
                <option value="viewer">viewer</option>
                <option value="member">member</option>
                <option value="admin">admin</option>
              </select>{" "}
              <button
                type="button"
                className="btn btn-ghost"
                disabled={busy}
                onClick={() => void run(async () => { await removeTeamMember(m.id); }, "Member removed.")}
              >
                Remove
              </button>
            </li>
          ))}
        </ul>
      ) : (
        <p className="muted">No team members yet.</p>
      )}

      {data && data.invites.length > 0 ? (
        <>
          <h3>Pending invites</h3>
          <ul className="plain-list">
            {data.invites.map((inv) => (
              <li key={inv.id}>
                <span className="mono">{inv.email}</span> — {inv.role}, expires{" "}
                {new Date(inv.expires_at).toLocaleDateString()}{" "}
                <button
                  type="button"
                  className="btn btn-ghost"
                  disabled={busy}
                  onClick={() => void run(async () => { await revokeTeamInvite(inv.id); }, "Invite revoked.")}
                >
                  Revoke
                </button>
              </li>
            ))}
          </ul>
        </>
      ) : null}

      {memberships.length > 0 ? (
        <>
          <h3>Accounts shared with you</h3>
          <ul className="plain-list">
            {memberships.map((m) => (
              <li key={m.id}>
                <span className="mono">{m.owner_email ?? m.owner_id}</span> — you are{" "}
                <span className="badge">{m.role}</span>. Their VPS/apps appear in
                your lists marked shared.{" "}
                <button
                  type="button"
                  className="btn btn-ghost"
                  disabled={busy}
                  onClick={() =>
                    void run(async () => { await removeTeamMember(m.id, m.owner_id); }, "You left that team.")
                  }
                >
                  Leave
                </button>
              </li>
            ))}
          </ul>
        </>
      ) : null}
    </section>
  );
}

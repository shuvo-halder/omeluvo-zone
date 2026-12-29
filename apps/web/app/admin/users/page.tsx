"use client";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ApiError, adminDeleteUser, adminRevokeUserSessions, adminSetUserPlan,
  adminSetUserRole, adminSuspendUser, adminUnsuspendUser, adminVerifyUserEmail,
  adminUserDetail, adminUserResetLink, adminUsers, formatDateTime, formatMoney,
  type AdminUser,
} from "@/lib/api";
import { EmptyState, SkeletonRows, StatusBadge, useConfirm, useToast } from "@/components/ui";
import { useAuth } from "@/lib/auth-context";

type Detail = Awaited<ReturnType<typeof adminUserDetail>>;

export default function AdminUsersPage() {
  const toast = useToast();
  const confirm = useConfirm();
  const { user: me } = useAuth();
  const [list, setList] = useState<AdminUser[] | null>(null);
  const [detail, setDetail] = useState<Detail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const [planFilter, setPlanFilter] = useState("all");
  const [statusFilter, setStatusFilter] = useState("all");
  const [reason, setReason] = useState("");
  const [resetLink, setResetLink] = useState<string | null>(null);
  const drawerRef = useRef<HTMLElement>(null);
  const load = useCallback(async () => {
    try { setList((await adminUsers()).users); }
    catch (e) { setError(e instanceof ApiError ? e.message : "Could not load users."); }
  }, []);
  useEffect(() => { void load(); }, [load]);

  const filtered = useMemo(() => (list ?? []).filter((u) => {
    const needle = q.trim().toLowerCase();
    if (needle && !`${u.name} ${u.email}`.toLowerCase().includes(needle)) return false;
    if (planFilter !== "all" && u.plan_slug !== planFilter) return false;
    if (statusFilter === "suspended" && !u.suspended) return false;
    if (statusFilter === "active" && u.suspended) return false;
    if (statusFilter === "admin" && u.role !== "admin") return false;
    return true;
  }), [list, q, planFilter, statusFilter]);

  async function act(fn: () => Promise<unknown>, ok: string) {
    try { await fn(); await load(); toast(ok); }
    catch (e) { toast(e instanceof ApiError ? e.message : "Action failed.", "error"); }
  }
  // Drawer a11y (#81): Escape closes, focus moves into the drawer.
  useEffect(() => {
    if (!detail) return;
    drawerRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDetail(null);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [detail]);

  async function openDetail(u: AdminUser) {
    setResetLink(null); setReason("");
    try { setDetail(await adminUserDetail(u.id)); }
    catch (e) { toast(e instanceof ApiError ? e.message : "Could not load user.", "error"); }
  }

  return (
    <>
      <div className="page-head"><h1>Users</h1><p>Plan override and suspension. No impersonation — by design.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <div className="admin-toolbar">
        <input type="search" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search name or email…" aria-label="Search users" />
        <select value={planFilter} onChange={(e) => setPlanFilter(e.target.value)} aria-label="Plan filter">
          <option value="all">All plans</option><option value="free">free</option>
          <option value="pro">pro</option><option value="team">team</option>
        </select>
        <select value={statusFilter} onChange={(e) => setStatusFilter(e.target.value)} aria-label="Status filter">
          <option value="all">All statuses</option><option value="active">active</option>
          <option value="suspended">suspended</option><option value="admin">admins</option>
        </select>
        <span className="small muted admin-count">{filtered.length} of {list?.length ?? 0} users</span>
      </div>
      {list === null ? <section className="card"><SkeletonRows /></section>
        : filtered.length === 0 ? <EmptyState title="No users match" body="Try a different search or filter." />
        : (
      <section className="card"><div className="table-wrap"><table>
        <thead><tr><th>Name</th><th>Email</th><th>Role</th><th>Plan</th><th>VPS/Apps</th><th>Status</th><th>Joined</th><th>Actions</th></tr></thead>
        <tbody>
          {filtered.map((u) => (
            <tr key={u.id}>
              <td>{u.name || "—"}</td><td className="mono">{u.email}</td>
              <td><span className={`badge${u.role === "admin" ? " badge-admin" : ""}`}>{u.role}</span></td>
              <td>
                <select value={u.plan_slug} disabled={u.role === "admin"} aria-label={`Plan for ${u.email}`}
                  onChange={(e) => void act(() => adminSetUserPlan(u.id, e.target.value), `${u.email} moved to ${e.target.value}.`)}>
                  {["free", "pro", "team"].map((p) => <option key={p} value={p}>{p}</option>)}
                </select>
              </td>
              <td>{u.vps_count ?? 0}/{u.app_count ?? 0}</td>
              <td><StatusBadge status={u.suspended ? "suspended" : "active"} /></td>
              <td>{formatDateTime(u.created_at)}</td>
              <td style={{ whiteSpace: "nowrap" }}>
                <button type="button" className="btn btn-ghost btn-sm" onClick={() => void openDetail(u)}>Detail</button>
              </td>
            </tr>
          ))}
        </tbody>
      </table></div></section>)}
      {detail ? (
        <>
          <div className="drawer-backdrop" onClick={() => setDetail(null)} />
          <aside className="drawer" role="dialog" aria-modal="true" tabIndex={-1} ref={drawerRef} aria-label={`User ${detail.user.email}`}>
            <div style={{ display: "flex", justifyContent: "space-between", alignItems: "start" }}>
              <h2>{detail.user.name || detail.user.email}</h2>
              <button type="button" className="btn btn-ghost btn-sm" onClick={() => setDetail(null)}>Close</button>
            </div>
            <dl className="kv-grid">
              <dt>Email</dt><dd className="mono">{detail.user.email}</dd>
              <dt>Role / plan</dt><dd>{detail.user.role} · {detail.user.plan_slug}</dd>
              <dt>Status</dt><dd><StatusBadge status={detail.user.suspended ? "suspended" : "active"} />
                {detail.user.suspension_reason ? ` — ${detail.user.suspension_reason}` : ""}</dd>
              <dt>Joined</dt><dd>{formatDateTime(detail.user.created_at)}</dd>
              <dt>Email verified</dt><dd>{detail.user.email_verified
                ? <span className="badge badge-online">verified</span>
                : <span className="badge badge-error">not verified</span>}</dd>
              {detail.user.subscription ? (<>
                <dt>Subscription</dt><dd>{detail.user.subscription.plan_slug} · {detail.user.subscription.status}
                  {detail.user.subscription.current_period_end ? ` · until ${formatDateTime(detail.user.subscription.current_period_end)}` : ""}</dd>
              </>) : null}
            </dl>

            <h3>VPS ({detail.vps.length})</h3>
            {detail.vps.length === 0 ? <p className="muted small">None connected.</p> : (
              <ul className="small">{detail.vps.map((n: any) => (
                <li key={n.id}>{n.name} — <StatusBadge status={n.status} /> <span className="mono muted">{n.agent_version || ""}</span></li>
              ))}</ul>)}
            <h3>Apps ({detail.apps.length})</h3>
            {detail.apps.length === 0 ? <p className="muted small">No apps.</p> : (
              <ul className="small">{detail.apps.map((a) => (
                <li key={a.id}>{a.name} <span className="muted">({a.template_slug})</span> — <StatusBadge status={a.status} /></li>
              ))}</ul>)}
            <h3>Invoices ({detail.invoices.length})</h3>
            {detail.invoices.length === 0 ? <p className="muted small">No invoices.</p> : (
              <ul className="small">{detail.invoices.slice(0, 10).map((inv) => (
                <li key={inv.id}><span className="mono">{inv.number}</span> {formatMoney(inv.amount_minor, inv.currency)} — <StatusBadge status={inv.status} /></li>
              ))}</ul>)}
            <h3>Tickets ({detail.tickets.length})</h3>
            {detail.tickets.length === 0 ? <p className="muted small">No tickets.</p> : (
              <ul className="small">{detail.tickets.map((t) => (
                <li key={t.id}>{t.subject} — <StatusBadge status={t.status} /></li>
              ))}</ul>)}
            <h3>Recent activity</h3>
            {detail.activity.length === 0 ? <p className="muted small">No recorded activity.</p> : (
              <ul className="small">{detail.activity.map((a) => (
                <li key={a.id}><span className="mono">{a.action}</span> {a.detail}
                  <span className="muted"> · {formatDateTime(a.created_at)}</span></li>
              ))}</ul>)}

            <h3>Superadmin controls</h3>
            <p style={{ display: "flex", gap: "0.5rem", flexWrap: "wrap" }}>
              {!detail.user.email_verified ? (
                <button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
                  await act(() => adminVerifyUserEmail(detail.user.id), "Email marked verified.");
                  await openDetail(detail.user);
                }}>Verify email</button>
              ) : null}
              {detail.user.id !== me?.id ? (
                <button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
                  const next = detail.user.role === "admin" ? "customer" : "admin";
                  if (!(await confirm({ title: next === "admin" ? "Promote to admin?" : "Demote to customer?",
                    danger: next === "admin", confirmLabel: next === "admin" ? "Promote" : "Demote",
                    message: next === "admin"
                      ? `${detail.user.email} will get full superadmin control.`
                      : `${detail.user.email} will lose admin access.` }))) return;
                  await act(() => adminSetUserRole(detail.user.id, next), `Role changed to ${next}.`);
                  await openDetail(detail.user);
                }}>{detail.user.role === "admin" ? "Demote to customer" : "Promote to admin"}</button>
              ) : null}
              <button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
                if (!(await confirm({ title: "Revoke all sessions?", danger: true, confirmLabel: "Force logout",
                  message: `${detail.user.email} will be logged out everywhere immediately.` }))) return;
                await act(() => adminRevokeUserSessions(detail.user.id), "All sessions revoked.");
              }}>Force logout (revoke sessions)</button>
              {detail.user.id !== me?.id ? (
                <button type="button" className="btn btn-danger btn-sm" onClick={async () => {
                  if (!(await confirm({ title: "Delete user?", danger: true, confirmLabel: "Delete user",
                    message: `${detail.user.email} and their account data will be permanently deleted. Refused while they own VPS/apps.` }))) return;
                  try {
                    await adminDeleteUser(detail.user.id);
                    toast("User deleted."); setDetail(null); await load();
                  } catch (e) { toast(e instanceof ApiError ? e.message : "Delete failed.", "error"); }
                }}>Delete user</button>
              ) : null}
            </p>
            {detail.user.role !== "admin" ? (
              <>
                <h3>Support actions</h3>
                <p>
                  <button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
                    try {
                      const r = await adminUserResetLink(detail.user.id);
                      setResetLink(r.reset_link);
                      toast("Reset link created (1 hour, single use).");
                    } catch (e) { toast(e instanceof ApiError ? e.message : "Failed.", "error"); }
                  }}>Create password reset link</button>
                </p>
                {resetLink ? (
                  <p className="small"><input readOnly value={resetLink} style={{ width: "100%" }}
                    onFocus={(e) => e.target.select()} aria-label="Password reset link" />
                    <span className="muted">Share it with the user over a trusted channel. Creating a new link invalidates this one.</span></p>
                ) : null}
                {detail.user.suspended ? (
                  <button type="button" className="btn btn-primary btn-sm" onClick={async () => {
                    await act(() => adminUnsuspendUser(detail.user.id), "User unsuspended.");
                    setDetail(null);
                  }}>Unsuspend user</button>
                ) : (
                  <>
                    <p><input value={reason} onChange={(e) => setReason(e.target.value)}
                      placeholder="Suspension reason (shown to user)" style={{ width: "100%" }} /></p>
                    <button type="button" className="btn btn-danger btn-sm" onClick={async () => {
                      if (!(await confirm({ title: "Suspend user?", danger: true, confirmLabel: "Suspend",
                        message: `${detail.user.email} will lose panel access immediately.` }))) return;
                      await act(() => adminSuspendUser(detail.user.id, reason), "User suspended.");
                      setDetail(null);
                    }}>Suspend user</button>
                  </>
                )}
              </>
            ) : null}
          </aside>
        </>
      ) : null}
    </>
  );
}

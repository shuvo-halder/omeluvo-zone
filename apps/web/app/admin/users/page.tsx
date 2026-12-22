"use client";
import { useCallback, useEffect, useState } from "react";
import {
  ApiError, adminSetUserPlan, adminSuspendUser, adminUnsuspendUser,
  adminUserDetail, adminUsers, formatDateTime, type AdminUser,
} from "@/lib/api";

export default function AdminUsersPage() {
  const [list, setList] = useState<AdminUser[]>([]);
  const [detail, setDetail] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const load = useCallback(async () => {
    try { setList((await adminUsers()).users); }
    catch (e) { setError(e instanceof ApiError ? e.message : "Could not load users."); }
  }, []);
  useEffect(() => { void load(); }, [load]);

  async function act(fn: () => Promise<unknown>) {
    try { await fn(); await load(); }
    catch (e) { setError(e instanceof ApiError ? e.message : "Action failed."); }
  }

  return (
    <>
      <div className="page-head"><h1>Users</h1><p>Plan override and suspension. No impersonation — by design.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <section className="card"><div className="table-wrap"><table>
        <thead><tr><th>Name</th><th>Email</th><th>Role</th><th>Plan</th><th>VPS/Apps</th><th>Status</th><th>Joined</th><th>Actions</th></tr></thead>
        <tbody>
          {list.map((u) => (
            <tr key={u.id}>
              <td>{u.name || "—"}</td><td className="mono">{u.email}</td>
              <td><span className={`badge${u.role === "admin" ? " badge-admin" : ""}`}>{u.role}</span></td>
              <td>
                <select value={u.plan_slug} disabled={u.role === "admin"}
                  onChange={(e) => void act(() => adminSetUserPlan(u.id, e.target.value))}>
                  {["free", "pro", "team"].map((p) => <option key={p} value={p}>{p}</option>)}
                </select>
              </td>
              <td>{u.vps_count ?? 0}/{u.app_count ?? 0}</td>
              <td>{u.suspended ? <span className="badge badge-error">suspended</span> : <span className="badge">active</span>}</td>
              <td>{formatDateTime(u.created_at)}</td>
              <td style={{ whiteSpace: "nowrap" }}>
                <button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
                  const d = await adminUserDetail(u.id);
                  setDetail(JSON.stringify(d, null, 2));
                }}>Detail</button>{" "}
                {u.role !== "admin" ? (u.suspended ? (
                  <button type="button" className="btn btn-ghost btn-sm"
                    onClick={() => void act(() => adminUnsuspendUser(u.id))}>Unsuspend</button>
                ) : (
                  <button type="button" className="btn btn-danger btn-sm"
                    onClick={() => {
                      const reason = window.prompt("Suspension reason (shown to user):", "") ?? "";
                      void act(() => adminSuspendUser(u.id, reason));
                    }}>Suspend</button>
                )) : null}
              </td>
            </tr>
          ))}
        </tbody>
      </table></div></section>
      {detail ? <pre className="card" style={{ marginTop: "1rem", overflowX: "auto" }}>{detail}</pre> : null}
    </>
  );
}

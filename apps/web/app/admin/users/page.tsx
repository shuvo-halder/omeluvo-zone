"use client";

import { useEffect, useState } from "react";
import {
  ApiError,
  adminUsers,
  formatDateTime,
  type AdminUser,
} from "@/lib/api";

export default function AdminUsersPage() {
  const [userList, setUserList] = useState<AdminUser[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    adminUsers()
      .then((result) => {
        if (!cancelled) setUserList(result.users);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setError(
            err instanceof ApiError
              ? err.message
              : "Could not load users.",
          );
        }
      });
    return () => {
      cancelled = true;
    };
  }, []);

  return (
    <>
      <div className="page-head">
        <h1>Users</h1>
        <p>All registered Omeluvo Zone accounts.</p>
      </div>

      {error ? (
        <div className="alert alert-error" role="alert">
          {error}
        </div>
      ) : userList === null ? (
        <p className="muted" role="status">
          Loading users…
        </p>
      ) : userList.length === 0 ? (
        <section className="card empty-state">
          <h2>No users yet</h2>
          <p>Registered accounts will appear here.</p>
        </section>
      ) : (
        <section className="card">
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Email</th>
                  <th scope="col">Role</th>
                  <th scope="col">Plan</th>
                  <th scope="col">Joined</th>
                </tr>
              </thead>
              <tbody>
                {userList.map((user) => (
                  <tr key={user.id}>
                    <td>{user.name || "—"}</td>
                    <td className="mono">{user.email}</td>
                    <td>
                      <span
                        className={`badge${user.role === "admin" ? " badge-admin" : ""}`}
                      >
                        {user.role}
                      </span>
                    </td>
                    <td className="mono">{user.plan_slug}</td>
                    <td>{formatDateTime(user.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </>
  );
}

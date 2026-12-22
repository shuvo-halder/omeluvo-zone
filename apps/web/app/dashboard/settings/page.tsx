"use client";

import { useAuth } from "@/lib/auth-context";
import SettingsPhase3 from "@/components/SettingsPhase3";

export default function SettingsPage() {
  const { user, plan } = useAuth();

  if (!user) return null;

  return (
    <>
      <div className="page-head">
        <h1>Settings</h1>
        <p>Your account details and security options.</p>
      </div>

      <section className="card">
        <h2>Account</h2>
        <dl className="meta-grid">
          <div>
            <dt>Name</dt>
            <dd>{user.name || "—"}</dd>
          </div>
          <div>
            <dt>Email</dt>
            <dd className="mono">{user.email}</dd>
          </div>
          <div>
            <dt>Role</dt>
            <dd>
              <span className="badge">{user.role}</span>
            </dd>
          </div>
          <div>
            <dt>Plan</dt>
            <dd>{plan ? `${plan.name} (${plan.slug})` : user.plan_slug}</dd>
          </div>
          <div>
            <dt>User ID</dt>
            <dd className="mono">{user.id}</dd>
          </div>
        </dl>
      </section>

      <section className="card">
        <h2>
          Two-factor authentication{" "}
          <span className="badge badge-muted">coming in Phase 2</span>
        </h2>
        <p className="muted">
          TOTP-based 2FA for your panel login is planned for Phase 2. Until
          then, use a strong, unique password for Omeluvo Zone.
        </p>
        <button type="button" className="btn btn-ghost" disabled>
          Enable 2FA — Phase 2
        </button>
      </section>

      <section className="card">
        <h2>
          API keys <span className="badge badge-muted">coming in Phase 2</span>
        </h2>
        <p className="muted">
          Personal API keys for automating your nodes and servers arrive in
          Phase 2, alongside the public API documentation.
        </p>
        <button type="button" className="btn btn-ghost" disabled>
          Create API key — Phase 2
        </button>
      </section>

      <SettingsPhase3 />
    </>
  );
}

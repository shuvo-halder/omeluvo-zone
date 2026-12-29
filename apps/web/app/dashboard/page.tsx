"use client";

import Link from "next/link";
import { useCallback, useEffect, useState } from "react";
import { useAuth } from "@/lib/auth-context";
import { useT } from "@/lib/i18n";
import { useVisiblePolling } from "@/lib/useVisiblePolling";
import {
  activity, apps, formatDateTime,
  type ActivityEntry, type PanelApp,
} from "@/lib/api";
import { SkeletonCards, StatusBadge } from "@/components/ui";

function usagePercent(used: number, limit: number): number {
  if (limit <= 0) return used > 0 ? 100 : 0;
  return Math.min(100, Math.round((used / limit) * 100));
}

function UsageCard({
  label, used, limit, sub, fullText,
}: {
  label: string; used: number; limit: number; sub: string; fullText: string;
}) {
  const { t } = useT();
  const full = limit > 0 && used >= limit;
  return (
    <section className="card">
      <p className="kpi-label">{label}</p>
      <p className="kpi-value">
        {used} <span className="kpi-limit">{t("home.used", { limit })}</span>
      </p>
      <div
        className="meter"
        role="progressbar"
        aria-valuenow={used}
        aria-valuemin={0}
        aria-valuemax={limit}
        aria-label={`${label} usage`}
      >
        <div
          className={`meter-fill${full ? " meter-fill-full" : ""}`}
          style={{ width: `${usagePercent(used, limit)}%` }}
        />
      </div>
      <p className="kpi-sub">{full ? fullText : sub}</p>
    </section>
  );
}

export default function DashboardPage() {
  const { user, plan, usage } = useAuth();
  const { t } = useT();
  const [appList, setAppList] = useState<PanelApp[] | null>(null);
  const [activityList, setActivityList] = useState<ActivityEntry[] | null>(null);
  const [loadError, setLoadError] = useState(false);

  const load = useCallback(async (initial = false) => {
    // Poll failures keep the last good lists silently. An initial-load
    // failure surfaces an error + retry instead of a misleading empty
    // state (issue #81); a later success clears it.
    let failed = false;
    await Promise.allSettled([
      apps()
        .then((r) => setAppList(r.apps))
        .catch(() => { failed = true; if (initial) setAppList([]); }),
      activity()
        .then((r) => setActivityList(r.activity.slice(0, 8)))
        .catch(() => { failed = true; if (initial) setActivityList([]); }),
    ]);
    if (initial) setLoadError(failed);
    else if (!failed) setLoadError(false);
  }, []);

  useEffect(() => {
    void load(true);
  }, [load]);

  // Issue #68: recent apps/activity stay fresh; pauses when hidden.
  useVisiblePolling(() => load(), 20_000);

  if (!user || !plan || !usage) return <SkeletonCards count={2} />;

  const vpsUsed = usage.vps ?? usage.nodes;
  const vpsLimit = usage.vps_limit ?? usage.node_limit;
  const appsUsed = usage.apps ?? usage.servers;
  const appsLimit = usage.app_limit ?? usage.server_limit;
  const teamUsed = usage.subusers ?? 0;
  const teamLimit = usage.subuser_limit ?? plan.subuser_limit ?? 0;

  const hasDomain = (appList ?? []).some((a) => (a.domains ?? []).length > 0);
  const steps = [
    { done: Boolean(user.email_verified), label: t("home.stepVerify"), href: "/dashboard/settings" },
    { done: vpsUsed > 0, label: t("home.stepVps"), href: "/dashboard/vps" },
    { done: appsUsed > 0, label: t("home.stepApp"), href: "/dashboard/apps" },
    { done: hasDomain, label: t("home.stepDomain"), href: "/dashboard/apps" },
    { done: Boolean(user.totp_enabled), label: t("home.step2fa"), href: "/dashboard/settings" },
  ];
  const onboardingDone = steps.every((s) => s.done);

  return (
    <>
      <div className="page-head">
        <h1>{t("home.title")}</h1>
        <p>{t("home.welcome", { name: user.name ? `, ${user.name}` : "", plan: plan.name })}</p>
      </div>

      {loadError ? (
        <div className="alert alert-error" role="alert">
          {t("home.loadError")}{" "}
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => void load(true)}>
            {t("home.retry")}
          </button>
        </div>
      ) : null}

      {!user.email_verified ? (
        <div className="alert alert-info" role="status">
          {t("home.verifyBanner")}{" "}
          <Link href="/dashboard/settings">{t("nav.settings")}</Link>
        </div>
      ) : !user.totp_enabled ? (
        <div className="alert alert-info" role="status">
          {t("home.twoFaBanner")}{" "}
          <Link href="/dashboard/settings">{t("nav.settings")}</Link>
        </div>
      ) : null}

      {!onboardingDone ? (
        <section className="card" style={{ marginBottom: "1.25rem" }}>
          <h2>{t("home.onboarding")}</h2>
          <p className="muted">{t("home.onboardingBody")}</p>
          <ul className="checklist">
            {steps.map((step) => (
              <li key={step.label} className={step.done ? "done" : ""}>
                <span className="check-mark" aria-hidden="true">{step.done ? "✓" : "·"}</span>
                <span>{step.label}</span>
                {!step.done ? (
                  <Link href={step.href} className="btn btn-ghost btn-sm check-cta">
                    →
                  </Link>
                ) : null}
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      <div className="grid grid-2">
        <UsageCard
          label={t("nav.myVps")} used={vpsUsed} limit={vpsLimit}
          sub={t("home.vpsSub")} fullText={t("home.vpsFull")}
        />
        <UsageCard
          label={t("nav.apps")} used={appsUsed} limit={appsLimit}
          sub={t("home.appsSub")} fullText={t("home.appsFull")}
        />
      </div>

      {teamLimit > 0 ? (
        <div style={{ marginTop: "1.25rem" }}>
          <UsageCard
            label={t("home.team")} used={teamUsed} limit={teamLimit}
            sub={t("home.teamSub")} fullText={t("home.teamSub")}
          />
        </div>
      ) : null}

      {vpsUsed === 0 ? (
        <section className="card empty-state" style={{ marginTop: "1.25rem" }}>
          <h2>{t("home.noVps")}</h2>
          <p>{t("home.noVpsBody")}</p>
          <Link href="/dashboard/vps" className="btn btn-primary">
            {t("home.connectFirst")}
          </Link>
        </section>
      ) : (
        <section className="card" style={{ marginTop: "1.25rem" }}>
          <h2>{t("home.quickActions")}</h2>
          <p className="muted">
            {t("home.summary", { vps: vpsUsed, apps: appsUsed, plan: plan.name })}
          </p>
          <div className="actions-row">
            <Link href="/dashboard/apps" className="btn btn-primary">
              {t("home.deployApp")}
            </Link>
            <Link href="/dashboard/vps" className="btn btn-ghost">
              {t("home.manageVps")}
            </Link>
            <Link href="/dashboard/billing" className="btn btn-ghost">
              {t("home.plansBilling")}
            </Link>
          </div>
        </section>
      )}

      <div className="grid grid-2" style={{ marginTop: "1.25rem" }}>
        <section className="card">
          <h2>{t("home.recentApps")}</h2>
          {appList === null ? (
            <p className="muted" role="status">…</p>
          ) : appList.length === 0 ? (
            <p className="muted">
              {t("home.stepApp")} —{" "}
              <Link href="/dashboard/apps">{t("home.deployApp")}</Link>
            </p>
          ) : (
            <ul className="activity-list">
              {appList.slice(0, 6).map((app) => (
                <li key={app.id}>
                  <Link href={`/dashboard/apps/${app.id}`}>{app.name}</Link>
                  <StatusBadge status={app.status} />
                </li>
              ))}
            </ul>
          )}
        </section>

        <section className="card">
          <h2>{t("home.recentActivity")}</h2>
          {activityList === null ? (
            <p className="muted" role="status">…</p>
          ) : activityList.length === 0 ? (
            <p className="muted">{t("home.noActivity")}</p>
          ) : (
            <ul className="activity-list">
              {activityList.map((entry) => (
                <li key={entry.id}>
                  <span className="mono small">{entry.action}</span>
                  <span className="small muted">{formatDateTime(entry.created_at)}</span>
                </li>
              ))}
            </ul>
          )}
        </section>
      </div>
    </>
  );
}

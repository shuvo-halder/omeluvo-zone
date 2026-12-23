"use client";

import Link from "next/link";
import { useAuth } from "@/lib/auth-context";
import { useT } from "@/lib/i18n";

function usagePercent(used: number, limit: number): number {
  if (limit <= 0) return used > 0 ? 100 : 0;
  return Math.min(100, Math.round((used / limit) * 100));
}

export default function DashboardPage() {
  const { user, plan, usage } = useAuth();
  const { t } = useT();

  // The layout guard guarantees these once authenticated; this is only
  // a type-narrowing fallback for the brief loading state.
  if (!user || !plan || !usage) return null;

  // Phase 2 wording: VPS (was nodes) and apps (was servers). Prefer the
  // new usage aliases when the API sends them, fall back to the old keys.
  const vpsUsed = usage.vps ?? usage.nodes;
  const vpsLimit = usage.vps_limit ?? usage.node_limit;
  const appsUsed = usage.apps ?? usage.servers;
  const appsLimit = usage.app_limit ?? usage.server_limit;
  const vpsFull = vpsUsed >= vpsLimit;
  const appsFull = appsUsed >= appsLimit;

  return (
    <>
      <div className="page-head">
        <h1>{t("home.title")}</h1>
        <p>{t("home.welcome", { name: user.name ? `, ${user.name}` : "", plan: plan.name })}</p>
      </div>

      <div className="grid grid-2">
        <section className="card">
          <p className="kpi-label">{t("nav.myVps")}</p>
          <p className="kpi-value">
            {vpsUsed}{" "}
            <span className="kpi-limit">{t("home.used", { limit: vpsLimit })}</span>
          </p>
          <div
            className="meter"
            role="progressbar"
            aria-valuenow={vpsUsed}
            aria-valuemin={0}
            aria-valuemax={vpsLimit}
            aria-label="VPS usage"
          >
            <div
              className={`meter-fill${vpsFull ? " meter-fill-full" : ""}`}
              style={{ width: `${usagePercent(vpsUsed, vpsLimit)}%` }}
            />
          </div>
          <p className="kpi-sub">
            {vpsFull
              ? t("home.vpsFull")
              : t("home.vpsSub")}
          </p>
        </section>

        <section className="card">
          <p className="kpi-label">{t("nav.apps")}</p>
          <p className="kpi-value">
            {appsUsed}{" "}
            <span className="kpi-limit">{t("home.used", { limit: appsLimit })}</span>
          </p>
          <div
            className="meter"
            role="progressbar"
            aria-valuenow={appsUsed}
            aria-valuemin={0}
            aria-valuemax={appsLimit}
            aria-label="App usage"
          >
            <div
              className={`meter-fill${appsFull ? " meter-fill-full" : ""}`}
              style={{
                width: `${usagePercent(appsUsed, appsLimit)}%`,
              }}
            />
          </div>
          <p className="kpi-sub">
            {appsFull
              ? t("home.appsFull")
              : t("home.appsSub")}
          </p>
        </section>
      </div>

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
    </>
  );
}

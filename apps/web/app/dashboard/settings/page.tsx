"use client";

import { useEffect, useState } from "react";
import { useAuth } from "@/lib/auth-context";
import { ApiError, updateProfile } from "@/lib/api";
import { useToast } from "@/components/ui";
import { LanguageToggle, useT } from "@/lib/i18n";
import SettingsPhase3 from "@/components/SettingsPhase3";
import SecuritySettings from "@/components/SecuritySettings";
import TeamSettings from "@/components/TeamSettings";
import DeveloperSettings from "@/components/DeveloperSettings";

export default function SettingsPage() {
  const { user, plan, refresh } = useAuth();
  const { t } = useT();
  const toast = useToast();
  const [name, setName] = useState("");
  const [savingName, setSavingName] = useState(false);
  useEffect(() => { setName(user?.name ?? ""); }, [user?.name]);

  if (!user) return null;

  return (
    <>
      <div className="page-head">
        <h1>{t("settings.title")}</h1>
        <p>{t("settings.subtitle")}</p>
      </div>

      <section className="card">
        <h2>{t("settings.account")}</h2>
        <dl className="meta-grid">
          <div>
            <dt>{t("settings.name")}</dt>
            <dd>{user.name || "—"}</dd>
          </div>
          <div>
            <dt>{t("settings.email")}</dt>
            <dd className="mono">{user.email}</dd>
          </div>
          <div>
            <dt>{t("settings.role")}</dt>
            <dd>
              <span className="badge">{user.role}</span>
            </dd>
          </div>
          <div>
            <dt>{t("settings.plan")}</dt>
            <dd>{plan ? `${plan.name} (${plan.slug})` : user.plan_slug}</dd>
          </div>
          <div>
            <dt>{t("settings.userId")}</dt>
            <dd className="mono">{user.id}</dd>
          </div>
        </dl>
      </section>

      <section className="card">
        <h2>{t("settings.profile")}</h2>
        <form
          className="inline-form"
          onSubmit={async (e) => {
            e.preventDefault();
            setSavingName(true);
            try {
              await updateProfile(name.trim());
              await refresh();
              toast(t("settings.nameSaved"));
            } catch (err) {
              toast(err instanceof ApiError ? err.message : "Could not save.", "error");
            } finally {
              setSavingName(false);
            }
          }}
        >
          <div className="field">
            <label htmlFor="display-name">{t("settings.displayName")}</label>
            <input
              id="display-name"
              className="input"
              value={name}
              maxLength={80}
              onChange={(e) => setName(e.target.value)}
              required
            />
          </div>
          <button type="submit" className="btn btn-primary" disabled={savingName || !name.trim()}>
            {t("settings.saveName")}
          </button>
        </form>
      </section>

      <section className="card">
        <h2>{t("settings.language")}</h2>
        <p className="muted">{t("settings.languageBody")}</p>
        <LanguageToggle />
      </section>

      <SecuritySettings />

      <TeamSettings />

      <DeveloperSettings />

      <SettingsPhase3 />
    </>
  );
}

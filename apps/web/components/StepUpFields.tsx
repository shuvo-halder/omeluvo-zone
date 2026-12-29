"use client";

/**
 * Step-up re-authentication fields (audit #77): sensitive actions
 * (2FA enroll/disable, API-key create, team-admin invite) require the
 * current password, plus a TOTP/recovery code when 2FA is enabled.
 * Backend: 403 step_up_required / email_not_verified.
 */

import { ApiError, type StepUpInput } from "@/lib/api";
import { useT, type Translate } from "@/lib/i18n";

export type { StepUpInput };

export const emptyStepUp: StepUpInput = { password: "", code: "" };

/** Map step-up / verified-email error codes to clear copy. */
export function stepUpErrText(err: unknown, t: Translate): string {
  if (err instanceof ApiError) {
    if (err.code === "step_up_required") return t("stepup.required");
    if (err.code === "email_not_verified") return t("stepup.emailNotVerified");
    return err.message;
  }
  return "Something went wrong. Please try again.";
}

export default function StepUpFields({
  idPrefix,
  value,
  onChange,
  totpEnabled,
  hint,
}: {
  idPrefix: string;
  value: StepUpInput;
  onChange: (next: StepUpInput) => void;
  /** Show the authenticator-code field (2FA on, or unknown). */
  totpEnabled: boolean;
  hint?: string;
}) {
  const { t } = useT();
  return (
    <>
      <p className="muted small">{hint ?? t("stepup.hint")}</p>
      <div className="field">
        <label htmlFor={`${idPrefix}-password`}>{t("stepup.password")}</label>
        <input
          id={`${idPrefix}-password`}
          className="input"
          type="password"
          autoComplete="current-password"
          value={value.password}
          onChange={(e) => onChange({ ...value, password: e.target.value })}
        />
      </div>
      {totpEnabled ? (
        <div className="field">
          <label htmlFor={`${idPrefix}-code`}>{t("stepup.code")}</label>
          <input
            id={`${idPrefix}-code`}
            className="input"
            type="text"
            inputMode="numeric"
            autoComplete="one-time-code"
            value={value.code}
            onChange={(e) => onChange({ ...value, code: e.target.value })}
            placeholder={t("stepup.codePlaceholder")}
          />
        </div>
      ) : null}
    </>
  );
}

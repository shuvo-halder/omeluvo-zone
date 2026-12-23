"use client";

/**
 * Shared Phase 2 pieces for the Apps pages: the one-time credentials
 * panel, DNS guidance, env key=value row editor, and status badges.
 */

import Link from "next/link";
import { useState } from "react";
import type { CredentialsOnce, DnsGuidance } from "@/lib/api";

export function statusBadgeClass(status: string): string {
  if (status === "online" || status === "running") return "badge badge-online";
  if (status === "error") return "badge badge-error";
  if (status === "degraded") return "badge badge-pending";
  if (status === "offline" || status === "stopped") return "badge badge-muted";
  return "badge badge-pending";
}

function CopyButton({ text, label = "Copy" }: { text: string; label?: string }) {
  const [copied, setCopied] = useState(false);
  async function handleCopy(): Promise<void> {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
    } catch {
      // Clipboard can be unavailable; the value stays visible/selectable.
      setCopied(false);
    }
  }
  return (
    <button
      type="button"
      className="btn btn-ghost btn-sm"
      onClick={() => void handleCopy()}
    >
      {copied ? "Copied ✓" : label}
    </button>
  );
}

/** Flatten credentials_once into displayable label/value rows. */
function credentialRows(credentials: CredentialsOnce): { label: string; value: string }[] {
  const rows: { label: string; value: string }[] = [];
  const known: [string, string][] = [
    ["connection_string", "Connection string"],
    ["admin_user", "Admin user"],
    ["admin_password", "Admin password"],
    ["username", "Username"],
    ["password", "Password"],
  ];
  const seen = new Set<string>(["note"]);
  for (const [key, label] of known) {
    const value = credentials[key];
    if (typeof value === "string" && value) {
      rows.push({ label, value });
      seen.add(key);
    }
  }
  for (const [key, value] of Object.entries(credentials)) {
    if (seen.has(key)) continue;
    if (typeof value === "string" && value) {
      rows.push({ label: key.replace(/_/g, " "), value });
    } else if (typeof value === "number" || typeof value === "boolean") {
      rows.push({ label: key.replace(/_/g, " "), value: String(value) });
    }
  }
  return rows;
}

/**
 * Shown exactly once after app creation. The credentials live only in
 * component state — never persisted — and are gone on dismiss/navigation.
 */
export function CredentialsOncePanel({
  credentials,
  appId,
  appName,
  onDismiss,
}: {
  credentials: CredentialsOnce;
  appId: string;
  appName: string;
  onDismiss: () => void;
}) {
  const rows = credentialRows(credentials);
  const copyAll = rows.map((row) => `${row.label}: ${row.value}`).join("\n");
  return (
    <section className="card credentials-panel" aria-label="One-time credentials">
      <div className="code-block-head">
        <h2 style={{ margin: 0 }}>Save your credentials for {appName}</h2>
        <button type="button" className="btn btn-ghost btn-sm" onClick={onDismiss}>
          Dismiss
        </button>
      </div>
      <div className="alert alert-error" role="alert" style={{ marginTop: "0.8rem" }}>
        ⚠ Shown only once — copy these now and store them somewhere safe.
        They will not be shown again and cannot be recovered from the panel.
      </div>
      {rows.length > 0 ? (
        <dl className="meta-grid" style={{ marginBottom: "1rem" }}>
          {rows.map((row) => (
            <div key={row.label}>
              <dt>{row.label}</dt>
              <dd className="mono">{row.value}</dd>
            </div>
          ))}
        </dl>
      ) : null}
      {credentials.note ? <p className="muted small">{credentials.note}</p> : null}
      <div className="actions-row">
        {copyAll ? <CopyButton text={copyAll} label="Copy all" /> : null}
        <Link href={`/dashboard/apps/${appId}`} className="btn btn-primary btn-sm">
          Open app
        </Link>
      </div>
    </section>
  );
}

/** DNS record instructions returned when a domain is attached. */
export function DnsGuidancePanel({
  dns,
  onDismiss,
}: {
  dns: DnsGuidance;
  onDismiss?: () => void;
}) {
  return (
    <div className="dns-panel" role="status">
      <div className="code-block-head">
        <span className="mono">DNS setup</span>
        {onDismiss ? (
          <button type="button" className="btn btn-ghost btn-sm" onClick={onDismiss}>
            Dismiss
          </button>
        ) : null}
      </div>
      <p className="small muted">
        Add this record at your DNS provider (e.g. Cloudflare), then wait for
        it to propagate — HTTPS is issued automatically once DNS points here.
      </p>
      <div className="table-wrap">
        <table>
          <thead>
            <tr>
              <th scope="col">Type</th>
              <th scope="col">Host / Name</th>
              <th scope="col">Value</th>
              <th scope="col" aria-label="Copy" />
            </tr>
          </thead>
          <tbody>
            <tr>
              <td className="mono">{dns.record_type}</td>
              <td className="mono">{dns.host}</td>
              <td className="mono">{dns.value}</td>
              <td>
                <CopyButton text={dns.value} />
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      {dns.note ? <p className="small muted" style={{ marginTop: "0.6rem" }}>{dns.note}</p> : null}
    </div>
  );
}

export interface EnvRow {
  key: string;
  value: string;
}

export function envToRows(env: Record<string, string>): EnvRow[] {
  return Object.entries(env).map(([key, value]) => ({ key, value }));
}

export function rowsToEnv(rows: EnvRow[]): Record<string, string> {
  const env: Record<string, string> = {};
  for (const row of rows) {
    const key = row.key.trim();
    if (key) env[key] = row.value;
  }
  return env;
}

/** Editable key=value rows with add/remove, shared by create + detail. */
export function EnvRowsEditor({
  rows,
  onChange,
  idPrefix,
}: {
  rows: EnvRow[];
  onChange: (rows: EnvRow[]) => void;
  idPrefix: string;
}) {
  function update(index: number, patch: Partial<EnvRow>): void {
    onChange(rows.map((row, i) => (i === index ? { ...row, ...patch } : row)));
  }
  return (
    <div className="env-rows">
      {rows.map((row, index) => (
        <div className="env-row" key={index}>
          <input
            id={`${idPrefix}-key-${index}`}
            className="input mono"
            value={row.key}
            onChange={(event) => update(index, { key: event.target.value })}
            placeholder="KEY"
            aria-label={`Environment variable name ${index + 1}`}
          />
          <input
            id={`${idPrefix}-value-${index}`}
            className="input mono"
            value={row.value}
            onChange={(event) => update(index, { value: event.target.value })}
            placeholder="value"
            aria-label={`Environment variable value ${index + 1}`}
          />
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            aria-label={`Remove variable ${row.key || index + 1}`}
            onClick={() => onChange(rows.filter((_, i) => i !== index))}
          >
            ✕
          </button>
        </div>
      ))}
      <button
        type="button"
        className="btn btn-ghost btn-sm"
        onClick={() => onChange([...rows, { key: "", value: "" }])}
      >
        + Add variable
      </button>
    </div>
  );
}

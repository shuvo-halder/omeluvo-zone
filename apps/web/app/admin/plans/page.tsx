"use client";
import { useCallback, useEffect, useState } from "react";
import {
  ApiError, adminCreatePlan, adminPlans, adminUpdatePlan, type Plan,
} from "@/lib/api";
import { SkeletonCards, useToast } from "@/components/ui";

type Draft = Record<string, string>;

/**
 * Issue #68 validation: every field required, limits are
 * non-negative integers, prices are non-negative numbers. Returns an
 * error message, or null when the draft is safe to send. (Number("")
 * is 0, so emptiness is checked on the raw string first.)
 */
function validatePlanFields(fields: {
  name: string;
  limits: Array<[string, string]>; // [label, raw value]
  prices: Array<[string, string]>;
}): string | null {
  if (!fields.name.trim()) return "Name is required.";
  for (const [label, raw] of fields.limits) {
    if (raw.trim() === "") return `${label} is required.`;
    const value = Number(raw);
    if (!Number.isFinite(value) || value < 0 || !Number.isInteger(value)) {
      return `${label} must be a whole number of 0 or more.`;
    }
  }
  for (const [label, raw] of fields.prices) {
    if (raw.trim() === "") return `${label} is required.`;
    const value = Number(raw);
    if (!Number.isFinite(value) || value < 0) {
      return `${label} must be 0 or more.`;
    }
  }
  return null;
}

export default function AdminPlansPage() {
  const toast = useToast();
  const [plans, setPlans] = useState<Plan[] | null>(null);
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  // Busy guard: "save:<slug>" | "create" while a request is in flight.
  const [busy, setBusy] = useState<string | null>(null);
  const load = useCallback(async () => {
    try {
      const result = await adminPlans();
      setPlans(result.plans);
      const d: Record<string, Draft> = {};
      for (const p of result.plans) {
        d[p.slug] = {
          name: p.name, node_limit: String(p.node_limit), server_limit: String(p.server_limit),
          subuser_limit: String(p.subuser_limit), backup_limit: String(p.backup_limit ?? 3),
          price_usd: String((p.price_usd_cents ?? 0) / 100),
          price_bdt: String((p.price_bdt_paisa ?? 0) / 100),
          is_active: p.is_active === false ? "false" : "true",
        };
      }
      setDrafts(d);
    } catch (e) { setError(e instanceof ApiError ? e.message : "Could not load plans."); }
  }, []);
  useEffect(() => { void load(); }, [load]);

  async function save(slug: string) {
    if (busy !== null) return;
    const d = drafts[slug] ?? ({} as Draft);
    const invalid = validatePlanFields({
      name: d.name ?? "",
      limits: [
        ["VPS limit", d.node_limit ?? ""], ["App limit", d.server_limit ?? ""],
        ["Subusers", d.subuser_limit ?? ""], ["Backups", d.backup_limit ?? ""],
      ],
      prices: [["Price USD/mo", d.price_usd ?? ""], ["Price BDT/mo", d.price_bdt ?? ""]],
    });
    if (invalid) { setError(`Plan ${slug}: ${invalid}`); setNotice(null); return; }
    setBusy(`save:${slug}`); setError(null); setNotice(null);
    try {
      await adminUpdatePlan(slug, {
        name: d.name.trim(), node_limit: Number(d.node_limit), server_limit: Number(d.server_limit),
        subuser_limit: Number(d.subuser_limit), backup_limit: Number(d.backup_limit),
        price_usd_cents: Math.round(Number(d.price_usd) * 100),
        price_bdt_paisa: Math.round(Number(d.price_bdt) * 100),
        is_active: d.is_active === "true",
      });
      setNotice(`Plan ${slug} saved.`); toast(`Plan ${slug} saved.`);
      await load();
    } catch (e) { setError(e instanceof ApiError ? e.message : "Save failed."); }
    finally { setBusy(null); }
  }

  return (
    <>
      <div className="page-head"><h1>Plans</h1><p>Limits and draft prices. Edits survive restarts.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {notice ? <div className="alert alert-success" role="status">{notice}</div> : null}
      {plans === null ? <SkeletonCards count={3} /> : plans.map((p) => {
        const d = drafts[p.slug] ?? ({} as Draft);
        const set = (k: string, v: string) => setDrafts((prev) => ({ ...prev, [p.slug]: { ...prev[p.slug], [k]: v } }));
        const saving = busy === `save:${p.slug}`;
        return (
          <section key={p.slug} className="card" style={{ marginBottom: "1rem" }}>
            <h2>{p.name} <span className="mono small muted">{p.slug}</span></h2>
            <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit,minmax(140px,1fr))", gap: "0.75rem" }}>
              {([["name", "Name", "text", undefined], ["node_limit", "VPS limit", "number", "1"], ["server_limit", "App limit", "number", "1"],
                 ["subuser_limit", "Subusers", "number", "1"], ["backup_limit", "Backups", "number", "1"],
                 ["price_usd", "Price USD/mo", "number", "0.01"], ["price_bdt", "Price BDT/mo", "number", "0.01"]] as const).map(([k, label, type, step]) => (
                <label key={k}>{label}<br />
                  <input value={d[k] ?? ""} type={type} step={step} min={type === "number" ? "0" : undefined}
                    required disabled={busy !== null}
                    onChange={(e) => set(k, e.target.value)} style={{ width: "100%" }} />
                </label>
              ))}
              <label>Active<br />
                <select value={d.is_active ?? "true"} disabled={busy !== null} onChange={(e) => set("is_active", e.target.value)}>
                  <option value="true">yes</option><option value="false">no</option>
                </select>
              </label>
            </div>
            <p>
              <button type="button" className="btn btn-primary btn-sm" disabled={busy !== null}
                onClick={() => void save(p.slug)}>
                {saving ? "Saving…" : `Save ${p.slug}`}
              </button>
            </p>
          </section>
        );
      })}
      <section className="card">
        <h2>New plan</h2>
        <form onSubmit={async (e) => {
          e.preventDefault();
          if (busy !== null) return;
          const form = new FormData(e.currentTarget);
          const raw = (key: string) => String(form.get(key) ?? "");
          const slug = raw("slug").trim();
          if (!slug) { setError("New plan: slug is required."); setNotice(null); return; }
          const invalid = validatePlanFields({
            name: raw("name"),
            limits: [["VPS limit", raw("node_limit")], ["App limit", raw("server_limit")]],
            prices: [["Price USD/mo", raw("price_usd")], ["Price BDT/mo", raw("price_bdt")]],
          });
          if (invalid) { setError(`New plan: ${invalid}`); setNotice(null); return; }
          setBusy("create"); setError(null); setNotice(null);
          try {
            await adminCreatePlan({
              slug, name: raw("name").trim(),
              node_limit: Number(raw("node_limit")), server_limit: Number(raw("server_limit")),
              subuser_limit: 2, backup_limit: 3,
              price_usd_cents: Math.round(Number(raw("price_usd")) * 100),
              price_bdt_paisa: Math.round(Number(raw("price_bdt")) * 100),
              is_active: true,
            });
            setNotice("Plan created."); toast("Plan created."); await load();
          } catch (err) { setError(err instanceof ApiError ? err.message : "Create failed."); }
          finally { setBusy(null); }
        }}>
          <p>
            <input name="slug" placeholder="slug" required disabled={busy !== null} />{" "}
            <input name="name" placeholder="Name" required disabled={busy !== null} />{" "}
            <input name="node_limit" type="number" min="0" step="1" placeholder="VPS" required disabled={busy !== null} style={{ width: 80 }} />{" "}
            <input name="server_limit" type="number" min="0" step="1" placeholder="Apps" required disabled={busy !== null} style={{ width: 80 }} />{" "}
            <input name="price_usd" type="number" min="0" step="0.01" placeholder="USD" required disabled={busy !== null} style={{ width: 90 }} />{" "}
            <input name="price_bdt" type="number" min="0" step="0.01" placeholder="BDT" required disabled={busy !== null} style={{ width: 90 }} />{" "}
            <button type="submit" className="btn btn-primary btn-sm" disabled={busy !== null}>
              {busy === "create" ? "Creating…" : "Create"}
            </button>
          </p>
        </form>
      </section>
    </>
  );
}

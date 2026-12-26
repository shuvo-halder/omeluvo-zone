"use client";
import { useCallback, useEffect, useState } from "react";
import {
  ApiError, adminCreatePlan, adminPlans, adminUpdatePlan, type Plan,
} from "@/lib/api";
import { SkeletonCards, useToast } from "@/components/ui";

type Draft = Record<string, string>;

export default function AdminPlansPage() {
  const toast = useToast();
  const [plans, setPlans] = useState<Plan[] | null>(null);
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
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
    const d = drafts[slug];
    try {
      await adminUpdatePlan(slug, {
        name: d.name, node_limit: Number(d.node_limit), server_limit: Number(d.server_limit),
        subuser_limit: Number(d.subuser_limit), backup_limit: Number(d.backup_limit),
        price_usd_cents: Math.round(Number(d.price_usd) * 100),
        price_bdt_paisa: Math.round(Number(d.price_bdt) * 100),
        is_active: d.is_active === "true",
      });
      setNotice(`Plan ${slug} saved.`); toast(`Plan ${slug} saved.`);
      await load();
    } catch (e) { setError(e instanceof ApiError ? e.message : "Save failed."); }
  }

  return (
    <>
      <div className="page-head"><h1>Plans</h1><p>Limits and draft prices. Edits survive restarts.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {notice ? <div className="alert alert-success" role="status">{notice}</div> : null}
      {plans === null ? <SkeletonCards count={3} /> : plans.map((p) => {
        const d = drafts[p.slug] ?? ({} as Draft);
        const set = (k: string, v: string) => setDrafts((prev) => ({ ...prev, [p.slug]: { ...prev[p.slug], [k]: v } }));
        return (
          <section key={p.slug} className="card" style={{ marginBottom: "1rem" }}>
            <h2>{p.name} <span className="mono small muted">{p.slug}</span></h2>
            <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit,minmax(140px,1fr))", gap: "0.75rem" }}>
              {([["name", "Name"], ["node_limit", "VPS limit"], ["server_limit", "App limit"],
                 ["subuser_limit", "Subusers"], ["backup_limit", "Backups"],
                 ["price_usd", "Price USD/mo"], ["price_bdt", "Price BDT/mo"]] as const).map(([k, label]) => (
                <label key={k}>{label}<br />
                  <input value={d[k] ?? ""} onChange={(e) => set(k, e.target.value)} style={{ width: "100%" }} />
                </label>
              ))}
              <label>Active<br />
                <select value={d.is_active ?? "true"} onChange={(e) => set("is_active", e.target.value)}>
                  <option value="true">yes</option><option value="false">no</option>
                </select>
              </label>
            </div>
            <p><button type="button" className="btn btn-primary btn-sm" onClick={() => void save(p.slug)}>Save {p.slug}</button></p>
          </section>
        );
      })}
      <section className="card">
        <h2>New plan</h2>
        <form onSubmit={async (e) => {
          e.preventDefault();
          const form = new FormData(e.currentTarget);
          try {
            await adminCreatePlan({
              slug: String(form.get("slug")), name: String(form.get("name")),
              node_limit: Number(form.get("node_limit")), server_limit: Number(form.get("server_limit")),
              subuser_limit: 2, backup_limit: 3,
              price_usd_cents: Math.round(Number(form.get("price_usd")) * 100),
              price_bdt_paisa: Math.round(Number(form.get("price_bdt")) * 100),
              is_active: true,
            });
            setNotice("Plan created."); toast("Plan created."); await load();
          } catch (err) { setError(err instanceof ApiError ? err.message : "Create failed."); }
        }}>
          <p>
            <input name="slug" placeholder="slug" required />{" "}
            <input name="name" placeholder="Name" required />{" "}
            <input name="node_limit" type="number" min="0" placeholder="VPS" required style={{ width: 80 }} />{" "}
            <input name="server_limit" type="number" min="0" placeholder="Apps" required style={{ width: 80 }} />{" "}
            <input name="price_usd" type="number" step="0.01" placeholder="USD" required style={{ width: 90 }} />{" "}
            <input name="price_bdt" type="number" step="0.01" placeholder="BDT" required style={{ width: 90 }} />{" "}
            <button type="submit" className="btn btn-primary btn-sm">Create</button>
          </p>
        </form>
      </section>
    </>
  );
}

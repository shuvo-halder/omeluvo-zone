"use client";
import { useCallback, useEffect, useState } from "react";
import { ApiError, adminSettings, adminUpdateSettings } from "@/lib/api";

export default function AdminSettingsPage() {
  const [settings, setSettings] = useState<Record<string, any> | null>(null);
  const [siteName, setSiteName] = useState("");
  const [banner, setBanner] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const load = useCallback(async () => {
    try {
      const s = await adminSettings();
      setSettings(s); setSiteName(s.site_name ?? ""); setBanner(s.announcement_banner ?? "");
    } catch (e) { setError(e instanceof ApiError ? e.message : "Could not load settings."); }
  }, []);
  useEffect(() => { void load(); }, [load]);
  return (
    <>
      <div className="page-head"><h1>System Settings</h1>
        <p>Gateway credentials live in server env (masked here); banner/site name are editable.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {notice ? <div className="alert alert-success" role="status">{notice}</div> : null}
      <section className="card"><h2>Panel</h2>
        <form onSubmit={async (e) => {
          e.preventDefault();
          try {
            setSettings(await adminUpdateSettings({ site_name: siteName, announcement_banner: banner }));
            setNotice("Settings saved.");
          } catch (err) { setError(err instanceof ApiError ? err.message : "Save failed."); }
        }}>
          <p><label>Site name<br /><input value={siteName} onChange={(e) => setSiteName(e.target.value)} /></label></p>
          <p><label>Announcement banner (customer panel)<br />
            <input value={banner} onChange={(e) => setBanner(e.target.value)} style={{ width: "100%" }} /></label></p>
          <button type="submit" className="btn btn-primary btn-sm">Save</button>
        </form>
      </section>
      {settings ? (
        <section className="card" style={{ marginTop: "1.25rem" }}>
          <h2>Gateways (env-configured, masked)</h2>
          <pre style={{ overflowX: "auto" }}>{JSON.stringify({
            app_env: settings.app_env,
            gateways: settings.gateways,
            gateway_config_masked: settings.gateway_config_masked,
            webhook_urls: settings.webhook_urls,
          }, null, 2)}</pre>
          <p className="small muted">Setup steps: docs/PHASE4.md in the repo.</p>
        </section>
      ) : null}
    </>
  );
}

"use client";

/**
 * Phase 3 app-detail panels: file manager, web terminal (xterm.js),
 * backups + schedules, metrics chart, cron jobs.
 */

import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import {
  ApiError,
  appMetrics,
  createBackup,
  createBackupSchedule,
  createCronJob,
  deleteBackup,
  deleteBackupSchedule,
  deleteCronJob,
  startBackupDownload,
  fileOp,
  formatDateTime,
  listBackups,
  listCronJobs,
  restoreBackup,
  terminalSocketUrl,
  type AppVolume,
  type Backup,
  type BackupSchedule,
  type CronJob,
  type FileEntry,
  type MetricPoint,
} from "@/lib/api";
import { useConfirm } from "@/components/ui";
import { useVisiblePolling } from "@/lib/useVisiblePolling";

function errText(err: unknown, fallback: string): string {
  return err instanceof ApiError ? err.message : fallback;
}

function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1024 * 1024)).toFixed(1)} MB`;
}

function saveBase64(filename: string, b64: string) {
  const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
  const url = URL.createObjectURL(new Blob([bytes]));
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(url);
}

/* ---------------- File manager ---------------- */

export function FilesPanel({ appId }: { appId: string }) {
  const confirm = useConfirm();
  const [volumes, setVolumes] = useState<AppVolume[]>([]);
  const [volume, setVolume] = useState("");
  const [path, setPath] = useState("");
  const [entries, setEntries] = useState<FileEntry[]>([]);
  const [editing, setEditing] = useState<{ path: string; content: string } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [renaming, setRenaming] = useState<{ path: string; value: string } | null>(null);
  const [newFolder, setNewFolder] = useState<string | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);

  const list = useCallback(
    async (vol: string, p: string) => {
      setBusy(true);
      setError(null);
      try {
        const res = await fileOp<{ entries: FileEntry[] }>(appId, {
          op: "list",
          volume: vol,
          path: p,
        });
        setEntries(res.entries ?? []);
        setPath(p);
      } catch (err) {
        setError(errText(err, "Could not list files (agent offline?)."));
      } finally {
        setBusy(false);
      }
    },
    [appId],
  );

  useEffect(() => {
    void (async () => {
      try {
        const res = await fileOp<{ volumes: AppVolume[] }>(appId, { op: "volumes" });
        setVolumes(res.volumes ?? []);
        const first = res.volumes?.[0]?.name ?? "";
        setVolume(first);
        if (first) await list(first, "");
      } catch (err) {
        setError(errText(err, "File manager unavailable (agent offline?)."));
      }
    })();
  }, [appId, list]);

  async function open(entry: FileEntry) {
    if (entry.is_dir) {
      await list(volume, entry.path);
      return;
    }
    try {
      const res = await fileOp<{ content: string }>(appId, {
        op: "read",
        volume,
        path: entry.path,
      });
      setEditing({ path: entry.path, content: res.content });
    } catch (err) {
      setError(errText(err, "Could not open file."));
    }
  }

  async function save() {
    if (!editing) return;
    setBusy(true);
    try {
      await fileOp(appId, { op: "write", volume, path: editing.path, content: editing.content });
      setEditing(null);
      await list(volume, path);
    } catch (err) {
      setError(errText(err, "Save failed."));
    } finally {
      setBusy(false);
    }
  }

  async function act(op: string, entry: FileEntry) {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      if (op === "download") {
        const res = await fileOp<{ data_b64: string; filename: string }>(appId, {
          op, volume, path: entry.path,
        });
        saveBase64(res.filename, res.data_b64);
        return;
      }
      if (op === "delete" && !(await confirm({ message: `Delete ${entry.path}?`, confirmLabel: "Delete", danger: true }))) return;
      await fileOp(appId, { op, volume, path: entry.path });
      await list(volume, path);
    } catch (err) {
      setError(errText(err, "Operation failed."));
    } finally {
      setBusy(false);
    }
  }

  async function submitRename() {
    if (!renaming || busy) return;
    const to = renaming.value.trim();
    if (!to || to === renaming.path) { setRenaming(null); return; }
    setBusy(true);
    setError(null);
    try {
      await fileOp(appId, { op: "rename", volume, path: renaming.path, to });
      setRenaming(null);
      await list(volume, path);
    } catch (err) {
      setError(errText(err, "Rename failed."));
    } finally {
      setBusy(false);
    }
  }

  async function submitMkdir() {
    if (newFolder === null || busy) return;
    const name = newFolder.trim();
    if (!name) { setNewFolder(null); return; }
    setBusy(true);
    setError(null);
    try {
      await fileOp(appId, { op: "mkdir", volume, path: path ? `${path}/${name}` : name });
      setNewFolder(null);
      await list(volume, path);
    } catch (err) {
      setError(errText(err, "Mkdir failed."));
    } finally {
      setBusy(false);
    }
  }

  async function onUpload(file: File) {
    if (busy) return;
    if (file.size > 50 * 1024 * 1024) {
      setError("Upload limit is 50 MB.");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const buf = new Uint8Array(await file.arrayBuffer());
      let binary = "";
      buf.forEach((b) => { binary += String.fromCharCode(b); });
      await fileOp(appId, {
        op: "upload",
        volume,
        path: path ? `${path}/${file.name}` : file.name,
        data_b64: btoa(binary),
      });
      await list(volume, path);
    } catch (err) {
      setError(errText(err, "Upload failed."));
    } finally {
      setBusy(false);
    }
  }

  const parent = path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : "";

  return (
    <section className="card" aria-label="Files">
      <h2>Files</h2>
      {error ? <div className="alert alert-error">{error}</div> : null}
      <div className="actions-row">
        <select
          className="input"
          value={volume}
          onChange={(e) => { setVolume(e.target.value); void list(e.target.value, ""); }}
          aria-label="Volume"
        >
          {volumes.map((v) => (
            <option key={v.name} value={v.name}>
              {v.name} ({v.mount})
            </option>
          ))}
        </select>
        <span className="mono small">/{path}</span>
        <span style={{ flex: 1 }} />
        <button type="button" className="btn btn-ghost btn-sm" disabled={busy || !path}
          onClick={() => void list(volume, parent)}>
          ↑ Up
        </button>
        <button type="button" className="btn btn-ghost btn-sm" disabled={busy}
          onClick={() => setNewFolder(newFolder === null ? "" : null)}>
          New folder
        </button>
        <button type="button" className="btn btn-ghost btn-sm" disabled={busy}
          onClick={() => fileInput.current?.click()}>
          Upload
        </button>
        <input ref={fileInput} type="file" hidden
          onChange={(e) => { const f = e.target.files?.[0]; if (f) void onUpload(f); e.target.value = ""; }} />
      </div>
      {newFolder !== null ? (
        <form className="actions-row" style={{ marginTop: "0.75rem" }}
          onSubmit={(e) => { e.preventDefault(); void submitMkdir(); }}>
          <input className="input mono" autoFocus placeholder="New folder name" value={newFolder}
            aria-label="New folder name"
            onChange={(e) => setNewFolder(e.target.value)} />
          <button type="submit" className="btn btn-primary btn-sm" disabled={busy || !newFolder.trim()}>
            Create folder
          </button>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNewFolder(null)}>
            Cancel
          </button>
        </form>
      ) : null}
      {renaming ? (
        <form className="actions-row" style={{ marginTop: "0.75rem" }}
          onSubmit={(e) => { e.preventDefault(); void submitRename(); }}>
          <input className="input mono" autoFocus placeholder="New path" value={renaming.value}
            aria-label="New path"
            onChange={(e) => setRenaming({ ...renaming, value: e.target.value })} />
          <button type="submit" className="btn btn-primary btn-sm" disabled={busy || !renaming.value.trim()}>
            Rename
          </button>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setRenaming(null)}>
            Cancel
          </button>
        </form>
      ) : null}
      {editing ? (
        <div style={{ marginTop: "0.75rem" }}>
          <p className="mono small">{editing.path}</p>
          <textarea className="input mono" rows={16} value={editing.content}
            onChange={(e) => setEditing({ ...editing, content: e.target.value })} />
          <div className="actions-row" style={{ marginTop: "0.5rem" }}>
            <button type="button" className="btn btn-primary btn-sm" disabled={busy} onClick={() => void save()}>
              Save
            </button>
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setEditing(null)}>
              Cancel
            </button>
          </div>
        </div>
      ) : (
        <div className="table-wrap" style={{ marginTop: "0.75rem" }}>
          <table>
            <thead>
              <tr><th>Name</th><th>Size</th><th>Modified</th><th /></tr>
            </thead>
            <tbody>
              {entries.map((entry) => (
                <tr key={entry.path}>
                  <td>
                    <button type="button" className="btn btn-ghost btn-sm mono"
                      onClick={() => void open(entry)}>
                      {entry.is_dir ? "📁 " : ""}{entry.name}
                    </button>
                  </td>
                  <td className="small">{entry.is_dir ? "—" : formatBytes(entry.size)}</td>
                  <td className="small">{formatDateTime(entry.mod_time)}</td>
                  <td>
                    {!entry.is_dir ? (
                      <button type="button" className="btn btn-ghost btn-sm" disabled={busy}
                        onClick={() => void act("download", entry)}>Download</button>
                    ) : null}
                    <button type="button" className="btn btn-ghost btn-sm" disabled={busy}
                      onClick={() => setRenaming({ path: entry.path, value: entry.path })}>Rename</button>
                    <button type="button" className="btn btn-danger btn-sm" disabled={busy}
                      onClick={() => void act("delete", entry)}>Delete</button>
                  </td>
                </tr>
              ))}
              {entries.length === 0 ? (
                <tr><td colSpan={4} className="muted small">Empty directory.</td></tr>
              ) : null}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

/* ---------------- Terminal ---------------- */

export function TerminalPanel({ appId }: { appId: string }) {
  const hostRef = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [status, setStatus] = useState("closed");

  useEffect(() => {
    if (!open || !hostRef.current) return;
    let disposed = false;
    let ws: WebSocket | null = null;
    let term: { dispose: () => void } | null = null;
    void (async () => {
      const [{ Terminal }, { FitAddon }] = await Promise.all([
        import("@xterm/xterm"),
        import("@xterm/addon-fit"),
      ]);
      if (disposed || !hostRef.current) return;
      const t = new Terminal({ cursorBlink: true, fontSize: 13, theme: { background: "#07152E" } });
      const fit = new FitAddon();
      t.loadAddon(fit);
      t.open(hostRef.current);
      fit.fit();
      term = t;
      let url: string;
      try {
        url = await terminalSocketUrl(appId);
      } catch {
        if (!disposed) setStatus("closed");
        return;
      }
      if (disposed) return;
      ws = new WebSocket(url);
      setStatus("connecting…");
      ws.onopen = () => {
        ws?.send(JSON.stringify({ type: "resize", cols: t.cols, rows: t.rows }));
      };
      ws.onmessage = (event) => {
        try {
          const msg = JSON.parse(event.data as string) as {
            event?: string; data_b64?: string; error?: string;
          };
          if (msg.event === "terminal_ready") setStatus("connected");
          if (msg.event === "terminal_data" && msg.data_b64) {
            t.write(Uint8Array.from(atob(msg.data_b64), (c) => c.charCodeAt(0)));
          }
          if (msg.event === "terminal_closed") {
            setStatus("closed");
            if (msg.error) t.writeln(`\r\n[omeluvo] ${msg.error}`);
          }
        } catch { /* ignore */ }
      };
      ws.onclose = () => setStatus("closed");
      t.onData((data) => {
        if (ws?.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: "input", data: btoa(data) }));
        }
      });
      t.onResize(({ cols, rows }) => {
        if (ws?.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: "resize", cols, rows }));
        }
      });
    })();
    return () => {
      disposed = true;
      ws?.close();
      term?.dispose();
      setStatus("closed");
    };
  }, [open, appId]);

  return (
    <section className="card" aria-label="Terminal">
      <div className="actions-row" style={{ alignItems: "center" }}>
        <h2 style={{ margin: 0 }}>Terminal</h2>
        <span className="muted small">container shell · {status}</span>
        <span style={{ flex: 1 }} />
        <button type="button" className="btn btn-ghost btn-sm" onClick={() => setOpen(!open)}>
          {open ? "Close terminal" : "Open terminal"}
        </button>
      </div>
      {open ? (
        <div ref={hostRef} style={{ height: 360, marginTop: "0.75rem", background: "#07152E", padding: 8 }} />
      ) : (
        <p className="muted small">Shell inside the app container (bash if present, else sh). Sessions time out after 30 minutes and are audit-logged.</p>
      )}
    </section>
  );
}

/* ---------------- Backups ---------------- */

export function BackupsPanel({ appId }: { appId: string }) {
  const confirm = useConfirm();
  const [backups, setBackups] = useState<Backup[]>([]);
  const [schedules, setSchedules] = useState<BackupSchedule[]>([]);
  const [storage, setStorage] = useState("local");
  const [cron, setCron] = useState("0 3 * * *");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const reload = useCallback(async () => {
    try {
      const res = await listBackups(appId);
      setBackups(res.backups ?? []);
      setSchedules(res.schedules ?? []);
    } catch (err) {
      setError(errText(err, "Could not load backups."));
    }
  }, [appId]);

  useEffect(() => { void reload(); }, [reload]);
  useVisiblePolling(
    reload,
    4000,
    backups.some((b) => b.status === "pending" || b.status === "running"),
  );

  async function act(fn: () => Promise<unknown>) {
    setBusy(true);
    setError(null);
    try {
      await fn();
      await reload();
    } catch (err) {
      setError(errText(err, "Backup operation failed."));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="card" aria-label="Backups">
      <h2>Backups</h2>
      {error ? <div className="alert alert-error">{error}</div> : null}
      <div className="actions-row">
        <select className="input" value={storage} onChange={(e) => setStorage(e.target.value)} aria-label="Storage">
          <option value="local">On this VPS</option>
          <option value="s3">My S3 bucket</option>
        </select>
        <button type="button" className="btn btn-primary btn-sm" disabled={busy}
          onClick={() => void act(() => createBackup(appId, storage))}>
          Back up now
        </button>
        <span className="muted small">Volumes + database dump, tar.gz. Retention follows your plan.</span>
      </div>
      <div className="table-wrap" style={{ marginTop: "0.75rem" }}>
        <table>
          <thead><tr><th>Name</th><th>Storage</th><th>Size</th><th>Status</th><th>Created</th><th /></tr></thead>
          <tbody>
            {backups.map((b) => (
              <tr key={b.id}>
                <td>{b.name}{b.error ? <div className="small" style={{ color: "var(--danger, #f66)" }}>{b.error}</div> : null}</td>
                <td>{b.storage}</td>
                <td>{b.size_bytes ? formatBytes(b.size_bytes) : "—"}</td>
                <td><span className="badge badge-muted">{b.status}</span></td>
                <td className="small">{formatDateTime(b.created_at)}</td>
                <td>
                  <button type="button" className="btn btn-ghost btn-sm" disabled={busy || b.status !== "completed"}
                    onClick={() => { void confirm({ message: "Restore this backup? Current app data will be replaced.", confirmLabel: "Restore", danger: true }).then((ok) => { if (ok) void act(() => restoreBackup(appId, b.id)); }); }}>
                    Restore
                  </button>
                  <button type="button" className="btn btn-ghost btn-sm" disabled={busy || b.status !== "completed"}
                    onClick={() => void act(async () => {
                      await startBackupDownload(appId, b.id);
                    })}>
                    Download
                  </button>
                  <button type="button" className="btn btn-danger btn-sm" disabled={busy}
                    onClick={() => void act(() => deleteBackup(appId, b.id))}>
                    Delete
                  </button>
                </td>
              </tr>
            ))}
            {backups.length === 0 ? (
              <tr><td colSpan={6} className="muted small">No backups yet.</td></tr>
            ) : null}
          </tbody>
        </table>
      </div>
      <form className="actions-row" style={{ marginTop: "0.75rem" }}
        onSubmit={(e: FormEvent) => { e.preventDefault(); void act(() => createBackupSchedule(appId, cron, storage)); }}>
        <input className="input mono" value={cron} onChange={(e) => setCron(e.target.value)}
          aria-label="Backup cron" style={{ maxWidth: 160 }} />
        <button type="submit" className="btn btn-ghost btn-sm" disabled={busy}>Add schedule</button>
        <span className="muted small">Cron (UTC), e.g. 0 3 * * * = daily 03:00</span>
      </form>
      {schedules.map((s) => (
        <p key={s.id} className="small">
          <span className="mono">{s.cron}</span> → {s.storage}, keep {s.retention}
          {s.next_run_at ? <> · next {formatDateTime(s.next_run_at)}</> : null}{" "}
          <button type="button" className="btn btn-danger btn-sm"
            onClick={() => void act(() => deleteBackupSchedule(appId, s.id))}>Remove</button>
        </p>
      ))}
    </section>
  );
}

/* ---------------- Metrics ---------------- */

function Sparkline({ points, pick, color }: { points: MetricPoint[]; pick: (p: MetricPoint) => number; color: string }) {
  if (points.length < 2) return <p className="muted small">Collecting…</p>;
  const w = 560;
  const h = 80;
  const max = Math.max(100, ...points.map(pick));
  const step = w / (points.length - 1);
  const d = points
    .map((p, i) => `${i === 0 ? "M" : "L"}${(i * step).toFixed(1)},${(h - (pick(p) / max) * (h - 6) - 3).toFixed(1)}`)
    .join(" ");
  return (
    <svg viewBox={`0 0 ${w} ${h}`} style={{ width: "100%", height: 80 }} role="img">
      <path d={d} fill="none" stroke={color} strokeWidth="2" />
    </svg>
  );
}

export function MetricsPanel({ appId }: { appId: string }) {
  const [points, setPoints] = useState<MetricPoint[]>([]);
  const [hours, setHours] = useState(24);
  useEffect(() => {
    void appMetrics(appId, hours)
      .then((res) => setPoints(res.points ?? []))
      .catch(() => setPoints([]));
  }, [appId, hours]);
  const last = points[points.length - 1];
  return (
    <section className="card" aria-label="Metrics">
      <div className="actions-row" style={{ alignItems: "center" }}>
        <h2 style={{ margin: 0 }}>Metrics</h2>
        {last ? (
          <span className="muted small">
            CPU {last.cpu_percent.toFixed(1)}% · Memory {last.memory_mb.toFixed(0)} MB ({last.memory_percent.toFixed(1)}%)
          </span>
        ) : null}
        <span style={{ flex: 1 }} />
        <select className="input" value={hours} onChange={(e) => setHours(Number(e.target.value))} aria-label="Range">
          <option value={1}>1h</option>
          <option value={24}>24h</option>
          <option value={168}>7d</option>
        </select>
      </div>
      <p className="small muted" style={{ marginBottom: 0 }}>CPU %</p>
      <Sparkline points={points} pick={(p) => p.cpu_percent} color="#00D4FF" />
      <p className="small muted" style={{ marginBottom: 0 }}>Memory %</p>
      <Sparkline points={points} pick={(p) => p.memory_percent} color="#087BFF" />
    </section>
  );
}

/* ---------------- Cron ---------------- */

export function CronPanel({ appId }: { appId: string }) {
  const [jobs, setJobs] = useState<CronJob[]>([]);
  const [form, setForm] = useState({ name: "", cron: "0 * * * *", action: "command", command: "" });
  const [error, setError] = useState<string | null>(null);

  const reload = useCallback(async () => {
    try {
      const res = await listCronJobs(appId);
      setJobs(res.cron_jobs ?? []);
    } catch (err) {
      setError(errText(err, "Could not load cron jobs."));
    }
  }, [appId]);
  useEffect(() => { void reload(); }, [reload]);

  async function onCreate(e: FormEvent) {
    e.preventDefault();
    setError(null);
    try {
      await createCronJob(appId, form);
      setForm({ name: "", cron: "0 * * * *", action: "command", command: "" });
      await reload();
    } catch (err) {
      setError(errText(err, "Could not create cron job."));
    }
  }

  return (
    <section className="card" aria-label="Cron jobs">
      <h2>Cron jobs</h2>
      {error ? <div className="alert alert-error">{error}</div> : null}
      {jobs.map((job) => (
        <div key={job.id} style={{ marginBottom: "0.75rem" }}>
          <p className="small" style={{ margin: 0 }}>
            <strong>{job.name || job.action}</strong> · <span className="mono">{job.cron}</span>
            {job.action === "command" ? <> · <span className="mono">{job.command}</span></> : " · restart app"}
            {job.next_run_at ? <> · next {formatDateTime(job.next_run_at)}</> : null}{" "}
            <button type="button" className="btn btn-danger btn-sm"
              onClick={() => void deleteCronJob(appId, job.id).then(reload)}>
              Delete
            </button>
          </p>
          {job.runs?.[0] ? (
            <pre className="mono small" style={{ whiteSpace: "pre-wrap", margin: "0.25rem 0" }}>
              last run {formatDateTime(job.runs[0].started_at)} — {job.runs[0].status}
              {job.runs[0].output ? `\n${job.runs[0].output.slice(0, 500)}` : ""}
            </pre>
          ) : null}
        </div>
      ))}
      {jobs.length === 0 ? <p className="muted small">No cron jobs yet.</p> : null}
      <form className="form" onSubmit={onCreate}>
        <div className="actions-row">
          <input className="input" placeholder="Name" value={form.name}
            onChange={(e) => setForm({ ...form, name: e.target.value })} />
          <input className="input mono" placeholder="0 * * * *" value={form.cron}
            onChange={(e) => setForm({ ...form, cron: e.target.value })} style={{ maxWidth: 150 }} />
          <select className="input" value={form.action}
            onChange={(e) => setForm({ ...form, action: e.target.value })} aria-label="Action">
            <option value="command">Run command</option>
            <option value="restart">Restart app</option>
          </select>
        </div>
        {form.action === "command" ? (
          <input className="input mono" placeholder="php artisan schedule:run" value={form.command}
            onChange={(e) => setForm({ ...form, command: e.target.value })} />
        ) : null}
        <button type="submit" className="btn btn-primary btn-sm">Add cron job</button>
        <span className="muted small"> Cron is UTC, 5 fields: minute hour day month weekday.</span>
      </form>
    </section>
  );
}

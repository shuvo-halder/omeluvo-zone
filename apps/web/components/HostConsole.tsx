"use client";

/** Interactive host shell (xterm.js over a host-terminal WebSocket).
 * Shared by the customer VPS console and the superadmin console;
 * the caller supplies how to mint the socket URL (ticket endpoint). */

import { useEffect, useRef, useState } from "react";
import { ApiError } from "@/lib/api";

/** Interactive host shell (xterm.js over the host-terminal WebSocket). */
export function HostConsole({ socketUrl, label = "root shell" }: { socketUrl: () => Promise<string>; label?: string }) {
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
      const t = new Terminal({
        cursorBlink: true,
        fontSize: 13,
        fontFamily: "'JetBrains Mono', monospace",
        theme: { background: "#07152E" },
      });
      const fit = new FitAddon();
      t.loadAddon(fit);
      t.open(hostRef.current);
      fit.fit();
      term = t;
      const onWindowResize = () => fit.fit();
      window.addEventListener("resize", onWindowResize);
      let url: string;
      try {
        url = await socketUrl();
      } catch (err) {
        if (!disposed) {
          setStatus("closed");
          t.writeln(`\r\n[omeluvo] ${err instanceof ApiError ? err.message : "could not open console"}`);
        }
        window.removeEventListener("resize", onWindowResize);
        return;
      }
      if (disposed) {
        window.removeEventListener("resize", onWindowResize);
        return;
      }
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
      ws.onclose = () => {
        setStatus("closed");
        window.removeEventListener("resize", onWindowResize);
      };
      t.onData((data) => {
        if (ws?.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: "input", data: btoa(String.fromCharCode(...new TextEncoder().encode(data))) }));
        }
      });
      t.onResize(({ cols, rows }) => {
        if (ws?.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: "resize", cols, rows }));
        }
      });
      t.focus();
    })();
    return () => {
      disposed = true;
      if (ws?.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: "close" }));
      }
      ws?.close();
      term?.dispose();
      setStatus("closed");
    };
  }, [open]); // socketUrl is fetched fresh per open

  return (
    <div>
      <div className="form-row" style={{ alignItems: "center" }}>
        <button
          type="button"
          className="btn btn-sm"
          onClick={() => setOpen(!open)}
        >
          {open ? "Disconnect console" : "Connect console"}
        </button>
        <span className="muted small">{label} · {status}</span>
      </div>
      {open ? (
        <div
          ref={hostRef}
          style={{ height: 420, marginTop: "0.75rem", background: "#07152E", padding: 8 }}
        />
      ) : null}
    </div>
  );
}

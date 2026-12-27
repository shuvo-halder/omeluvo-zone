"use client";

/**
 * Poll `callback` every `intervalMs`, pausing while the tab is hidden
 * (issue #68). The first run is NOT immediate — pages do their own
 * initial load — but returning to a visible tab triggers a catch-up
 * run right away. Overlapping runs are skipped, and a throwing
 * callback never kills the schedule (callers decide how to surface
 * errors; pollers should usually fail quietly and keep stale data).
 */

import { useEffect, useRef } from "react";

export function useVisiblePolling(
  callback: () => Promise<void> | void,
  intervalMs: number,
  enabled = true,
): void {
  const callbackRef = useRef(callback);
  callbackRef.current = callback;

  useEffect(() => {
    if (!enabled || intervalMs <= 0) return;
    let cancelled = false;
    let inFlight = false;
    let timer: ReturnType<typeof setTimeout> | null = null;

    const schedule = () => {
      if (cancelled) return;
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => void tick(), intervalMs);
    };

    const tick = async () => {
      if (cancelled || inFlight) return;
      if (typeof document !== "undefined" && document.hidden) {
        // Paused while hidden; visibilitychange resumes with a catch-up.
        schedule();
        return;
      }
      inFlight = true;
      try {
        await callbackRef.current();
      } catch {
        // Poll failures are non-fatal; the next tick retries.
      } finally {
        inFlight = false;
        schedule();
      }
    };

    const onVisibility = () => {
      if (!document.hidden) {
        if (timer) clearTimeout(timer);
        void tick();
      }
    };

    schedule();
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [intervalMs, enabled]);
}

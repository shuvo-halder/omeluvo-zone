"use client";

/**
 * Shared auth state for the panel + admin shells.
 *
 * On mount (browser only, via useEffect) it loads GET /api/v1/me when a
 * token exists. Layouts decide what to do with the result:
 *  - status "unauthenticated"  -> redirect to /login
 *  - status "loading"          -> spinner
 *  - status "authenticated"    -> render, user/plan/usage available
 *
 * #67: only a 401 ends the session. A network error, timeout or 5xx is
 * transient — refresh retries with backoff and then keeps the session
 * (stale data if we have it, "loading" + a background retry if not)
 * instead of logging the user out because the API hiccuped.
 */

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  ApiError,
  clearToken,
  getToken,
  me as fetchMe,
  type MeResponse,
  type Plan,
  type Usage,
  type User,
} from "./api";

export type AuthStatus = "loading" | "authenticated" | "unauthenticated";

interface AuthContextValue {
  status: AuthStatus;
  user: User | null;
  plan: Plan | null;
  usage: Usage | null;
  /** Re-fetch /me (e.g. after adding a node changes usage). */
  refresh: () => Promise<void>;
  /** Clear the token and flip to unauthenticated (caller redirects). */
  signOut: () => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

/** Per-attempt /me timeout; a hung API must not stall the retry loop. */
const ME_TIMEOUT_MS = 10_000;
/** Backoff between transient-failure attempts (initial try + 3 retries). */
const RETRY_DELAYS_MS = [500, 1_000, 2_000];
/** After the retry budget is spent, re-check in the background. */
const BACKGROUND_RETRY_MS = 15_000;

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<AuthStatus>("loading");
  const [data, setData] = useState<MeResponse | null>(null);
  const dataRef = useRef<MeResponse | null>(null);
  // Bumped by every refresh/signOut/unmount so a superseded refresh
  // (e.g. still backing off when the user signs out) cannot resurrect
  // or clobber the newer state.
  const generationRef = useRef(0);
  const retryTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const refreshRef = useRef<() => Promise<void>>(async () => undefined);

  const applyData = useCallback((next: MeResponse | null) => {
    dataRef.current = next;
    setData(next);
  }, []);

  const clearRetryTimer = useCallback(() => {
    if (retryTimerRef.current !== null) {
      clearTimeout(retryTimerRef.current);
      retryTimerRef.current = null;
    }
  }, []);

  const refresh = useCallback(async (): Promise<void> => {
    const generation = ++generationRef.current;
    clearRetryTimer();
    const isCurrent = () => generationRef.current === generation;

    if (!getToken()) {
      applyData(null);
      setStatus("unauthenticated");
      return;
    }

    for (let attempt = 0; ; attempt++) {
      if (!isCurrent() || !getToken()) return;
      try {
        const result = await fetchMe(ME_TIMEOUT_MS);
        if (!isCurrent()) return;
        applyData(result);
        setStatus("authenticated");
        return;
      } catch (err) {
        if (!isCurrent()) return;
        const httpStatus = err instanceof ApiError ? err.status : 0;

        if (httpStatus === 401) {
          // The only failure that ends the session (#67).
          clearToken();
          applyData(null);
          setStatus("unauthenticated");
          return;
        }

        const transient = httpStatus === 0 || httpStatus >= 500;
        if (transient && attempt < RETRY_DELAYS_MS.length) {
          await sleep(RETRY_DELAYS_MS[attempt]);
          continue;
        }

        // Keep the session: token untouched, no redirect to /login.
        // With data already loaded we stay authenticated on stale
        // data; on first load we stay "loading". Either way, retry
        // in the background so recovery needs no manual reload.
        setStatus(dataRef.current ? "authenticated" : "loading");
        retryTimerRef.current = setTimeout(() => {
          retryTimerRef.current = null;
          void refreshRef.current();
        }, BACKGROUND_RETRY_MS);
        return;
      }
    }
  }, [applyData, clearRetryTimer]);

  useEffect(() => {
    refreshRef.current = refresh;
  }, [refresh]);

  useEffect(() => {
    void refresh();
    return () => {
      generationRef.current++;
      clearRetryTimer();
    };
  }, [refresh, clearRetryTimer]);

  const signOut = useCallback((): void => {
    generationRef.current++;
    clearRetryTimer();
    clearToken();
    applyData(null);
    setStatus("unauthenticated");
  }, [applyData, clearRetryTimer]);

  return (
    <AuthContext.Provider
      value={{
        status,
        user: data?.user ?? null,
        plan: data?.plan ?? null,
        usage: data?.usage ?? null,
        refresh,
        signOut,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used inside <AuthProvider>");
  }
  return ctx;
}

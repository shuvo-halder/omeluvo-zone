"use client";

/**
 * Shared auth state for the panel + admin shells.
 *
 * On mount (browser only, via useEffect) it loads GET /api/v1/me when a
 * token exists. Layouts decide what to do with the result:
 *  - status "unauthenticated"  -> redirect to /login
 *  - status "loading"          -> spinner
 *  - status "authenticated"    -> render, user/plan/usage available
 */

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useState,
  type ReactNode,
} from "react";
import {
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

export function AuthProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<AuthStatus>("loading");
  const [data, setData] = useState<MeResponse | null>(null);

  const refresh = useCallback(async (): Promise<void> => {
    if (!getToken()) {
      setData(null);
      setStatus("unauthenticated");
      return;
    }
    try {
      const result = await fetchMe();
      setData(result);
      setStatus("authenticated");
    } catch {
      // 401 (apiFetch already cleared the token) or any other failure:
      // treat as signed out rather than trapping the user on a spinner.
      setData(null);
      setStatus("unauthenticated");
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const signOut = useCallback((): void => {
    clearToken();
    setData(null);
    setStatus("unauthenticated");
  }, []);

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

"use client";

/**
 * Shared panel UI primitives: toast notifications, a promise-based
 * confirm dialog (replaces window.confirm), loading skeletons and
 * empty states. Mounted once by PanelShell so dashboard + admin both
 * get them. Regular panel font only — no pixel font here.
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
import { useT } from "@/lib/i18n";

/* ------------------------------------------------------------------ */
/* Toasts                                                              */
/* ------------------------------------------------------------------ */

export type ToastKind = "success" | "error" | "info";
interface Toast {
  id: number;
  kind: ToastKind;
  message: string;
}

const ToastContext = createContext<(message: string, kind?: ToastKind) => void>(
  () => undefined,
);

export function useToast(): (message: string, kind?: ToastKind) => void {
  return useContext(ToastContext);
}

/* ------------------------------------------------------------------ */
/* Confirm dialog                                                      */
/* ------------------------------------------------------------------ */

export interface ConfirmOptions {
  title?: string;
  message: string;
  confirmLabel?: string;
  danger?: boolean;
}

const ConfirmContext = createContext<(opts: ConfirmOptions) => Promise<boolean>>(
  async () => false,
);

export function useConfirm(): (opts: ConfirmOptions) => Promise<boolean> {
  return useContext(ConfirmContext);
}

export function PanelUIProvider({ children }: { children: ReactNode }) {
  const { t } = useT();
  const [toasts, setToasts] = useState<Toast[]>([]);
  const nextId = useRef(1);

  const toast = useCallback((message: string, kind: ToastKind = "success") => {
    const id = nextId.current++;
    setToasts((prev) => [...prev.slice(-3), { id, kind, message }]);
    window.setTimeout(() => {
      setToasts((prev) => prev.filter((item) => item.id !== id));
    }, 4500);
  }, []);

  const [confirmState, setConfirmState] = useState<{
    opts: ConfirmOptions;
    resolve: (value: boolean) => void;
  } | null>(null);

  const confirm = useCallback((opts: ConfirmOptions) => {
    return new Promise<boolean>((resolve) => {
      setConfirmState({ opts, resolve });
    });
  }, []);

  const settleConfirm = useCallback(
    (value: boolean) => {
      setConfirmState((prev) => {
        prev?.resolve(value);
        return null;
      });
    },
    [],
  );

  useEffect(() => {
    if (!confirmState) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") settleConfirm(false);
      if (e.key === "Enter") {
        // #67: Enter must never execute a danger action — not via the
        // global shortcut and not via native activation of a focused
        // confirm button. preventDefault stops the button click Enter
        // would otherwise dispatch; danger confirms require an explicit
        // click (or Space on the deliberately focused button).
        e.preventDefault();
        if (!confirmState.opts.danger) settleConfirm(true);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [confirmState, settleConfirm]);

  return (
    <ToastContext.Provider value={toast}>
      <ConfirmContext.Provider value={confirm}>
        {children}

        <div className="toast-stack" aria-live="polite">
          {toasts.map((item) => (
            <div key={item.id} className={`toast toast-${item.kind}`} role="status">
              <span aria-hidden="true">
                {item.kind === "success" ? "✓" : item.kind === "error" ? "!" : "i"}
              </span>
              {item.message}
            </div>
          ))}
        </div>

        {confirmState ? (
          <div
            className="modal-backdrop"
            role="presentation"
            onClick={() => settleConfirm(false)}
          >
            <div
              className="modal-card"
              role="alertdialog"
              aria-modal="true"
              aria-label={confirmState.opts.title ?? t("ui.confirmTitle")}
              onClick={(e) => e.stopPropagation()}
            >
              <h2>{confirmState.opts.title ?? t("ui.confirmTitle")}</h2>
              <p className="muted">{confirmState.opts.message}</p>
              <div className="actions-row modal-actions">
                <button
                  type="button"
                  // #67: for danger dialogs focus Cancel, never the
                  // destructive confirm, so a stray Enter/Space is safe.
                  autoFocus={Boolean(confirmState.opts.danger)}
                  className="btn btn-ghost"
                  onClick={() => settleConfirm(false)}
                >
                  {t("ui.cancel")}
                </button>
                <button
                  type="button"
                  autoFocus={!confirmState.opts.danger}
                  className={`btn ${confirmState.opts.danger ? "btn-danger" : "btn-primary"}`}
                  onClick={() => settleConfirm(true)}
                >
                  {confirmState.opts.confirmLabel ?? t("ui.confirm")}
                </button>
              </div>
            </div>
          </div>
        ) : null}
      </ConfirmContext.Provider>
    </ToastContext.Provider>
  );
}

/* ------------------------------------------------------------------ */
/* Loading skeleton + empty state                                      */
/* ------------------------------------------------------------------ */

export function SkeletonCards({ count = 2 }: { count?: number }) {
  return (
    <div className="grid grid-2" role="status" aria-label="Loading">
      {Array.from({ length: count }).map((_, i) => (
        <section className="card skeleton-card" key={i} aria-hidden="true">
          <div className="skeleton-line skeleton-line-sm" />
          <div className="skeleton-line skeleton-line-lg" />
          <div className="skeleton-line" />
          <div className="skeleton-line skeleton-line-md" />
        </section>
      ))}
    </div>
  );
}

export function SkeletonRows({ count = 4 }: { count?: number }) {
  return (
    <div role="status" aria-label="Loading">
      {Array.from({ length: count }).map((_, i) => (
        <div className="skeleton-line skeleton-row" key={i} aria-hidden="true" />
      ))}
    </div>
  );
}

export function EmptyState({
  title,
  body,
  children,
}: {
  title: string;
  body?: string;
  children?: ReactNode;
}) {
  return (
    <section className="card empty-state">
      <h3>{title}</h3>
      {body ? <p>{body}</p> : null}
      {children}
    </section>
  );
}

/** Consistent status badge for apps / VPS / tickets / invoices. */
export function StatusBadge({ status }: { status: string }) {
  const key = status.toLowerCase();
  const cls =
    key === "online" || key === "running" || key === "paid" || key === "active" ||
    key === "completed" || key === "resolved"
      ? "badge badge-online"
      : key === "offline" || key === "error" || key === "failed" ||
          key === "overdue" || key === "stopped" || key === "suspended"
        ? "badge badge-error"
        : key === "closed" || key === "cancelled" || key === "canceled"
          ? "badge badge-muted"
          : "badge badge-pending";
  return <span className={cls}>{status}</span>;
}

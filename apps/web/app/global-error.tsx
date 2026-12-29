"use client";

/**
 * Last-resort boundary for failures in the root layout itself. It must
 * render its own <html>/<body> and cannot rely on app CSS providers,
 * so styles are inline and minimal (brand navy + pixel heading font
 * fallback stack).
 */
export default function GlobalError({
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  return (
    <html lang="en">
      <body
        style={{
          margin: 0, minHeight: "100vh", display: "grid", placeItems: "center",
          background: "#04070f", color: "#e8f1ff",
          fontFamily: "Inter, system-ui, sans-serif", textAlign: "center", padding: 24,
        }}
      >
        <main>
          <p style={{ fontFamily: "'JetBrains Mono', monospace", color: "#00d4ff", letterSpacing: 2 }}>
            OMELUVO ZONE
          </p>
          <h1 style={{ fontFamily: "Silkscreen, monospace" }}>Something broke</h1>
          <p style={{ color: "#93a7c9" }}>
            The panel hit an unexpected error. Your VPS and apps keep running.
          </p>
          <button
            type="button"
            onClick={reset}
            style={{
              marginTop: 16, padding: "10px 22px", border: 0, borderRadius: 8,
              background: "linear-gradient(90deg,#087bff,#00d4ff)", color: "#04101f",
              fontWeight: 700, cursor: "pointer",
            }}
          >
            Try again
          </button>
        </main>
      </body>
    </html>
  );
}

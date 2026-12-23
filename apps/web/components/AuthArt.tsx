"use client";

/** Animated ASCII art for auth pages — matches the homepage pixel/terminal design. */
import { useEffect, useState } from "react";

const FRAMES = [
  [
    "  ┌──────────────────────────────┐",
    "  │ ▓▓ zone-node-01   ● ONLINE   │",
    "  │ ░░ cpu ▓▓▓▓▓░░░  ram ▓▓▓░░░░ │",
    "  │ ▓▓ wordpress  n8n  nextcloud │",
    "  └──────────────────────────────┘",
    "     ▲ ssl ok      ▲ backup ok",
  ],
  [
    "  ┌──────────────────────────────┐",
    "  │ ▓▓ zone-node-01   ● ONLINE   │",
    "  │ ░░ cpu ▓▓▓▓░░░░  ram ▓▓▓▓░░░ │",
    "  │ ▓▓ wordpress  n8n  nextcloud │",
    "  └──────────────────────────────┘",
    "     ▲ ssl ok      ▲ backup ok",
  ],
  [
    "  ┌──────────────────────────────┐",
    "  │ ▓▓ zone-node-01   ◐ SYNCING  │",
    "  │ ░░ cpu ▓▓▓▓▓▓░░  ram ▓▓░░░░░ │",
    "  │ ▓▓ wordpress  n8n  nextcloud │",
    "  └──────────────────────────────┘",
    "     ▲ ssl ok      ▲ backup ok",
  ],
];

export function AuthArt() {
  const [frame, setFrame] = useState(0);
  useEffect(() => {
    const id = setInterval(() => setFrame((f) => (f + 1) % FRAMES.length), 700);
    return () => clearInterval(id);
  }, []);
  return (
    <div className="auth-art" aria-hidden="true">
      <pre>{FRAMES[frame].join("\n")}</pre>
    </div>
  );
}

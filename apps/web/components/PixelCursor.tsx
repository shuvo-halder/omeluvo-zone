"use client";

import { useEffect } from "react";

/** Pixel cursor follower + sparkle trail, site-wide (desktop only). */
export default function PixelCursor() {
  useEffect(() => {
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    if (!window.matchMedia("(hover: hover) and (pointer: fine)").matches) return;
    const fx = document.createElement("canvas");
    fx.id = "cursorFx";
    fx.setAttribute("aria-hidden", "true");
    document.body.appendChild(fx);
    const fctx = fx.getContext("2d");
    if (!fctx) return;
    const sizeFx = () => {
      fx.width = window.innerWidth;
      fx.height = window.innerHeight;
    };
    sizeFx();
    window.addEventListener("resize", sizeFx);
    let mx = -100,
      my = -100,
      px = -100,
      py = -100;
    type Spark = { x: number; y: number; life: number; c: string; s: number };
    let sparks: Spark[] = [];
    const onMove = (e: PointerEvent) => {
      mx = e.clientX;
      my = e.clientY;
      if (Math.random() < 0.55)
        sparks.push({
          x: mx + (Math.random() - 0.5) * 14,
          y: my + (Math.random() - 0.5) * 14,
          life: 1,
          c: Math.random() < 0.3 ? "#ffc24d" : "#00d4ff",
          s: 2 + Math.random() * 3,
        });
      if (sparks.length > 70) sparks.splice(0, sparks.length - 70);
    };
    window.addEventListener("pointermove", onMove, { passive: true });
    const sprite = [".XX.", "XOOX", "XXXX", "X..X"];
    let raf = 0;
    const loop = (t: number) => {
      fctx.clearRect(0, 0, fx.width, fx.height);
      px += (mx - px) * 0.14;
      py += (my - py) * 0.14;
      const bob = Math.sin(t * 0.008) * 3;
      sprite.forEach((row, ry) => {
        for (let rx = 0; rx < row.length; rx++) {
          if (row[rx] === ".") continue;
          fctx.fillStyle = row[rx] === "O" ? "#eef4ff" : "#00d4ff";
          fctx.fillRect(Math.round(px + 18 + rx * 4), Math.round(py + 16 + bob + ry * 4), 4, 4);
        }
      });
      sparks = sparks.filter((sp) => sp.life > 0);
      sparks.forEach((sp) => {
        sp.life -= 0.03;
        sp.y -= 0.5;
        fctx.globalAlpha = Math.max(0, sp.life);
        fctx.fillStyle = sp.c;
        fctx.fillRect(Math.round(sp.x), Math.round(sp.y), sp.s, sp.s);
      });
      fctx.globalAlpha = 1;
      raf = requestAnimationFrame(loop);
    };
    raf = requestAnimationFrame(loop);
    return () => {
      cancelAnimationFrame(raf);
      window.removeEventListener("resize", sizeFx);
      window.removeEventListener("pointermove", onMove);
      fx.remove();
    };
  }, []);
  return null;
}

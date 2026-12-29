// Inline SVG dotted world map. Land mask is an 160x80 base64 bitmask.

const COLS = 160, ROWS = 80;
const NS = "http://www.w3.org/2000/svg";

export function initWorldMap(el: SVGSVGElement | null): void {
  if (!el) return;
  const mask = (window as any).__kahalMapMask as string;
  if (!mask) return;
  const bytes = atob(mask);
  let d = "";
  for (let row = 0; row < ROWS; row++) {
    for (let col = 0; col < COLS; col++) {
      const i = row * COLS + col;
      if ((bytes.charCodeAt(i >> 3) & (1 << (i & 7))) !== 0) d += `M${col + 0.5} ${row + 0.5}h.01`;
    }
  }
  el.setAttribute("viewBox", `0 0 ${COLS} ${ROWS}`);
  el.setAttribute("preserveAspectRatio", "xMidYMid meet");
  el.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(NS, "path");
  path.setAttribute("d", d);
  path.setAttribute("fill", "none");
  path.setAttribute("stroke", "rgba(255,255,255,0.12)");
  path.setAttribute("stroke-width", "2");
  path.setAttribute("stroke-linecap", "round");
  path.setAttribute("vector-effect", "non-scaling-stroke");
  el.appendChild(path);
}

// The map is decorative in v0.3.1; keep the export for the telemetry caller.
export function setWorldMapActive(_codes: string[]): void {}

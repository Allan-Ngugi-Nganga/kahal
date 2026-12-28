// Inline SVG dotted world map. Land mask is an 160x80 base64 bitmask.
const MASK = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAD+z/oDAAAAAAAAAAAAAAAAAAAA4P34//8AoA8AAAAOAAAAAAAAAEAgHv7/fwDAAgAAAEAAAAAAAAAA8KkPwP9/AAAAAA4A/wfgAgAAAAAeeT+A/z8AAAAAAfD/nwEAAAAEAPhj/wD+PwAAGADB/v///3+AwP//H8GNA/4PAID/gbj///////9L/////4cP/wACwH/z/////////wD/////jQc+wAHw/f////////9/wP///3/wABwAAPz8/////////z4AD/z/P8AJAAAA/OD///////+fAQAM4P9/wB8AAGBw+P//////P8ABgADA///nPwAAQAD+//////8P4AAAAID//+9/AADQ/P////////8gAAAAAP///38AAED+////////vwAAAAAA/P//xQAAwP////////8/AAAAAAD+//8HAACA/7/+/////x8AAAAAAP7//wEAAICvH/7/////jwEAAAAA/v//AQAA8GHO/P////9DAAAAAAD+/z8AAADwgPL/////H0EAAAAAAPz/PwAAAHBQ8P////8/YQAAAAAA/P8/AAAA4B9A/////x85AAAAAADw/w8AAADwPwL/////PwQAAAAAAND/DQAAAPD//v////8/AAAAAAAA4B8IAAAA+P//v////z8AAAAAAADAHwAAAAD+/38//v//HwAAAAAAAAAeAAAAAP7///7D//8vAAAAAAAAAB4hAAAA/////oN//gAAAAAAAAAAHgEBAAD+///9Az98AQAAAAAAAADwAQAAAP7///kAHvwgAAAAAAAAAIAHAAAA////OwAO+CAAAAAAAAAAAAYAAAD+//8HAA7ggQAAAAAAAAAAxB8AAPz//38ABIAAAAAAAAAAAADgPwAA/P//PwAIEMAAAAAAAAAAAMD/AADw/P8/AAAgGAAAAAAAAAAAwP8BAADw/x8AACgMAAAAAAAAAADg/wMAAPD/DwAAMJ8AAAAAAAAAAPD/DwAA8P8HAAAgbgwAAAAAAAAA8P9/AADg/wMAAGAI+wgAAAAAAADw//8AAOD/AQAAQEDgBQAAAAAAAOD//wEAwP8BAAAABuACAAAAAAAA4P//AADA/wMAAAAgAAQAAAAAAADA/38AAMD/AwAAAACcAAAAAAAAAMD/fwAA4P8jAAAAAI0AAAAAAAAAAP9/AADg/zEAAACAvwGAAAAAAAAA/j8AAMD/MAAAAMD/AQAAAAAAAAD+PwAAwP8YAAAA+P8DAgAAAAAAAP4PAADA/xgAAAD4/wcAAAAAAAAA/gMAAIA/AAAAAPz/DwAAAAAAAAD/AwAAgD8AAAAA+P8PAAAAAAAAAP8DAAAAPwAAAAD4/w8AAAAAAAAA/wEAAAAfAAAAAPjwDwAAAAAAAAC/AAAAAAAAAAAAEOAHAAAAAAAAgH8AAAAAAAAAAAAAwAcAAAAAAACADwAAAAAAAAAAAAAAAGAAAAAAAIAHAAAAAAAAAAAAAAADEAAAAAAAAAcAAAAAAAAAAAAAAAAYAAAAAACAAwAAAAAAAAAAAAAAAAwAAAAAAMADAAAAAAAAAAAAAAAAAAAAAAAAgAEAAAAAAAAAAAAAAAAAAAAAAACAAwAAAAAAAAAAAAAAAAAAAAAAAAAGAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAACAAAAAAAAAAAAAAAAAAAAAAAAAACAAAAAAAgAEAYAYYAAAAAAAAAAAEAAAAAAD4f/j///8HAAAAAAAAAB8AAAD8//9///////8HAAAAAAwBHgAA/v///////////w8AgP////8HAAD/////////////AQD8////fwAA/P////////////8BAID///8/AB74////////////fwAA8P////8f/v//////////////ABvA//////////////////////9//////////////////////////////////////////////////////w==";
const COLS = 160, ROWS = 80;
const NS = "http://www.w3.org/2000/svg";

export function initWorldMap(el: SVGSVGElement | null): void {
  if (!el) return;
  const bytes = atob(MASK);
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

// Inline dotted world map. Land mask is a tiny 160x80 base64 bitmask; active
// country dots use approximate centroids encoded in the same compact string.
const MASK = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAD+z/oDAAAAAAAAAAAAAAAAAAAA4P34//8AoA8AAAAOAAAAAAAAAEAgHv7/fwDAAgAAAEAAAAAAAAAA8KkPwP9/AAAAAA4A/wfgAgAAAAAeeT+A/z8AAAAAAfD/nwEAAAAEAPhj/wD+PwAAGADB/v///3+AwP//H8GNA/4PAID/gbj///////9L/////4cP/wACwH/z/////////wD/////jQc+wAHw/f////////9/wP///3/wABwAAPz8/////////z4AD/z/P8AJAAAA/OD///////+fAQAM4P9/wB8AAGBw+P//////P8ABgADA///nPwAAQAD+//////8P4AAAAID//+9/AADQ/P////////8gAAAAAP///38AAED+////////vwAAAAAA/P//xQAAwP////////8/AAAAAAD+//8HAACA/7/+/////x8AAAAAAP7//wEAAICvH/7/////jwEAAAAA/v//AQAA8GHO/P////9DAAAAAAD+/z8AAADwgPL/////H0EAAAAAAPz/PwAAAHBQ8P////8/YQAAAAAA/P8/AAAA4B9A/////x85AAAAAADw/w8AAADwPwL/////PwQAAAAAAND/DQAAAPD//v////8/AAAAAAAA4B8IAAAA+P//v////z8AAAAAAADAHwAAAAD+/38//v//HwAAAAAAAAAeAAAAAP7///7D//8vAAAAAAAAAB4hAAAA/////oN//gAAAAAAAAAAHgEBAAD+///9Az98AQAAAAAAAADwAQAAAP7///kAHvwgAAAAAAAAAIAHAAAA////OwAO+CAAAAAAAAAAAAYAAAD+//8HAA7ggQAAAAAAAAAAxB8AAPz//38ABIAAAAAAAAAAAADgPwAA/P//PwAIEMAAAAAAAAAAAMD/AADw/P8/AAAgGAAAAAAAAAAAwP8BAADw/x8AACgMAAAAAAAAAADg/wMAAPD/DwAAMJ8AAAAAAAAAAPD/DwAA8P8HAAAgbgwAAAAAAAAA8P9/AADg/wMAAGAI+wgAAAAAAADw//8AAOD/AQAAQEDgBQAAAAAAAOD//wEAwP8BAAAABuACAAAAAAAA4P//AADA/wMAAAAgAAQAAAAAAADA/38AAMD/AwAAAACcAAAAAAAAAMD/fwAA4P8jAAAAAI0AAAAAAAAAAP9/AADg/zEAAACAvwGAAAAAAAAA/j8AAMD/MAAAAMD/AQAAAAAAAAD+PwAAwP8YAAAA+P8DAgAAAAAAAP4PAADA/xgAAAD4/wcAAAAAAAAA/gMAAIA/AAAAAPz/DwAAAAAAAAD/AwAAgD8AAAAA+P8PAAAAAAAAAP8DAAAAPwAAAAD4/w8AAAAAAAAA/wEAAAAfAAAAAPjwDwAAAAAAAAC/AAAAAAAAAAAAEOAHAAAAAAAAgH8AAAAAAAAAAAAAwAcAAAAAAACADwAAAAAAAAAAAAAAAGAAAAAAAIAHAAAAAAAAAAAAAAADEAAAAAAAAAcAAAAAAAAAAAAAAAAYAAAAAACAAwAAAAAAAAAAAAAAAAwAAAAAAMADAAAAAAAAAAAAAAAAAAAAAAAAgAEAAAAAAAAAAAAAAAAAAAAAAACAAwAAAAAAAAAAAAAAAAAAAAAAAAAGAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAACAAAAAAAAAAAAAAAAAAAAAAAAAACAAAAAAAgAEAYAYYAAAAAAAAAAAEAAAAAAD4f/j///8HAAAAAAAAAB8AAAD8//9///////8HAAAAAAwBHgAA/v///////////w8AgP////8HAAD/////////////AQD8////fwAA/P////////////8BAID///8/AB74////////////fwAA8P////8f/v//////////////ABvA//////////////////////9//////////////////////////////////////////////////////w==";
const CENT = "AD42.5,1.5;AE24.0,54.0;AF33.0,65.0;AG17.1,-61.8;AI18.2,-63.2;AL41.0,20.0;AM40.0,45.0;AO-12.5,18.5;AQ-90.0,0.0;AR-34.0,-64.0;AS-14.3,-170.0;AT47.3,13.3;AU-27.0,133.0;AW12.5,-70.0;AX60.1,19.9;AZ40.5,47.5;BA44.0,18.0;BB13.2,-59.5;BD24.0,90.0;BE50.8,4.0;BF13.0,-2.0;BG43.0,25.0;BH26.0,50.5;BI-3.5,30.0;BJ9.5,2.2;BL18.5,-63.4;BM32.3,-64.8;BN4.5,114.7;BO-17.0,-65.0;BQ12.2,-68.2;BR-10.0,-55.0;BS24.2,-76.0;BT27.5,90.5;BV-54.4,3.4;BW-22.0,24.0;BY53.0,28.0;BZ17.2,-88.8;CA60.0,-95.0;CC-12.5,96.8;CD0.0,25.0;CF7.0,21.0;CG-1.0,15.0;CH47.0,8.0;CI8.0,-5.0;CK-21.2,-159.8;CL-30.0,-71.0;CM6.0,12.0;CN35.0,105.0;CO4.0,-72.0;CR10.0,-84.0;CU21.5,-80.0;CV16.0,-24.0;CW12.1,-68.9;CX-10.5,105.7;CY35.0,33.0;CZ49.8,15.5;DE51.0,9.0;DJ11.5,43.0;DK56.0,10.0;DM15.4,-61.3;DO19.0,-70.7;DZ28.0,3.0;EC-2.0,-77.5;EE59.0,26.0;EG27.0,30.0;EH24.5,-13.0;ER15.0,39.0;ES40.0,-4.0;ET8.0,38.0;FI64.0,26.0;FJ-18.0,175.0;FK-51.8,-59.0;FM6.9,158.2;FO62.0,-7.0;FR46.0,2.0;GA-1.0,11.8;GB54.0,-2.0;GD12.1,-61.7;GE42.0,43.5;GF4.0,-53.0;GG49.5,-2.6;GH8.0,-2.0;GI36.1,-5.3;GL72.0,-40.0;GM13.5,-16.6;GN11.0,-10.0;GP16.2,-61.6;GQ2.0,10.0;GR39.0,22.0;GS-54.5,-37.0;GT15.5,-90.2;GU13.5,144.8;GW12.0,-15.0;GY5.0,-59.0;HK22.3,114.2;HM-53.1,72.5;HN15.0,-86.5;HR45.2,15.5;HT19.0,-72.4;HU47.0,20.0;ID-5.0,120.0;IE53.0,-8.0;IL31.5,35.1;IM54.2,-4.5;IN20.0,77.0;IO-6.0,71.5;IQ33.0,44.0;IR32.0,53.0;IS65.0,-18.0;IT42.8,12.8;JE49.2,-2.2;JM18.2,-77.5;JO31.0,36.0;JP36.0,138.0;KE1.0,38.0;KG41.0,75.0;KH13.0,105.0;KI1.4,173.0;KM-12.2,44.2;KN17.3,-62.8;KP40.0,127.0;KR37.0,127.5;KW29.5,45.8;KY19.5,-80.5;KZ48.0,68.0;LA18.0,105.0;LB33.8,35.8;LC13.9,-61.0;LI47.3,9.5;LK7.0,81.0;LR6.5,-9.5;LS-29.5,28.5;LT56.0,24.0;LU49.8,6.2;LV57.0,25.0;LY25.0,17.0;MA32.0,-5.0;MC43.7,7.4;MD47.0,29.0;ME42.5,19.3;MF18.1,-64.0;MG-20.0,47.0;MH9.0,168.0;MK41.8,22.0;ML17.0,-4.0;MM22.0,98.0;MN46.0,105.0;MO22.2,113.5;MP15.2,145.8;MQ14.7,-61.0;MR20.0,-12.0;MS16.8,-62.2;MT35.8,14.6;MU-20.3,57.5;MV3.2,73.0;MW-13.5,34.0;MX23.0,-102.0;MY2.5,112.5;MZ-18.2,35.0;NA-22.0,17.0;NC-21.5,165.5;NE16.0,8.0;NF-29.0,167.9;NG10.0,8.0;NI13.0,-85.0;NL52.5,5.8;NO62.0,10.0;NP28.0,84.0;NR-0.5,166.9;NU-19.0,-169.9;NZ-41.0,174.0;OM21.0,57.0;PA9.0,-80.0;PE-10.0,-76.0;PF-15.0,-140.0;PG-6.0,147.0;PH13.0,122.0;PK30.0,70.0;PL52.0,20.0;PM46.8,-56.3;PN-25.1,-130.1;PR18.2,-66.5;PS31.9,35.2;PT39.5,-8.0;PW7.5,134.5;PY-23.0,-58.0;QA25.5,51.2;RE-21.1,55.5;RO46.0,25.0;RS44.0,21.0;RU60.0,100.0;RW-2.0,30.0;SA25.0,45.0;SB-8.0,159.0;SC-4.6,55.7;SD15.0,30.0;SE62.0,15.0;SG1.4,103.8;SH-15.9,-5.7;SI46.1,14.8;SJ78.0,20.0;SK48.7,19.5;SL8.5,-11.5;SM43.8,12.4;SN14.0,-14.0;SO10.0,49.0;SR4.0,-56.0;SS7.0,30.0;ST1.0,7.0;SV13.8,-88.9;SX18.0,-63.0;SY35.0,38.0;SZ-26.5,31.5;TC21.8,-71.6;TD15.0,19.0;TF-49.2,69.2;TG8.0,1.2;TH15.0,100.0;TJ39.0,71.0;TK-9.0,-172.0;TL-8.8,125.9;TM40.0,60.0;TN34.0,9.0;TO-20.0,-175.0;TR39.0,35.0;TT11.0,-61.0;TV-8.0,178.0;TW23.5,121.0;TZ-6.0,35.0;UA49.0,32.0;UG1.0,32.0;UM19.3,166.6;US38.0,-97.0;UY-33.0,-56.0;UZ41.0,64.0;VA41.9,12.4;VC13.2,-61.2;VE8.0,-66.0;VG18.4,-64.6;VI18.4,-64.9;VN16.2,107.8;VU-16.0,167.0;WF-13.3,-176.2;WS-13.6,-172.3;XK42.7,21.2;YE15.0,48.0;YT-12.8,45.2;ZA-29.0,24.0;ZM-15.0,30.0;ZW-20.0,30.0";
const COLS = 160, ROWS = 80;
const centroids: Record<string, [number, number]> = {};
for (const p of CENT.split(";")) {
  const a = p.slice(2).split(",");
  const lat = Number(a[0]), lon = Number(a[1]);
  if (p.length > 2 && Number.isFinite(lat) && Number.isFinite(lon)) centroids[p.slice(0, 2)] = [lat, lon];
}
const maskBytes = atob(MASK);
let canvas: HTMLCanvasElement | null = null;
let ctx: CanvasRenderingContext2D | null = null;
let off: HTMLCanvasElement | null = null;
let active: string[] = [];
let dpr = 1, mapX = 0, mapY = 0, mapW = 0, mapH = 0;

function isLand(i: number): boolean { return (maskBytes.charCodeAt(i >> 3) & (1 << (i & 7))) !== 0; }

function build(): void {
  if (!canvas || !ctx) return;
  off = document.createElement("canvas");
  off.width = canvas.width; off.height = canvas.height;
  const o = off.getContext("2d"); if (!o) return;
  o.setTransform(dpr, 0, 0, dpr, 0, 0);
  const dark = matchMedia("(prefers-color-scheme: dark)").matches;
  o.fillStyle = dark ? "rgba(255,255,255,0.12)" : "rgba(17,17,17,0.11)";
  const sx = mapW / COLS, sy = mapH / ROWS;
  for (let y = 0; y < ROWS; y++) for (let x = 0; x < COLS; x++) {
    if (!isLand(y * COLS + x)) continue;
    o.beginPath(); o.arc(mapX + (x + .5) * sx, mapY + (y + .5) * sy, Math.min(1.45, Math.max(.65, sx * .19)), 0, Math.PI * 2); o.fill();
  }
  draw(performance.now());
}

function resize(): void {
  if (!canvas || !ctx) return;
  const w = canvas.clientWidth || window.innerWidth;
  const h = canvas.clientHeight || window.innerHeight;
  if (w <= 0 || h <= 0) return;
  dpr = Math.min(window.devicePixelRatio || 1, 2);
  canvas.width = Math.round(w * dpr); canvas.height = Math.round(h * dpr);
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  mapW = Math.min(w * 0.96, h * 1.85); mapH = mapW / 2;
  if (mapH > h * 0.9) { mapH = h * 0.9; mapW = mapH * 2; }
  mapX = (w - mapW) / 2; mapY = (h - mapH) / 2;
  build();
}

function draw(now: number): void {
  if (!canvas || !ctx || !off || !canvas.clientWidth || !canvas.clientHeight) return;
  if (off.width <= 0 || off.height <= 0) return;
  ctx.setTransform(1, 0, 0, 1, 0, 0);
  ctx.clearRect(0, 0, canvas.width, canvas.height);
  ctx.drawImage(off, 0, 0);
  const dark = matchMedia("(prefers-color-scheme: dark)").matches;
  const green = dark ? "#30D158" : "#34C759";
  const pulse = 0.55 + 0.35 * Math.sin(now / 450);
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  for (const code of active) {
    const c = centroids[code.toUpperCase()]; if (!c) continue;
    const px = mapX + ((c[1] + 180) / 360) * mapW;
    const py = mapY + ((90 - c[0]) / 180) * mapH;
    ctx.fillStyle = green; ctx.globalAlpha = 0.12 * pulse;
    ctx.beginPath(); ctx.arc(px, py, 8, 0, Math.PI * 2); ctx.fill();
    ctx.globalAlpha = 0.55 + 0.4 * pulse;
    ctx.beginPath(); ctx.arc(px, py, 3, 0, Math.PI * 2); ctx.fill();
  }
  ctx.globalAlpha = 1;
}

export function initWorldMap(el: HTMLCanvasElement): void {
  canvas = el; ctx = el.getContext("2d"); if (!ctx) return;
  resize();
  window.addEventListener("resize", resize);
  window.addEventListener("orientationchange", resize);
  window.addEventListener("load", () => { resize(); draw(performance.now()); });
  setTimeout(() => { resize(); draw(performance.now()); }, 350);
  document.addEventListener("visibilitychange", () => { if (!document.hidden) { resize(); draw(performance.now()); } });
  matchMedia("(prefers-color-scheme: dark)").addEventListener?.("change", resize);
  let last = 0;
  const tick = (t: number) => {
    if (!document.hidden && t - last > 90) {
      try { draw(t); } catch { /* keep the animation loop alive */ }
      last = t;
    }
    requestAnimationFrame(tick);
  };
  requestAnimationFrame(tick);
}

export function setWorldMapActive(codes: string[]): void {
  active = Array.isArray(codes) ? codes : [];
  draw(performance.now());
}

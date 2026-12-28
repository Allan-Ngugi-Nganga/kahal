type Msg = { id: number; handle: string; country: string; text: string; ts: number };
type Snapshot = {
  connections: number; msg_per_sec: number; p99_ms: number; cpu_percent: number;
  ram_mb: number; temp_c?: number; countries?: Record<string, number>;
};
type ServerConfig = { shutdown_at?: string; ends_at?: string; turnstile_site_key?: string; repo?: string };

const $ = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;
const chat = $<HTMLElement>("chat");
const form = $<HTMLFormElement>("form");
const input = $<HTMLInputElement>("input");
const jump = $<HTMLButtonElement>("jump");
const notice = $<HTMLElement>("notice");
const handleEl = $<HTMLElement>("handle");
const MAX_NODES = 120;
const MAX_KEPT = 400;

let ws: WebSocket | null = null;
let paused = false;
let newCount = 0;
let ended = false;
let retry = 1000;
let cfg: ServerConfig = {};
let latestMsgs: Msg[] = [];
let turnstileWidget: string | null = null;
let tokenResolver: ((token: string) => void) | null = null;

function setNotice(text: string, err = false): void {
  notice.textContent = text;
  notice.classList.toggle("err", err);
}

function paintTelemetry(t: Snapshot): void {
  $<HTMLElement>("t-conn").textContent = String(t.connections);
  $<HTMLElement>("t-rate").textContent = t.msg_per_sec.toFixed(0);
  $<HTMLElement>("t-p99").textContent = t.p99_ms.toFixed(1);
  $<HTMLElement>("t-cpu").textContent = t.cpu_percent.toFixed(0);
  $<HTMLElement>("t-ram").textContent = t.ram_mb.toFixed(0);
  $<HTMLElement>("t-temp").textContent = t.temp_c == null ? "--" : t.temp_c.toFixed(0);
  const strip = $<HTMLElement>("countries");
  strip.textContent = "";
  const entries = Object.entries(t.countries ?? {}).sort((a, b) => b[1] - a[1]).slice(0, 8);
  for (const [code, n] of entries) {
    const el = document.createElement("span");
    el.className = "country";
    el.textContent = code;
    const b = document.createElement("b");
    b.textContent = String(n);
    el.appendChild(b);
    strip.appendChild(el);
  }
}

function scrollToBottom(): void {
  chat.scrollTop = chat.scrollHeight;
}

function addMessage(m: Msg, backlog = false): void {
  latestMsgs.push(m);
  if (latestMsgs.length > MAX_KEPT) latestMsgs = latestMsgs.slice(-MAX_KEPT);
  const row = document.createElement("div");
  row.className = "msg";
  const meta = document.createElement("span");
  meta.className = "meta";
  const who = document.createElement("b");
  who.textContent = "@" + m.handle;
  meta.appendChild(who);
  meta.appendChild(document.createTextNode(" " + (m.country || "XX")));
  const text = document.createElement("span");
  text.className = "text";
  text.textContent = m.text;
  const flag = document.createElement("button");
  flag.type = "button";
  flag.className = "flag";
  flag.title = "Flag this message";
  flag.setAttribute("aria-label", "Flag this message");
  flag.textContent = "⚑";
  flag.addEventListener("click", () => {
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    ws.send(JSON.stringify({ type: "flag", id: m.id }));
    flag.disabled = true;
    flag.textContent = "✓";
  });
  row.append(meta, text, flag);
  chat.appendChild(row);
  while (chat.children.length > MAX_NODES) chat.removeChild(chat.firstChild!);
  if (backlog) {
    scrollToBottom();
  } else if (paused) {
    newCount++;
    jump.hidden = false;
    jump.textContent = `${newCount} new message${newCount === 1 ? "" : "s"} ↓`;
  } else {
    scrollToBottom();
  }
}

chat.addEventListener("scroll", () => {
  const atBottom = chat.scrollHeight - chat.scrollTop - chat.clientHeight < 48;
  paused = !atBottom;
  if (!paused) {
    newCount = 0;
    jump.hidden = true;
  }
});

jump.addEventListener("click", () => {
  paused = false;
  newCount = 0;
  jump.hidden = true;
  scrollToBottom();
});

function onFrame(raw: string): void {
  let msg: any;
  try { msg = JSON.parse(raw); } catch { return; }
  switch (msg.type) {
    case "welcome":
      handleEl.textContent = "@" + msg.handle;
      break;
    case "messages":
      for (const m of msg.messages ?? []) addMessage(m as Msg, Boolean(msg.backlog));
      break;
    case "telemetry":
      paintTelemetry(msg.data as Snapshot);
      break;
    case "system":
      setNotice(msg.message || "system notice");
      if (String(msg.message || "").toLowerCase().includes("end")) {
        ended = true;
        input.disabled = true;
        form.querySelector("button")?.setAttribute("disabled", "true");
      }
      break;
    case "error":
      setNotice(msg.message || "blocked", true);
      setTimeout(() => setNotice(""), 3500);
      break;
  }
}

function connectWS(token: string): void {
  if (ended) return;
  const proto = location.protocol === "https:" ? "wss" : "ws";
  const q = token ? "?token=" + encodeURIComponent(token) : "";
  ws = new WebSocket(`${proto}://${location.host}/ws${q}`);
  ws.onopen = () => {
    retry = 1000;
    setNotice("");
  };
  ws.onmessage = (ev) => onFrame(String(ev.data));
  ws.onclose = () => {
    if (ended) return;
    setNotice("disconnected, reconnecting…", true);
    const delay = retry;
    retry = Math.min(retry * 2, 15000);
    setTimeout(async () => {
      if (ended) return;
      const fresh = await getTurnstileToken();
      connectWS(fresh);
    }, delay);
  };
  ws.onerror = () => ws?.close();
}

async function getTurnstileToken(): Promise<string> {
  const siteKey = cfg.turnstile_site_key || "";
  if (!siteKey) return "";
  return new Promise((resolve) => {
    const existing = (window as any).turnstile;
    const setup = (turnstile: any) => {
      tokenResolver = (token: string) => {
        tokenResolver = null;
        resolve(token);
      };
      if (!turnstileWidget) {
        turnstileWidget = turnstile.render("#turnstile", {
          sitekey: siteKey,
          callback: (token: string) => tokenResolver?.(token),
          "error-callback": () => resolve(""),
        });
      } else {
        turnstile.reset(turnstileWidget);
      }
    };
    if (existing) { setup(existing); return; }
    const script = document.createElement("script");
    script.src = "https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit";
    script.async = true;
    script.onload = () => setup((window as any).turnstile);
    script.onerror = () => resolve("");
    document.head.appendChild(script);
  });
}

function startCountdown(): void {
  const endRaw = cfg.shutdown_at || cfg.ends_at || "";
  const end = endRaw ? Date.parse(endRaw) : NaN;
  const el = $<HTMLElement>("countdown");
  const tick = () => {
    if (!Number.isFinite(end)) return;
    const ms = end - Date.now();
    if (ms <= 0) {
      el.textContent = "ENDED";
      return;
    }
    const total = Math.floor(ms / 1000);
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    el.textContent = `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
  };
  tick();
  setInterval(tick, 1000);
}

async function bootstrap(): Promise<void> {
  try {
    const res = await fetch("/config");
    cfg = await res.json();
  } catch { cfg = {}; }
  startCountdown();
  const proto = location.protocol === "https:" ? "wss" : "ws";
  $<HTMLElement>("stress-cmd").textContent =
    `go run github.com/Allan-Ngugi-Nganga/kahal/cmd/kahal-bench@latest -url ${proto}://${location.host}/ws -clients 200 -rate 1`;
  const token = await getTurnstileToken();
  connectWS(token);
}

form.addEventListener("submit", (ev) => {
  ev.preventDefault();
  const text = input.value.trim();
  if (!text || !ws || ws.readyState !== WebSocket.OPEN || ended) return;
  ws.send(JSON.stringify({ type: "message", body: text }));
  input.value = "";
  input.focus();
});

const dialog = $<HTMLDialogElement>("stress");
$<HTMLButtonElement>("stress-open").addEventListener("click", () => dialog.showModal());
$<HTMLButtonElement>("stress-close").addEventListener("click", () => dialog.close());
$<HTMLButtonElement>("stress-copy").addEventListener("click", async () => {
  const code = $<HTMLElement>("stress-cmd").textContent || "";
  try {
    await navigator.clipboard.writeText(code);
    setNotice("Command copied");
  } catch {
    setNotice("Select the command and copy it", true);
  }
});

void bootstrap();

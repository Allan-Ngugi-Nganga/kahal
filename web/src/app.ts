import {
  generateKeyPair,
  exportPublicKey,
  deriveSessionKey,
  verificationSeal,
  encryptMessage,
  decryptMessage,
  type KeyPair,
} from "../crypto";
import { initWorldMap, setWorldMapActive } from "./worldmap";

type TopCountry = { code: string; good_pct: number; chats: number };
type Telemetry = {
  online_count: number;
  active_pairs: number;
  countries_count: number;
  active_countries?: string[];
  top_countries?: TopCountry[];
  cpu_pct: number;
  ram_mb: number;
  temp_c?: number;
  p99_ms: number;
};
type Config = { repo?: string; turnstile_site_key?: string };
type ChatMsg = { me: boolean; text: string; ts: number };
type PassportData = { countries: Record<string, number>; farthest: number; longestSec: number; total: number };
type Notice = { kind: "searching" | "partner_left" | "status"; text?: string; messages?: number } | null;

const $ = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;

const landing = $<HTMLElement>("landing");
const chatView = $<HTMLElement>("chat-view");
const messagesEl = $<HTMLElement>("messages");
const input = $<HTMLInputElement>("message-input");
const sendBtn = $<HTMLButtonElement>("send-btn");
const skipBtn = $<HTMLButtonElement>("skip-btn");
const nextBtn = $<HTMLButtonElement>("next-btn");
const sealBtn = $<HTMLButtonElement>("seal-btn");
const passportOpen = $<HTMLButtonElement>("passport-open");
const landingPassport = $<HTMLButtonElement>("landing-passport");
const peerFlag = $<HTMLElement>("peer-flag");
const peerName = $<HTMLElement>("peer-name");
const peerDistance = $<HTMLElement>("peer-distance");
const toastEl = $<HTMLElement>("toast");
const STORE_KEY = "kahal.passport.v1";
const TOPICS = new Set(["", "late-night", "builders", "music", "tech", "vent"]);

let cfg: Config = {};
let ws: WebSocket | null = null;
let wsOpen = false;
let ended = false;
let selectedTopic = "";
let inChat = false;
let paired = false;
let searching = false;
let lastTopic = "";
let peerCountry = "XX";
let distanceKm = 0;

let pairId = "";
let privateKey: CryptoKey | null = null;
let myPub = "";
let peerPub: string | null = null;
let pendingPeerKey: string | null = null;
let sessionKey: CryptoKey | null = null;
let seal = "";
let sealShown = false;

let messages: ChatMsg[] = [];
let notice: Notice = null;
let partnerTyping = false;
let typingSent = false;
let typingTimer = 0;
let confirmNextUntil = 0;
let confirmSkipUntil = 0;
let pendingFind: string | null = null;
let retry = 1200;
let turnstileWidget: string | null = null;
let tokenResolver: ((token: string) => void) | null = null;
let matchStart = 0;
let matchActive = false;
let passport: PassportData = loadPassport();
let topCountries: TopCountry[] = [];
let ratedThisPair = false;
let regionNames: Intl.DisplayNames | null = null;
try { regionNames = new Intl.DisplayNames(["en"], { type: "region" }); } catch { /* older browsers */ }

function loadPassport(): PassportData {
  try {
    const raw = JSON.parse(localStorage.getItem(STORE_KEY) || "null");
    if (raw && typeof raw === "object") {
      const countries: Record<string, number> = {};
      if (raw.countries && typeof raw.countries === "object") {
        for (const [k, v] of Object.entries(raw.countries)) {
          if (typeof k === "string" && typeof v === "number" && v > 0) countries[k] = v;
        }
      }
      return {
        countries,
        farthest: Number(raw.farthest) || 0,
        longestSec: Number(raw.longestSec) || 0,
        total: Number(raw.total) || 0,
      };
    }
  } catch { /* private mode / corrupt storage */ }
  return { countries: {}, farthest: 0, longestSec: 0, total: 0 };
}
function savePassport(): void {
  try { localStorage.setItem(STORE_KEY, JSON.stringify(passport)); } catch { /* ignore */ }
}

function flagEmoji(code: string): string {
  const c = (code || "XX").toUpperCase();
  if (!/^[A-Z]{2}$/.test(c) || c === "XX") return "🌍";
  return String.fromCodePoint(0x1f1e6 + c.charCodeAt(0) - 65, 0x1f1e6 + c.charCodeAt(1) - 65);
}
function countryName(code: string): string {
  try { return regionNames?.of(code.toUpperCase()) || code; } catch { return code; }
}
function paintVibes(list: TopCountry[]): void {
  topCountries = Array.isArray(list) ? list : [];
  const landingBox = $<HTMLDetailsElement>("landing-vibes");
  const passportBox = $<HTMLElement>("passport-vibes");
  const landingList = $<HTMLOListElement>("landing-vibes-list");
  const passportList = $<HTMLOListElement>("passport-vibes-list");
  landingList.textContent = "";
  passportList.textContent = "";
  if (topCountries.length === 0) {
    landingBox.hidden = true;
    passportBox.hidden = true;
    return;
  }
  landingBox.hidden = false;
  passportBox.hidden = false;
  topCountries.forEach((t, i) => {
    const text = `${i + 1}. ${flagEmoji(t.code)} ${countryName(t.code)} · ${Math.round(t.good_pct)}%`;
    for (const ol of [landingList, passportList]) {
      const li = document.createElement("li");
      li.textContent = text;
      li.title = `${t.chats} rated chats`;
      ol.appendChild(li);
    }
  });
}
function fmtTime(ts: number): string {
  try {
    return new Date(ts).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  } catch { return ""; }
}
function fmtDuration(sec: number): string {
  const s = Math.max(0, Math.round(sec));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
}
function showToast(text: string, ms = 2200): void {
  toastEl.textContent = text;
  toastEl.hidden = false;
  window.clearTimeout((showToast as any).t);
  (showToast as any).t = window.setTimeout(() => { toastEl.hidden = true; }, ms);
}
function landingNote(text: string): void { $<HTMLElement>("landing-note").textContent = text; }

function updateHeader(): void {
  const flag = flagEmoji(peerCountry);
  peerFlag.textContent = flag;
  if (paired || peerCountry !== "XX") peerName.textContent = `Stranger · ${peerCountry}`;
  else peerName.textContent = "Stranger";
  if (paired) {
    peerDistance.textContent = `${Math.round(distanceKm)} km away`;
  } else if (searching) {
    peerDistance.textContent = "Searching…";
  } else {
    peerDistance.textContent = "Disconnected";
  }
  sealBtn.textContent = seal && sealShown ? seal : "Encrypted";
  updatePassportUI();
}

function setComposerEnabled(on: boolean): void {
  input.disabled = !on;
  sendBtn.disabled = !on;
  skipBtn.style.visibility = on ? "visible" : "hidden";
}

function updatePassportUI(): void {
  $<HTMLElement>("passport-total").textContent = String(passport.total);
  $<HTMLElement>("passport-distance").textContent = String(Math.round(passport.farthest));
  $<HTMLElement>("passport-longest").textContent = fmtDuration(passport.longestSec);
  const entries = Object.entries(passport.countries).sort((a, b) => b[1] - a[1]);
  $<HTMLElement>("passport-countries-count").textContent = String(entries.length);
  passportOpen.textContent = `Passport (${passport.total})`;
  landingPassport.textContent = passport.total ? `Passport (${passport.total})` : "Passport";
  const box = $<HTMLElement>("passport-countries");
  box.textContent = "";
  for (const [code, n] of entries) {
    const el = document.createElement("span");
    el.className = "passport-country";
    el.textContent = `${flagEmoji(code)} ${code}${n > 1 ? " ×" + n : ""}`;
    box.appendChild(el);
  }
  if (entries.length === 0) {
    const empty = document.createElement("span");
    empty.className = "modal-copy";
    empty.textContent = "Meet your first stranger to start your passport.";
    box.appendChild(empty);
  }
}

function recordMatch(country: string, dist: number): void {
  const c = /^[A-Z]{2}$/.test(country) ? country : "XX";
  passport.countries[c] = (passport.countries[c] || 0) + 1;
  passport.total += 1;
  passport.farthest = Math.max(passport.farthest, dist);
  savePassport();
  updatePassportUI();
}
function finishMatch(): void {
  if (matchActive && matchStart) {
    const sec = Math.max(1, Math.round((Date.now() - matchStart) / 1000));
    passport.longestSec = Math.max(passport.longestSec, sec);
    savePassport();
    updatePassportUI();
  }
  matchActive = false;
  matchStart = 0;
}

function renderMessages(): void {
  messagesEl.textContent = "";
  const inner = document.createElement("div");
  inner.className = "messages-inner";
  for (let i = 0; i < messages.length; i++) {
    const m = messages[i];
    const prev = i > 0 ? messages[i - 1] : null;
    const next = i + 1 < messages.length ? messages[i + 1] : null;
    const samePrev = prev !== null && prev.me === m.me;
    const row = document.createElement("div");
    row.className = `msg-row ${m.me ? "out" : "in"}${samePrev ? " same" : ""}`;
    const bubble = document.createElement("div");
    bubble.className = "bubble";
    bubble.textContent = m.text;
    row.appendChild(bubble);
    if (!next || next.me !== m.me) {
      const ts = document.createElement("div");
      ts.className = "ts";
      ts.textContent = fmtTime(m.ts);
      row.appendChild(ts);
    }
    inner.appendChild(row);
  }
  if (partnerTyping && paired) {
    const row = document.createElement("div");
    row.className = "typing-row";
    const bubble = document.createElement("div");
    bubble.className = "typing-bubble";
    bubble.setAttribute("aria-label", "Stranger is typing");
    for (let i = 0; i < 3; i++) bubble.appendChild(document.createElement("i"));
    row.appendChild(bubble);
    inner.appendChild(row);
  }
  if (notice) {
    const row = document.createElement("div");
    row.className = "notice-row";
    if (notice.kind === "partner_left") {
      if ((notice.messages || 0) >= 6) {
        const bar = document.createElement("div");
        bar.className = "endchat";
        const actions = document.createElement("div");
        actions.className = "endchat-actions";
        const good = document.createElement("button");
        good.type = "button";
        good.className = "good" + (ratedThisPair ? " rated" : "");
        good.textContent = ratedThisPair ? "Rated ✓" : "Good chat 👍";
        good.disabled = ratedThisPair;
        good.addEventListener("click", () => {
          if (ratedThisPair) return;
          if (!wsSend({ type: "rate", good: true })) { showToast("Connection lost"); return; }
          ratedThisPair = true;
          good.textContent = "Rated ✓";
          good.disabled = true;
          good.classList.add("rated");
        });
        const find = document.createElement("button");
        find.type = "button";
        find.textContent = "Find next stranger";
        find.addEventListener("click", () => startFind(lastTopic));
        const share = document.createElement("button");
        share.type = "button";
        share.textContent = "Share Passport";
        share.addEventListener("click", () => openPassport());
        actions.append(good, find, share);
        const foot = document.createElement("div");
        foot.className = "endchat-footer";
        foot.append("Enjoyed this? ");
        const site = document.createElement("button");
        site.type = "button";
        site.className = "linklike";
        site.textContent = "Share kahal.space";
        site.addEventListener("click", () => void shareSite());
        const mid = document.createElement("span");
        mid.textContent = " · ";
        const gh = document.createElement("a");
        gh.href = cfg.repo || "https://github.com/Allan-Ngugi-Nganga/kahal";
        gh.target = "_blank";
        gh.rel = "noopener";
        gh.textContent = "Open-source on GitHub ★";
        foot.append(site, mid, gh);
        bar.append(actions, foot);
        row.appendChild(bar);
      } else {
        const label = document.createElement("span");
        label.textContent = "Stranger left";
        const sep1 = document.createElement("span");
        sep1.className = "sep";
        sep1.textContent = "·";
        const find = document.createElement("button");
        find.type = "button";
        find.textContent = "Find next stranger";
        find.addEventListener("click", () => startFind(lastTopic));
        const sep2 = document.createElement("span");
        sep2.className = "sep";
        sep2.textContent = "·";
        const share = document.createElement("button");
        share.type = "button";
        share.textContent = "Share Passport";
        share.addEventListener("click", () => openPassport());
        row.append(label, sep1, find, sep2, share);
      }
    } else {
      row.textContent = notice.text || (notice.kind === "searching" ? "Searching for a stranger…" : "");
    }
    inner.appendChild(row);
  }
  messagesEl.appendChild(inner);
  if (partnerTyping || notice?.kind !== "partner_left") {
    messagesEl.scrollTop = messagesEl.scrollHeight;
  }
}

function clearCrypto(): void {
  privateKey = null;
  sessionKey = null;
  myPub = "";
  peerPub = null;
  pendingPeerKey = null;
  seal = "";
  sealShown = false;
  partnerTyping = false;
}

function disableChat(): void {
  paired = false;
  searching = false;
  setComposerEnabled(false);
  updateHeader();
  renderMessages();
}

function startSearchState(): void {
  finishMatch();
  clearCrypto();
  paired = false;
  searching = true;
  peerCountry = "XX";
  distanceKm = 0;
  pairId = "";
  messages = [];
  partnerTyping = false;
  ratedThisPair = false;
  notice = { kind: "searching" };
  setComposerEnabled(false);
  updateHeader();
  renderMessages();
}

function startFind(topic: string): void {
  if (!TOPICS.has(topic)) topic = "";
  lastTopic = topic;
  landing.hidden = true;
  document.body.classList.add("in-chat");
  chatView.hidden = false;
  inChat = true;
  startSearchState();
  if (wsOpen) {
    wsSend({ type: "find", topic });
  } else {
    pendingFind = topic;
    showToast("Connecting…");
  }
}

function showPartnerLeft(messagesCount = 0): void {
  if (!inChat || !paired) return;
  finishMatch();
  paired = false;
  searching = false;
  partnerTyping = false;
  clearCrypto();
  setComposerEnabled(false);
  ratedThisPair = false;
  notice = { kind: "partner_left", messages: messagesCount };
  updateHeader();
  renderMessages();
}

async function startMatch(msg: any): Promise<void> {
  finishMatch();
  clearCrypto();
  messages = [];
  partnerTyping = false;
  ratedThisPair = false;
  notice = null;
  paired = true;
  searching = false;
  pairId = typeof msg.pair_id === "string" ? msg.pair_id : "";
  peerCountry = typeof msg.peer_country === "string" ? msg.peer_country.toUpperCase() : "XX";
  distanceKm = Number(msg.distance_km) || 0;
  lastTopic = typeof msg.topic === "string" ? msg.topic : lastTopic;
  matchStart = Date.now();
  matchActive = true;
  recordMatch(peerCountry, distanceKm);
  setComposerEnabled(false);
  updateHeader();
  renderMessages();
  const myPair = pairId;
  try {
    const pair: KeyPair = await generateKeyPair();
    if (pairId !== myPair || !paired) return;
    privateKey = pair.privateKey;
    myPub = await exportPublicKey(pair.publicKey);
    if (pairId !== myPair || !paired) { clearCrypto(); return; }
    wsSend({ type: "key", key: myPub });
    if (pendingPeerKey) {
      const peerKey = pendingPeerKey;
      pendingPeerKey = null;
      await acceptPeerKey(peerKey, myPair);
    }
  } catch {
    showToast("Encryption setup failed", 3000);
  }
}

async function acceptPeerKey(key: string, myPair = pairId): Promise<void> {
  if (!paired || pairId !== myPair || !privateKey || !key) return;
  peerPub = key;
  try {
    const derived = await deriveSessionKey(privateKey, key);
    const nextSeal = await verificationSeal(myPub, key);
    // The pair may have been torn down while crypto.subtle was running.
    if (!paired || pairId !== myPair) return;
    sessionKey = derived;
    seal = nextSeal;
    sealShown = false;
    setComposerEnabled(true);
    updateHeader();
    renderMessages();
    input.focus();
  } catch {
    showToast("Could not derive the encryption key", 3000);
  }
}

function onKeyFrame(msg: any): void {
  const key = typeof msg.key === "string" ? msg.key : "";
  if (!key) return;
  if (!privateKey) {
    pendingPeerKey = key;
    return;
  }
  void acceptPeerKey(key);
}

async function onMsgFrame(msg: any): Promise<void> {
  const key = sessionKey;
  if (!key || typeof msg.iv !== "string" || typeof msg.data !== "string") return;
  const myPair = pairId;
  try {
    const text = await decryptMessage(key, msg.iv, msg.data);
    if (key !== sessionKey || pairId !== myPair) return;
    partnerTyping = false;
    messages.push({ me: false, text, ts: Date.now() });
    if (messages.length > 250) messages = messages.slice(-250);
    renderMessages();
  } catch {
    showToast("Could not decrypt a message");
  }
}

function handleFrame(msg: any): void {
  switch (msg?.type) {
    case "welcome":
      break;
    case "telemetry":
      if (msg.data) paintTelemetry(msg.data as Telemetry);
      break;
    case "topic_fallback":
      notice = { kind: "status", text: "No one is in that topic right now. Searching globally." };
      renderMessages();
      break;
    case "matched":
      void startMatch(msg);
      break;
    case "key":
      onKeyFrame(msg);
      break;
    case "msg":
      void onMsgFrame(msg);
      break;
    case "typing":
      if (paired) {
        partnerTyping = Boolean(msg.typing);
        renderMessages();
      }
      break;
    case "partner_left":
      showPartnerLeft(Number(msg.messages) || 0);
      break;
    case "rated":
      if (notice?.kind === "partner_left") {
        ratedThisPair = true;
        renderMessages();
      }
      break;
    case "reported":
      showToast("Report received");
      break;
    case "system":
      ended = true;
      setComposerEnabled(false);
      notice = { kind: "status", text: msg.message || "This test has ended." };
      updateHeader();
      renderMessages();
      break;
    case "error":
      if (msg.message) showToast(String(msg.message), 3000);
      break;
  }
}

function paintTelemetry(t: Telemetry): void {
  const n = Number(t.online_count) || 0;
  const c = Number(t.countries_count) || 0;
  $<HTMLElement>("online-count").textContent = `${n} online across ${c} ${c === 1 ? "country" : "countries"}`;
  setWorldMapActive(Array.isArray(t.active_countries) ? t.active_countries : []);
  paintVibes(Array.isArray(t.top_countries) ? t.top_countries : []);
  $<HTMLElement>("about-online").textContent = String(n);
  $<HTMLElement>("about-pairs").textContent = String(Number(t.active_pairs) || 0);
  $<HTMLElement>("about-countries").textContent = String(c);
  $<HTMLElement>("about-p99").textContent = (Number(t.p99_ms) || 0).toFixed(1);
  $<HTMLElement>("about-cpu").textContent = (Number(t.cpu_pct) || 0).toFixed(0);
  $<HTMLElement>("about-ram").textContent = (Number(t.ram_mb) || 0).toFixed(0);
  $<HTMLElement>("about-temp").textContent = t.temp_c == null ? "--" : Number(t.temp_c).toFixed(0);
}

function wsSend(obj: unknown): boolean {
  if (!ws || ws.readyState !== WebSocket.OPEN) return false;
  ws.send(JSON.stringify(obj));
  return true;
}

function getTurnstileToken(): Promise<string> {
  const siteKey = cfg.turnstile_site_key || "";
  if (!siteKey) return Promise.resolve("");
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

async function connectWS(): Promise<void> {
  if (ended) return;
  const token = await getTurnstileToken();
  const proto = location.protocol === "https:" ? "wss" : "ws";
  const url = `${proto}://${location.host}/ws${token ? "?token=" + encodeURIComponent(token) : ""}`;
  ws = new WebSocket(url);
  ws.onopen = () => {
    wsOpen = true;
    retry = 1200;
    if (pendingFind !== null) {
      const topic = pendingFind;
      pendingFind = null;
      wsSend({ type: "find", topic });
    }
  };
  ws.onmessage = (ev) => {
    try { handleFrame(JSON.parse(String(ev.data))); } catch { /* ignore malformed */ }
  };
  ws.onclose = () => {
    wsOpen = false;
    if (ended) return;
    if (paired) {
      finishMatch();
      paired = false;
      clearCrypto();
      partnerTyping = false;
      setComposerEnabled(false);
      notice = { kind: "status", text: "Connection lost. Reconnecting…" };
      updateHeader();
      renderMessages();
    }
    window.setTimeout(() => void connectWS(), retry);
    retry = Math.min(retry * 2, 15000);
  };
  ws.onerror = () => ws?.close();
}

async function sendMessage(): Promise<void> {
  const text = input.value.trim();
  const key = sessionKey;
  if (!text || !paired || !key || !wsOpen) return;
  if (new TextEncoder().encode(text).length > 700) {
    showToast("Message is too long", 2500);
    return;
  }
  input.value = "";
  stopTyping();
  try {
    const frame = await encryptMessage(key, text);
    if (key !== sessionKey || !paired) return;
    if (!wsSend({ type: "msg", iv: frame.iv, data: frame.data })) return;
    messages.push({ me: true, text, ts: Date.now() });
    if (messages.length > 250) messages = messages.slice(-250);
    renderMessages();
  } catch {
    showToast("Could not encrypt message");
  }
}

function stopTyping(): void {
  window.clearTimeout(typingTimer);
  if (typingSent && paired) wsSend({ type: "typing", typing: false });
  typingSent = false;
}
function noteTyping(): void {
  if (!paired || !sessionKey) return;
  if (!typingSent) {
    typingSent = true;
    wsSend({ type: "typing", typing: true });
  }
  window.clearTimeout(typingTimer);
  typingTimer = window.setTimeout(stopTyping, 1300);
}

function resetNext(): void {
  confirmNextUntil = 0;
  nextBtn.textContent = "Next";
  nextBtn.classList.remove("sure");
}
function resetSkip(): void {
  confirmSkipUntil = 0;
  skipBtn.textContent = "Skip";
  skipBtn.classList.remove("sure");
}
function doNext(): void {
  resetNext();
  resetSkip();
  if (paired) {
    finishMatch();
    wsSend({ type: "skip" });
    startSearchState();
  } else {
    startFind(lastTopic);
  }
}
function askNext(): void {
  const now = Date.now();
  if (now < confirmNextUntil) { doNext(); return; }
  confirmNextUntil = now + 2200;
  nextBtn.textContent = "Sure?";
  nextBtn.classList.add("sure");
  window.setTimeout(() => { if (Date.now() >= confirmNextUntil) resetNext(); }, 2250);
}
function askSkip(): void {
  const now = Date.now();
  if (now < confirmSkipUntil) { doNext(); return; }
  confirmSkipUntil = now + 2200;
  skipBtn.textContent = "Sure?";
  skipBtn.classList.add("sure");
  window.setTimeout(() => { if (Date.now() >= confirmSkipUntil) resetSkip(); }, 2250);
}

function openPassport(): void {
  updatePassportUI();
  $<HTMLDialogElement>("passport-modal").showModal();
}

function roundedRect(ctx: CanvasRenderingContext2D, x: number, y: number, w: number, h: number, r: number): void {
  ctx.beginPath();
  ctx.moveTo(x + r, y);
  ctx.arcTo(x + w, y, x + w, y + h, r);
  ctx.arcTo(x + w, y + h, x, y + h, r);
  ctx.arcTo(x, y + h, x, y, r);
  ctx.arcTo(x, y, x + w, y, r);
  ctx.closePath();
}

async function sharePassport(): Promise<void> {
  try {
    const dark = window.matchMedia("(prefers-color-scheme: dark)").matches;
    const canvas = document.createElement("canvas");
    canvas.width = 1200;
    canvas.height = 630;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    const bg = dark ? "#000000" : "#FFFFFF";
    const card = dark ? "#0F0F11" : "#F5F5F7";
    const fg = dark ? "#FFFFFF" : "#111111";
    const muted = dark ? "#8E8E93" : "#6E6E73";
    const blue = dark ? "#0A84FF" : "#007AFF";
    const border = dark ? "#222225" : "#E5E5EA";
    ctx.fillStyle = bg; ctx.fillRect(0, 0, 1200, 630);
    ctx.fillStyle = card; roundedRect(ctx, 60, 60, 1080, 510, 36); ctx.fill();
    ctx.strokeStyle = border; ctx.lineWidth = 2; ctx.stroke();
    ctx.fillStyle = fg;
    ctx.font = "800 74px -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText("kahal.", 110, 170);
    ctx.font = "700 42px -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText("My Passport", 110, 245);
    ctx.font = "600 30px -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    const stats: [string, string][] = [
      ["strangers met", String(passport.total)],
      ["countries", String(Object.keys(passport.countries).length)],
      ["farthest km", String(Math.round(passport.farthest))],
      ["longest chat", fmtDuration(passport.longestSec)],
    ];
    stats.forEach(([label, value], i) => {
      const x = 110 + i * 250;
      ctx.fillStyle = fg; ctx.font = "800 58px -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
      ctx.fillText(value, x, 355);
      ctx.fillStyle = muted; ctx.font = "600 22px -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
      ctx.fillText(label, x, 392);
    });
    ctx.fillStyle = blue; ctx.font = "700 28px -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText("kahal.space", 110, 500);
    ctx.fillStyle = muted; ctx.font = "600 24px -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText("End-to-end encrypted · Zero logs · 35W mini-PC", 315, 500);
    const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/png"));
    if (!blob) return;
    const file = new File([blob], "kahal-passport.png", { type: "image/png" });
    const nav = navigator as any;
    if (typeof nav.share === "function" && typeof nav.canShare === "function" && nav.canShare({ files: [file] })) {
      try { await nav.share({ files: [file], title: "My Kahal Passport", text: "Who I met on kahal.space" }); return; } catch { /* user cancelled or unsupported */ }
    }
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url; a.download = "kahal-passport.png"; a.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 5000);
  } catch {
    showToast("Could not create share card");
  }
}

async function shareSite(): Promise<void> {
  const url = "https://kahal.space";
  const nav = navigator as any;
  if (typeof nav.share === "function") {
    try {
      await nav.share({ title: "Kahal", text: "Talk to a stranger. End-to-end encrypted.", url });
      return;
    } catch { /* fall through to copy */ }
  }
  try {
    await navigator.clipboard.writeText(url);
    showToast("Link copied");
  } catch {
    showToast(url);
  }
}

function initDialogs(): void {
  document.querySelectorAll<HTMLButtonElement>("[data-close]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const id = btn.dataset.close || "";
      const dlg = document.getElementById(id) as HTMLDialogElement | null;
      dlg?.close();
    });
  });
  $<HTMLButtonElement>("about-open").addEventListener("click", () => $<HTMLDialogElement>("about-modal").showModal());
  passportOpen.addEventListener("click", openPassport);
  landingPassport.addEventListener("click", openPassport);
  $<HTMLButtonElement>("share-btn").addEventListener("click", () => void sharePassport());
  $<HTMLButtonElement>("passport-share").addEventListener("click", () => void sharePassport());
}

function init(): void {
  updatePassportUI();
  initWorldMap($<HTMLCanvasElement>("worldmap"));
  initDialogs();

  document.querySelectorAll<HTMLButtonElement>(".chip").forEach((chip) => {
    chip.addEventListener("click", () => {
      const topic = chip.dataset.topic || "";
      if (!TOPICS.has(topic)) return;
      selectedTopic = topic;
      document.querySelectorAll<HTMLButtonElement>(".chip").forEach((c) => c.classList.toggle("active", c === chip));
    });
  });
  $<HTMLButtonElement>("start").addEventListener("click", () => {
    landingNote("");
    startFind(selectedTopic);
  });
  $<HTMLButtonElement>("send-btn").addEventListener("click", () => void sendMessage());
  input.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter" && !ev.shiftKey) { ev.preventDefault(); void sendMessage(); }
  });
  input.addEventListener("input", noteTyping);
  skipBtn.addEventListener("click", askSkip);
  nextBtn.addEventListener("click", askNext);
  sealBtn.addEventListener("click", () => {
    sealShown = !sealShown;
    updateHeader();
  });
  window.addEventListener("keydown", (ev) => {
    if (ev.key !== "Escape") return;
    if (document.querySelector("dialog[open]")) return;
    if (inChat && !ended) { ev.preventDefault(); doNext(); }
  });

  fetch("/config")
    .then((r) => r.json())
    .then((c: Config) => {
      cfg = c || {};
      if (cfg.repo) $<HTMLAnchorElement>("about-github").href = cfg.repo;
    })
    .catch(() => { cfg = {}; })
    .finally(() => {
      void connectWS();
      fetch("/telemetry")
        .then((r) => r.json())
        .then((t: Telemetry) => paintTelemetry(t))
        .catch(() => { $<HTMLElement>("online-count").textContent = "Live count unavailable"; });
    });
}

void init();

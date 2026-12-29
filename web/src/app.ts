import {
  generateKeyPair,
  exportPublicKey,
  deriveSessionKey,
  verificationSeal,
  encryptMessage,
  decryptMessage,
  type KeyPair,
} from "../crypto";
import type { VoiceApi, VoiceClip } from "./voice";
import { initWorldMap, setWorldMapActive } from "./worldmap";

type TopCountry = { code: string; good_pct: number; chats: number };
type Telemetry = {
  online_count: number;
  active_pairs: number;
  countries_count: number;
  active_countries?: string[];
  top_countries?: TopCountry[];
  p99_ms: number;
};
type Config = { repo?: string; turnstile_site_key?: string };
type ChatMsg = { me: boolean; text?: string; ts: number; voice?: VoiceClip };
type PassportData = { countries: Record<string, number>; farthest: number; longestSec: number; total: number };
type Notice = { kind: "searching" | "partner_left" | "status"; text?: string; messages?: number } | null;
type Lang = "en" | "es" | "pt" | "fr" | "de" | "ja" | "ar" | "zh";

const LANG_CODES: Lang[] = ["en", "es", "pt", "fr", "de", "ja", "ar", "zh"];
const SKIP_COOLDOWN_MS = 10000;
const ICEBREAKERS = (((window as any).KAHAL_ICEBREAKERS || []) as string[]);
const I18N = ((window as any).KAHAL_I18N || {}) as Record<string, Record<string, string>>;
let lang: Lang = "en";
function t(key: string): string { return I18N[lang]?.[key] ?? I18N.en?.[key] ?? key; }
function tReplace(key: string, values: Record<string, string | number>): string {
  let s = t(key);
  for (const [k, v] of Object.entries(values)) s = s.replace(`{${k}}`, String(v));
  return s;
}
function detectLang(): Lang {
  try {
    const saved = localStorage.getItem("kahal.lang");
    if (saved && LANG_CODES.includes(saved as Lang)) return saved as Lang;
  } catch { /* ignore */ }
  const candidates = Array.isArray(navigator.languages) && navigator.languages.length ? navigator.languages : [navigator.language];
  for (const raw of candidates) {
    const code = String(raw || "").toLowerCase().split("-")[0];
    if (LANG_CODES.includes(code as Lang)) return code as Lang;
  }
  return "en";
}

const $ = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;

function isIOSDevice(): boolean {
  const platform = navigator.platform || "";
  return /iPad|iPhone|iPod/.test(platform) || (platform === "MacIntel" && navigator.maxTouchPoints > 1);
}
const isIOS = isIOSDevice();
if (isIOS) document.documentElement.classList.add("ios");

const landing = $<HTMLElement>("landing");
const chatView = $<HTMLElement>("chat-view");
const messagesEl = $<HTMLElement>("messages");
const input = $<HTMLInputElement>("message-input");
const sendBtn = $<HTMLButtonElement>("send-btn");
const skipBtn = $<HTMLButtonElement>("skip-btn");
const nextBtn = $<HTMLButtonElement>("next-btn");
const sealBtn = $<HTMLButtonElement>("seal-btn");
const reportBtn = $<HTMLButtonElement>("report-btn");
const passportOpen = $<HTMLButtonElement>("passport-open");
const landingPassport = $<HTMLButtonElement>("landing-passport");
const peerFlag = $<HTMLElement>("peer-flag");
const peerName = $<HTMLElement>("peer-name");
const peerDistance = $<HTMLElement>("peer-distance");
const chatHeadline = $<HTMLElement>("chat-headline");
const toastEl = $<HTMLElement>("toast");
const livePill = $<HTMLElement>("live-pill");
const earlyNote = $<HTMLElement>("early-note");
const vibesOpen = $<HTMLButtonElement>("vibes-open");
const STORE_KEY = "kahal.passport.v1";

let cfg: Config = {};
let ws: WebSocket | null = null;
let wsOpen = false;
let ended = false;
let inChat = false;
let paired = false;
let searching = false;
let peerCountry = "XX";
let distanceKm = 0;

let pairId = "";
let privateKey: CryptoKey | null = null;
let myPub = "";
let peerPub: string | null = null;
let pendingPeerKey: string | null = null;
let sessionKey: CryptoKey | null = null;
let seal = "";
let sendCounter = 0;
let recvCounter = 0;
let reportedThisPair = false;

let voice: VoiceApi | null = null;

let messages: ChatMsg[] = [];

let notice: Notice = null;
let partnerTyping = false;
let typingSent = false;
let typingTimer = 0;
let confirmNextUntil = 0;
let confirmSkipUntil = 0;
let pendingFind = false;
let retry = 1200;
let matchStart = 0;
let matchActive = false;
let revealed = false;
let matchCounted = false;
let receivedAny = false;
let icebreaker = "";
let skipCooldownTimer = 0;
let passport: PassportData = loadPassport();
let topCountries: TopCountry[] = [];
let lastTelemetry: Telemetry | null = null;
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
  return String.fromCodePoint(...[...c].map((ch) => 0x1f1e6 + ch.charCodeAt(0) - 65));
}
function countryName(code: string): string {
  if (code.toUpperCase() === "XX") return t("chat.earth");
  try { return regionNames?.of(code.toUpperCase()) || code; } catch { return code; }
}
function placeLabel(code: string): string {
  const c = (code || "XX").toUpperCase();
  if (!/^[A-Z]{2}$/.test(c) || c === "XX") return t("chat.earth");
  return `${flagEmoji(c)} ${countryName(c)}`;
}
function pickIcebreaker(pair: string): string {
  let h = 0;
  for (let i = 0; i < pair.length; i++) h = (h * 31 + pair.charCodeAt(i)) >>> 0;
  return ICEBREAKERS[h % ICEBREAKERS.length] || "";
}
function paintVibes(list: TopCountry[]): void {
  topCountries = Array.isArray(list) ? list : [];
  const passportBox = $<HTMLElement>("passport-vibes");
  const passportList = $<HTMLOListElement>("passport-vibes-list");
  const modalList = $<HTMLOListElement>("vibes-list");
  const empty = $<HTMLElement>("vibes-empty");
  passportList.textContent = "";
  modalList.textContent = "";
  if (topCountries.length === 0) {
    passportBox.hidden = true;
    modalList.hidden = true;
    empty.hidden = false;
    return;
  }
  passportBox.hidden = false;
  modalList.hidden = false;
  empty.hidden = true;
  topCountries.forEach((entry, i) => {
    const text = `${i + 1}. ${countryName(entry.code)} · ${Math.round(entry.good_pct)}%`;
    for (const ol of [passportList, modalList]) {
      const li = document.createElement("li");
      li.textContent = text;
      li.title = tReplace("passport.rated_chats", { n: entry.chats });
      ol.appendChild(li);
    }
  });
}
function fmtTime(ts: number): string {
  try {
    return new Date(ts).toLocaleTimeString(lang, { hour: "numeric", minute: "2-digit" });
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
  peerFlag.textContent = revealed ? flagEmoji(peerCountry) : "··";
  peerName.textContent = revealed ? countryName(peerCountry) : t("chat.stranger");
  chatHeadline.textContent = revealed
    ? tReplace("chat.header_after", { country: placeLabel(peerCountry) })
    : t("chat.header_before");
  if (paired) {
    if (revealed && peerCountry !== "XX") {
      peerDistance.textContent = tReplace("chat.km_away", { km: Math.round(distanceKm) });
    } else {
      peerDistance.textContent = t("chat.connected");
    }
  } else if (searching) {
    peerDistance.textContent = t("chat.searching");
  } else {
    peerDistance.textContent = t("chat.disconnected");
  }
  sealBtn.textContent = seal || t("chat.encrypted");
  updatePassportUI();
  voice?.updateChip();
  updateSkipCooldown();
}

function stopSkipCooldown(): void {
  window.clearTimeout(skipCooldownTimer);
  skipCooldownTimer = 0;
}

function skipRemainingMs(): number {
  if (!paired || receivedAny || !matchStart) return 0;
  return Math.max(0, SKIP_COOLDOWN_MS - (Date.now() - matchStart));
}

function updateSkipCooldown(): void {
  stopSkipCooldown();
  const remaining = skipRemainingMs();
  const locked = remaining > 0;
  for (const btn of [skipBtn, nextBtn]) {
    btn.disabled = locked;
    btn.setAttribute("aria-disabled", String(locked));
  }
  if (locked) skipCooldownTimer = window.setTimeout(updateSkipCooldown, 100);
}

function setComposerEnabled(on: boolean): void {
  input.disabled = !on;
  skipBtn.style.visibility = on ? "visible" : "hidden";
  voice?.setEnabled(on);
}

function updatePassportUI(): void {
  $<HTMLElement>("passport-total").textContent = String(passport.total);
  $<HTMLElement>("passport-distance").textContent = String(Math.round(passport.farthest));
  $<HTMLElement>("passport-longest").textContent = fmtDuration(passport.longestSec);
  const entries = Object.entries(passport.countries).sort((a, b) => b[1] - a[1]);
  $<HTMLElement>("passport-countries-count").textContent = String(entries.length);
  const withCount = tReplace("chat.passport_count", { n: passport.total });
  passportOpen.textContent = withCount;
  landingPassport.textContent = passport.total ? withCount : t("nav.passport");
  const box = $<HTMLElement>("passport-countries");
  box.textContent = "";
  for (const [code, n] of entries) {
    const el = document.createElement("span");
    el.className = "passport-country";
    el.textContent = `${countryName(code)} (${code})${n > 1 ? " ×" + n : ""}`;
    box.appendChild(el);
  }
  if (entries.length === 0) {
    const empty = document.createElement("span");
    empty.className = "modal-copy";
    empty.textContent = t("passport.empty");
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
  if (paired && !matchCounted) {
    matchCounted = true;
    recordMatch("XX", 0);
  }
  if (matchActive && matchStart) {
    const sec = Math.max(1, Math.round((Date.now() - matchStart) / 1000));
    passport.longestSec = Math.max(passport.longestSec, sec);
    savePassport();
    updatePassportUI();
  }
  matchActive = false;
  matchStart = 0;
  stopSkipCooldown();
}

function makeReportButton(): HTMLButtonElement {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.textContent = t("chat.report");
  btn.disabled = reportedThisPair;
  btn.addEventListener("click", reportAndNext);
  return btn;
}

function reportAndNext(): void {
  if (reportedThisPair) return;
  reportedThisPair = true;
  reportBtn.disabled = true;
  if (!wsSend({ type: "report" })) {
    showToast(t("chat.connection_lost_short"));
    return;
  }
  showToast(t("toast.report_received"));
  window.setTimeout(() => { if (inChat && !ended) doNext(); }, 120);
}

function renderMessages(): void {
  messagesEl.textContent = "";
  const inner = document.createElement("div");
  inner.className = "messages-inner";
  if (icebreaker && paired) {
    const ice = document.createElement("div");
    ice.className = "icebreaker-row";
    ice.textContent = icebreaker;
    inner.appendChild(ice);
  }
  for (let i = 0; i < messages.length; i++) {
    const m = messages[i];
    const prev = i > 0 ? messages[i - 1] : null;
    const next = i + 1 < messages.length ? messages[i + 1] : null;
    const samePrev = prev !== null && prev.me === m.me;
    const row = document.createElement("div");
    row.className = `msg-row ${m.me ? "out" : "in"}${samePrev ? " same" : ""}`;
    if (m.voice) {
      row.appendChild(voice!.makeBubble(m.voice));
    } else {
      const bubble = document.createElement("div");
      bubble.className = "bubble";
      bubble.textContent = m.text || "";
      row.appendChild(bubble);
    }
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
    bubble.setAttribute("aria-label", t("chat.typing"));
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
        good.textContent = ratedThisPair ? t("chat.rated") : t("chat.good_chat");
        good.disabled = ratedThisPair;
        good.addEventListener("click", () => {
          if (ratedThisPair) return;
          if (!wsSend({ type: "rate", good: true })) { showToast(t("chat.connection_lost_short")); return; }
          ratedThisPair = true;
          good.textContent = t("chat.rated");
          good.disabled = true;
          good.classList.add("rated");
        });
        const find = document.createElement("button");
        find.type = "button";
        find.textContent = t("chat.find_next");
        find.addEventListener("click", () => startFind());
        const share = document.createElement("button");
        share.type = "button";
        share.textContent = t("chat.share_passport");
        share.addEventListener("click", () => openPassport());
        actions.append(good, find, share, makeReportButton());
        const foot = document.createElement("div");
        foot.className = "endchat-footer";
        foot.append(t("chat.enjoyed") + " ");
        const site = document.createElement("button");
        site.type = "button";
        site.className = "linklike";
        site.textContent = t("chat.share_site");
        site.addEventListener("click", () => void shareSite());
        const mid = document.createElement("span");
        mid.textContent = " · ";
        const gh = document.createElement("a");
        gh.href = cfg.repo || "https://github.com/Allan-Ngugi-Nganga/kahal";
        gh.target = "_blank";
        gh.rel = "noopener";
        gh.textContent = t("chat.github_share");
        foot.append(site, mid, gh);
        bar.append(actions, foot);
        row.appendChild(bar);
      } else {
        const label = document.createElement("span");
        label.textContent = t("chat.stranger_left");
        const sep1 = document.createElement("span");
        sep1.className = "sep";
        sep1.textContent = "·";
        const find = document.createElement("button");
        find.type = "button";
        find.textContent = t("chat.find_next");
        find.addEventListener("click", () => startFind());
        const sep2 = document.createElement("span");
        sep2.className = "sep";
        sep2.textContent = "·";
        const share = document.createElement("button");
        share.type = "button";
        share.textContent = t("chat.share_passport");
        share.addEventListener("click", () => openPassport());
        const sep3 = document.createElement("span");
        sep3.className = "sep";
        sep3.textContent = "·";
        row.append(label, sep1, find, sep2, share, sep3, makeReportButton());
      }
    } else {
      row.textContent = notice.text || (notice.kind === "searching" ? t("chat.searching_long") : "");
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
  sendCounter = 0;
  recvCounter = 0;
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
  voice?.reset();
  clearCrypto();
  reportedThisPair = false;
  reportBtn.disabled = true;
  paired = false;
  searching = true;
  peerCountry = "XX";
  revealed = false;
  matchCounted = false;
  receivedAny = false;
  icebreaker = "";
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

function startFind(): void {
  landing.hidden = true;
  document.body.classList.add("in-chat");
  chatView.hidden = false;
  inChat = true;
  startSearchState();
  if (wsOpen) {
    wsSend({ type: "find" });
  } else {
    pendingFind = true;
    showToast(t("chat.connecting"));
  }
}

function showPartnerLeft(messagesCount = 0): void {
  if (!inChat || !paired) return;
  finishMatch();
  paired = false;
  searching = false;
  partnerTyping = false;
  revealed = false;
  receivedAny = false;
  icebreaker = "";
  peerCountry = "XX";
  distanceKm = 0;
  clearCrypto();
  setComposerEnabled(false);
  ratedThisPair = false;
  voice?.reset();
  reportBtn.disabled = reportedThisPair;
  notice = { kind: "partner_left", messages: messagesCount };
  updateHeader();
  renderMessages();
}

async function startMatch(msg: any): Promise<void> {
  finishMatch();
  voice?.reset();
  clearCrypto();
  reportedThisPair = false;
  reportBtn.disabled = false;
  messages = [];
  partnerTyping = false;
  ratedThisPair = false;
  notice = null;
  paired = true;
  searching = false;
  pairId = typeof msg.pair_id === "string" ? msg.pair_id : "";
  peerCountry = "XX";
  distanceKm = 0;
  revealed = false;
  matchCounted = false;
  receivedAny = false;
  icebreaker = pickIcebreaker(pairId);
  matchStart = Date.now();
  matchActive = true;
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
    showToast(t("toast.encryption_setup_failed"), 3000);
  }
}

async function acceptPeerKey(key: string, myPair = pairId): Promise<void> {
  if (!paired || pairId !== myPair || !privateKey || !key || sessionKey) return;
  peerPub = key;
  try {
    const derived = await deriveSessionKey(privateKey, key, myPair);
    const nextSeal = await verificationSeal(myPub, key);
    // The pair may have been torn down while crypto.subtle was running.
    if (!paired || pairId !== myPair || sessionKey) return;
    sessionKey = derived;
    seal = nextSeal;
    sendCounter = 0;
    recvCounter = 0;
    setComposerEnabled(true);
    updateHeader();
    renderMessages();
    input.focus();
  } catch {
    showToast(t("toast.key_derive_failed"), 3000);
  }
}

function onKeyFrame(msg: any): void {
  if (sessionKey) return;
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
    const decoded = await decryptMessage(key, msg.iv, msg.data);
    if (key !== sessionKey || pairId !== myPair) return;
    if (decoded.counter <= recvCounter) return;
    recvCounter = decoded.counter;
    partnerTyping = false;
    messages.push({ me: false, text: decoded.text, ts: Date.now() });
    receivedAny = true;
    updateSkipCooldown();
    voice?.onTextReceived();
    if (messages.length > 250) messages = messages.slice(-250);
    renderMessages();
  } catch {
    showToast(t("toast.decrypt_failed"));
  }
}

function onReveal(msg: any): void {
  if (!paired) return;
  const code = typeof msg.peer_country === "string" ? msg.peer_country.toUpperCase() : "XX";
  peerCountry = /^[A-Z]{2}$/.test(code) ? code : "XX";
  distanceKm = Number(msg.distance_km) || 0;
  revealed = true;
  if (!matchCounted) {
    matchCounted = true;
    recordMatch(peerCountry, distanceKm);
  }
  updateHeader();
  renderMessages();
}

function handleFrame(msg: any): void {
  switch (msg?.type) {
    case "welcome":
      break;
    case "telemetry":
      if (msg.data) paintTelemetry(msg.data as Telemetry);
      break;
    case "matched":
      void startMatch(msg);
      break;
    case "reveal":
      onReveal(msg);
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
    case "voice_ready":
    case "voice_ok":
    case "voice_off":
    case "vn_start":
    case "vn_chunk":
    case "vn_end":
      voice?.handleFrame(msg);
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
      showToast(t("toast.report_received"));
      break;
    case "system":
      ended = true;
      setComposerEnabled(false);
      notice = { kind: "status", text: msg.message || t("chat.ended") };
      updateHeader();
      renderMessages();
      break;
    case "error":
      if (msg.message) showToast(String(msg.message), 3000);
      break;
  }
}

function renderLive(): void {
  if (!lastTelemetry) {
    livePill.hidden = true;
    earlyNote.hidden = true;
    return;
  }
  const n = Number(lastTelemetry.online_count);
  const c = Number(lastTelemetry.countries_count);
  if (!Number.isFinite(n) || !Number.isFinite(c)) {
    livePill.hidden = true;
    earlyNote.hidden = true;
    return;
  }
  if (n < 10) {
    livePill.hidden = true;
    earlyNote.hidden = false;
    return;
  }
  const nf = new Intl.NumberFormat(lang);
  $<HTMLElement>("online-count").textContent = tReplace(c === 1 ? "live.online_one" : "live.online_many", {
    n: nf.format(n),
    c: nf.format(c),
  });
  livePill.hidden = false;
  earlyNote.hidden = true;
}

function paintTelemetry(tData: Telemetry): void {
  lastTelemetry = tData;
  renderLive();
  const n = Number(tData.online_count);
  const c = Number(tData.countries_count);
  setWorldMapActive(Array.isArray(tData.active_countries) ? tData.active_countries : []);
  paintVibes(Array.isArray(tData.top_countries) ? tData.top_countries : []);
  $<HTMLElement>("about-online").textContent = String(n);
  $<HTMLElement>("about-pairs").textContent = String(Number(tData.active_pairs) || 0);
  $<HTMLElement>("about-countries").textContent = String(c);
  $<HTMLElement>("about-p99").textContent = (Number(tData.p99_ms) || 0).toFixed(1);
}

function wsSend(obj: unknown): boolean {
  if (!ws || ws.readyState !== WebSocket.OPEN) return false;
  ws.send(JSON.stringify(obj));
  return true;
}

function getTurnstileToken(): Promise<string | null> {
  return (window as any).KahalTurnstile?.getToken(cfg.turnstile_site_key || "", $<HTMLElement>("turnstile")) ?? Promise.resolve("");
}

async function connectWS(token?: string | null): Promise<void> {
  if (ended) return;
  if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) return;
  if (token === undefined || token === null) {
    token = await getTurnstileToken();
    if (token === null) {
      if (inChat) showToast(t("toast.verify_failed"), 3000);
      return;
    }
  }
  const proto = location.protocol === "https:" ? "wss" : "ws";
  const url = `${proto}://${location.host}/ws${token ? "?token=" + encodeURIComponent(token) : ""}`;
  ws = new WebSocket(url);
  ws.onopen = () => {
    wsOpen = true;
    retry = 1200;
    if (pendingFind) {
      pendingFind = false;
      wsSend({ type: "find" });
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
      voice?.reset();
      clearCrypto();
      partnerTyping = false;
      setComposerEnabled(false);
      notice = { kind: "status", text: t("chat.connection_lost") };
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
    showToast(t("toast.message_too_long"), 2500);
    return;
  }
  input.value = "";
  stopTyping();
  voice?.syncComposer();
  try {
    sendCounter += 1;
    const frame = await encryptMessage(key, text, sendCounter);
    if (key !== sessionKey || !paired) return;
    if (!wsSend({ type: "msg", iv: frame.iv, data: frame.data })) return;
    messages.push({ me: true, text, ts: Date.now() });
    voice?.onTextSent();
    if (messages.length > 250) messages = messages.slice(-250);
    renderMessages();
    voice?.syncComposer();
  } catch {
    showToast(t("toast.encrypt_failed"));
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
  nextBtn.textContent = t("chat.next");
  nextBtn.classList.remove("sure");
}
function resetSkip(): void {
  confirmSkipUntil = 0;
  skipBtn.textContent = t("chat.skip");
  skipBtn.classList.remove("sure");
}
function doNext(): void {
  if (paired && skipRemainingMs() > 0) return;
  resetNext();
  resetSkip();
  if (paired) {
    finishMatch();
    wsSend({ type: "skip" });
    startSearchState();
  } else {
    startFind();
  }
}
function askNext(): void {
  const now = Date.now();
  if (now < confirmNextUntil) { doNext(); return; }
  confirmNextUntil = now + 2200;
  nextBtn.textContent = t("chat.sure");
  nextBtn.classList.add("sure");
  window.setTimeout(() => { if (Date.now() >= confirmNextUntil) resetNext(); }, 2250);
}
function askSkip(): void {
  const now = Date.now();
  if (now < confirmSkipUntil) { doNext(); return; }
  confirmSkipUntil = now + 2200;
  skipBtn.textContent = t("chat.sure");
  skipBtn.classList.add("sure");
  window.setTimeout(() => { if (Date.now() >= confirmSkipUntil) resetSkip(); }, 2250);
}

function openPassport(): void {
  updatePassportUI();
  $<HTMLDialogElement>("passport-modal").showModal();
}

function openVibes(): void {
  paintVibes(topCountries);
  $<HTMLDialogElement>("vibes-modal").showModal();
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
    ctx.font = "800 74px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText("kahal.", 110, 170);
    ctx.font = "700 42px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText(t("passport.my_passport"), 110, 245);
    ctx.font = "600 30px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    const stats: [string, string][] = [
      [t("passport.strangers_met"), String(passport.total)],
      [t("passport.countries"), String(Object.keys(passport.countries).length)],
      [t("passport.farthest_km"), String(Math.round(passport.farthest))],
      [t("passport.longest_chat"), fmtDuration(passport.longestSec)],
    ];
    stats.forEach(([label, value], i) => {
      const x = 110 + i * 250;
      ctx.fillStyle = fg; ctx.font = "800 58px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
      ctx.fillText(value, x, 355);
      ctx.fillStyle = muted; ctx.font = "600 22px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
      ctx.fillText(label, x, 392);
    });
    ctx.fillStyle = blue; ctx.font = "700 28px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText("kahal.space", 110, 500);
    ctx.fillStyle = muted; ctx.font = "600 24px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText(t("passport.card_tagline"), 315, 500);
    const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/png"));
    if (!blob) return;
    const file = new File([blob], "kahal-passport.png", { type: "image/png" });
    const nav = navigator as any;
    if (typeof nav.share === "function" && typeof nav.canShare === "function" && nav.canShare({ files: [file] })) {
      try { await nav.share({ files: [file], title: t("passport.share_title"), text: t("passport.share_text") }); return; } catch { /* user cancelled or unsupported */ }
    }
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url; a.download = "kahal-passport.png"; a.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 5000);
  } catch {
    showToast(t("toast.share_card_failed"));
  }
}

async function shareSite(): Promise<void> {
  const url = "https://kahal.space";
  const nav = navigator as any;
  if (typeof nav.share === "function") {
    try {
      await nav.share({ title: t("share.title"), text: t("share.text"), url });
      return;
    } catch { /* fall through to copy */ }
  }
  try {
    await navigator.clipboard.writeText(url);
    showToast(t("toast.link_copied"));
  } catch {
    showToast(url);
  }
}

function applyI18n(): void {
  document.documentElement.lang = lang;
  document.documentElement.dir = lang === "ar" ? "rtl" : "ltr";
  document.title = t("meta.title");
  const desc = document.querySelector('meta[name="description"]');
  if (desc) desc.setAttribute("content", t("meta.description"));
  document.querySelectorAll<HTMLElement>("[data-i18n]").forEach((el) => {
    const key = el.dataset.i18n || "";
    if (key) el.textContent = t(key);
  });
  document.querySelectorAll<HTMLElement>("[data-i18n-aria]").forEach((el) => {
    const key = el.dataset.i18nAria || "";
    if (key) el.setAttribute("aria-label", t(key));
  });
  document.querySelectorAll<HTMLElement>("[data-i18n-title]").forEach((el) => {
    const key = el.dataset.i18nTitle || "";
    if (key) el.setAttribute("title", t(key));
  });
  document.querySelectorAll<HTMLInputElement>("[data-i18n-placeholder]").forEach((el) => {
    const key = el.dataset.i18nPlaceholder || "";
    if (key) el.setAttribute("placeholder", t(key));
  });
  try { regionNames = new Intl.DisplayNames([lang], { type: "region" }); } catch { regionNames = null; }
  $<HTMLElement>("lang-code").textContent = lang.toUpperCase();
  $<HTMLElement>("lang-menu").querySelectorAll<HTMLButtonElement>("button[data-lang]").forEach((b) => {
    b.setAttribute("aria-selected", String(b.dataset.lang === lang));
  });
  updateHeader();
  updatePassportUI();
  renderLive();
  renderMessages();
  paintVibes(topCountries);
  resetNext();
  resetSkip();
}

function setLanguage(next: Lang): void {
  if (!LANG_CODES.includes(next)) return;
  lang = next;
  try { localStorage.setItem("kahal.lang", lang); } catch { /* ignore */ }
  applyI18n();
  closeLangMenu();
}

function closeLangMenu(): void {
  const menu = $<HTMLElement>("lang-menu");
  const btn = $<HTMLButtonElement>("lang-btn");
  if (!menu.hidden) menu.hidden = true;
  btn.setAttribute("aria-expanded", "false");
}

function initLanguageMenu(): void {
  const btn = $<HTMLButtonElement>("lang-btn");
  const menu = $<HTMLElement>("lang-menu");
  btn.addEventListener("click", (ev) => {
    ev.stopPropagation();
    const open = menu.hidden;
    menu.hidden = !open;
    btn.setAttribute("aria-expanded", String(open));
  });
  menu.querySelectorAll<HTMLButtonElement>("button[data-lang]").forEach((item) => {
    item.addEventListener("click", () => setLanguage(item.dataset.lang as Lang));
  });
  document.addEventListener("click", (ev) => {
    if (menu.hidden) return;
    const target = ev.target as Element | null;
    if (!target?.closest(".lang-wrap")) closeLangMenu();
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && !menu.hidden) {
      closeLangMenu();
      btn.focus();
    }
  });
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
  vibesOpen.addEventListener("click", openVibes);
  passportOpen.addEventListener("click", openPassport);
  landingPassport.addEventListener("click", openPassport);
  reportBtn.addEventListener("click", reportAndNext);
  $<HTMLButtonElement>("share-btn").addEventListener("click", () => void sharePassport());
  $<HTMLButtonElement>("passport-share").addEventListener("click", () => void sharePassport());
}

function resetLandingScroll(): void {
  if (document.body.classList.contains("in-chat")) return;
  try { window.scrollTo(0, 0); } catch { /* ignore */ }
  document.documentElement.scrollTop = 0;
  document.body.scrollTop = 0;
}

function chatAtBottom(): boolean {
  return messagesEl.scrollHeight - messagesEl.scrollTop - messagesEl.clientHeight <= 8;
}

function syncChatViewport(keepBottom: boolean): void {
  const vv = window.visualViewport;
  if (!vv || !isIOS) return;
  const atBottom = inChat && chatAtBottom();
  document.documentElement.style.setProperty("--vvh", `${vv.height}px`);
  chatView.style.transform = `translateY(${vv.offsetTop}px)`;
  document.documentElement.classList.toggle("kb-open", vv.height < window.innerHeight - 100);
  if (keepBottom && atBottom) {
    window.requestAnimationFrame(() => {
      if (inChat) messagesEl.scrollTop = messagesEl.scrollHeight;
    });
  }
}

function initIOSViewport(): void {
  if (!isIOS || !window.visualViewport) return;
  const vv = window.visualViewport;
  const sync = () => syncChatViewport(true);
  vv.addEventListener("resize", sync);
  vv.addEventListener("scroll", sync);
  syncChatViewport(false);
}

function init(): void {
  lang = detectLang();
  try { history.scrollRestoration = "manual"; } catch { /* ignore */ }
  resetLandingScroll();
  window.addEventListener("pageshow", resetLandingScroll);
  window.addEventListener("load", resetLandingScroll);
  voice = (window as any).KahalVoice?.initVoice({
    t,
    toast: showToast,
    wsSend,
    render: renderMessages,
    getMessages: () => messages,
    addMessage: (m) => {
      messages.push(m);
      if (messages.length > 250) messages = messages.slice(-250);
    },
    state: () => ({ paired, sessionKey, pairId, ended }),
  }) || null;
  applyI18n();
  initWorldMap($<SVGSVGElement>("worldmap"));
  initDialogs();
  initLanguageMenu();
  initIOSViewport();

  let startingChat = false;
  async function beginChat(): Promise<void> {
    if (startingChat || inChat) return;
    startingChat = true;
    const startBtn = $<HTMLButtonElement>("start");
    startBtn.disabled = true;
    landingNote("");
    startFind();
    try {
      const token = await getTurnstileToken();
      if (token === null) {
        inChat = false;
        searching = false;
        pendingFind = false;
        document.body.classList.remove("in-chat");
        chatView.hidden = true;
        landing.hidden = false;
        $<HTMLElement>("turnstile").hidden = true;
        landingNote(t("toast.verify_failed"));
        return;
      }
      $<HTMLElement>("turnstile").hidden = true;
      await connectWS(token);
    } finally {
      startingChat = false;
      startBtn.disabled = false;
    }
  }
  $<HTMLButtonElement>("start").addEventListener("click", () => void beginChat());
  $<HTMLButtonElement>("send-btn").addEventListener("click", () => void sendMessage());
  sendBtn.addEventListener("pointerdown", (ev) => { ev.preventDefault(); });
  input.addEventListener("focus", () => {
    try { window.scrollTo(0, 0); } catch { /* ignore */ }
  });
  input.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter" && !ev.shiftKey) { ev.preventDefault(); void sendMessage(); }
  });
  input.addEventListener("input", () => {
    voice?.syncComposer();
    noteTyping();
  });
  skipBtn.addEventListener("click", askSkip);
  nextBtn.addEventListener("click", askNext);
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
      fetch("/telemetry")
        .then((r) => {
          if (!r.ok) throw new Error("telemetry unavailable");
          return r.json();
        })
        .then((tData: Telemetry) => paintTelemetry(tData))
        .catch(() => { livePill.hidden = true; earlyNote.hidden = true; });
    });
}

void init();

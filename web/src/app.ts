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
import type { VideoApi } from "./video";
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
type ChatMsg = {
  me: boolean;
  id?: string;
  text?: string;
  ts: number;
  voice?: VoiceClip;
  sticker?: string;
  customSticker?: string;
  reply?: { text: string; self: boolean };
  reaction?: string;
};
type PassportData = { countries: Record<string, number>; farthest: number; longestSec: number; total: number };
type Notice = { kind: "searching" | "partner_left" | "status"; text?: string; messages?: number } | null;
type Lang = "en" | "es" | "pt" | "fr" | "de" | "ja" | "ar" | "zh";

const LANG_CODES: Lang[] = ["en", "es", "pt", "fr", "de", "ja", "ar", "zh"];
const SKIP_COOLDOWN_MS = 10000;
const I18N = ((window as any).KAHAL_I18N || {}) as Record<string, Record<string, string>>;
let lang: Lang = "en";
function t(key: string): string { return I18N[lang]?.[key] ?? I18N.en?.[key] ?? key; }
function tReplace(key: string, values: Record<string, string | number>): string {
  let s = t(key);
  for (const [k, v] of Object.entries(values)) s = s.replace(`{${k}}`, String(v));
  return s;
}
function detectLang(): Lang {
  const pathLang = location.pathname.slice(1, 3);
  if (LANG_CODES.includes(pathLang as Lang)) return pathLang as Lang;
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
const input = $<HTMLTextAreaElement>("message-input");
const sendBtn = $<HTMLButtonElement>("send-btn");
const skipBtn = $<HTMLButtonElement>("skip-btn");
const sealBtn = $<HTMLButtonElement>("seal-btn");
const reportBtn = $<HTMLButtonElement>("report-btn");
const landingPassport = $<HTMLButtonElement>("landing-passport");
const peerFlag = $<HTMLElement>("peer-flag");
const peerName = $<HTMLElement>("peer-name");
const peerDistance = $<HTMLElement>("peer-distance");
const toastEl = $<HTMLElement>("toast");
const livePill = $<HTMLElement>("live-pill");
const earlyNote = $<HTMLElement>("early-note");
const vibesOpen = $<HTMLButtonElement>("vibes-open");
const replyBar = $<HTMLElement>("reply-bar");
const replyName = $<HTMLElement>("reply-name");
const replyPreview = $<HTMLElement>("reply-preview");
const replyCancel = $<HTMLButtonElement>("reply-cancel");
const STORE_KEY = "kahal.passport.v1";

let cfg: Config = {};
let ws: WebSocket | null = null;
let wsOpen = false;
let ended = false;
let inChat = false;
let paired = false;
let searching = false;
let quietTimer = 0;
let quietShown = false;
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
let video: VideoApi | null = null;
let voiceCall: any = null;
let customStickers: any = null;
let invite: any = null;
let videoMode = false;
let voiceMode = false;

let messages: ChatMsg[] = [];
let replyTo: { id: string; text: string; self: boolean } | null = null;

let notice: Notice = null;
let partnerTyping = false;
let typingSent = false;
let typingTimer = 0;
let confirmSkipUntil = 0;
let pendingFind = false;
let retry = 1200;
let matchStart = 0;
let matchActive = false;
let revealed = false;
let matchCounted = false;
let receivedAny = false;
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

const newId = (): string => Date.now().toString(36) + Math.random().toString(36).slice(2, 5);
function renderReplyBar(): void {
  if (!replyTo) {
    replyBar.hidden = true;
    return;
  }
  replyName.textContent = replyTo.self ? t("chat.you") : (peerName.textContent || t("chat.stranger"));
  replyPreview.textContent = replyTo.text;
  replyBar.hidden = false;
}
function clearReply(): void {
  replyTo = null;
  renderReplyBar();
}
function autoGrow(): void {
  input.style.height = "auto";
  input.style.height = Math.min(input.scrollHeight, 120) + "px";
}
function msgById(id: string): ChatMsg | undefined {
  return messages.find((m) => m.id === id);
}

function updateHeader(): void {
  const sub = peerDistance.closest(".peer-sub");
  if (sub) sub.classList.toggle("off", !paired && !searching);
  peerFlag.textContent = revealed ? flagEmoji(peerCountry) : "··";
  peerName.textContent = revealed ? countryName(peerCountry) : t("chat.stranger");
  if (paired) {
    if (revealed && peerCountry !== "XX") {
      peerDistance.textContent = distanceKm < 1
        ? t("chat.same_country")
        : tReplace("chat.km_away", { km: Math.round(distanceKm) });
    } else {
      peerDistance.textContent = t("chat.connected");
    }
  } else if (searching) {
    peerDistance.textContent = t("chat.searching");
  } else {
    peerDistance.textContent = t("chat.disconnected");
  }
  sealBtn.textContent = t("chat.encrypted");
  sealBtn.hidden = !paired;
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
  skipBtn.disabled = locked;
  skipBtn.setAttribute("aria-disabled", String(locked));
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
  const narrow = window.innerWidth <= 560;
  landingPassport.textContent = passport.total && !narrow ? withCount : t("nav.passport");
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
function armQuiet(): void {
  clearTimeout(quietTimer);
  quietShown = false;
  if (!voiceMode && !videoMode) quietTimer = setTimeout(() => {
    if (!searching || notice?.kind !== "searching") return;
    quietShown = true;
    renderMessages();
  }, 15000);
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
  for (let i = 0; i < messages.length; i++) {
    const m = messages[i];
    const prev = i > 0 ? messages[i - 1] : null;
    const next = i + 1 < messages.length ? messages[i + 1] : null;
    const samePrev = prev !== null && prev.me === m.me;
    const row = document.createElement("div");
    row.className = `msg-row ${m.me ? "out" : "in"}${samePrev ? " same" : ""}`;
    if (m.id) row.dataset.msgId = m.id;
    if (m.customSticker) {
      const img = document.createElement("img");
      img.className = "sticker sticker-custom";
      img.src = m.customSticker;
      img.alt = t("chat.sticker");
      img.width = 120;
      img.height = 120;
      img.draggable = false;
      row.appendChild(img);
    } else if (m.sticker) {
      const img = document.createElement("img");
      img.className = "sticker";
      img.src = "/static/stickers/" + m.sticker + ".svg";
      img.alt = t("chat.sticker");
      img.width = 92;
      img.height = 92;
      img.draggable = false;
      row.appendChild(img);
    } else if (m.voice) {
      row.appendChild(voice!.makeBubble(m.voice));
    } else {
      const bubble = document.createElement("div");
      bubble.className = "bubble";
      if (m.reply) {
        const q = document.createElement("div");
        q.className = "quote";
        const qn = document.createElement("b");
        qn.textContent = (m.reply.self === m.me) ? t("chat.you") : (peerName.textContent || t("chat.stranger"));
        const qt = document.createElement("span");
        qt.textContent = m.reply.text;
        q.append(qn, qt);
        bubble.appendChild(q);
      }
      bubble.appendChild(document.createTextNode(m.text || ""));
      row.appendChild(bubble);
    }
    if (m.reaction) {
      const badge = document.createElement("span");
      badge.className = "react-badge";
      badge.textContent = m.reaction;
      row.appendChild(badge);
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
  if (notice?.kind === "searching") {
    if (!voiceMode && !videoMode) {
      const card = document.createElement("div");
      card.className = "search-card";
      card.innerHTML = '<div class="search-dots"><i></i><i></i><i></i></div><div class="search-label"></div>';
      (card.lastElementChild as HTMLElement).textContent = t("chat.searching_long");
      const cancel = document.createElement("a");
      cancel.className = "search-cancel";
      cancel.href = "/";
      cancel.textContent = t("call.cancel");
      cancel.addEventListener("click", (e) => { e.preventDefault(); leaveToLanding(); });
      card.appendChild(cancel);
      if (quietShown) {
        const quiet = document.createElement("div");
        quiet.className = "search-quiet";
        quiet.innerHTML = '<p></p><button type="button" class="search-share"></button>';
        quiet.firstElementChild!.textContent = (window as any).KahalQuiet?.() ?? t("chat.quiet");
        const share = quiet.lastElementChild as HTMLButtonElement;
        share.textContent = t("chat.share_friend");
        share.addEventListener("click", () => void shareSite());
        card.appendChild(quiet);
      }
      inner.appendChild(card);
    }
  } else if (notice) {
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
        find.addEventListener("click", () => findAgain());
        actions.append(good, find, makeReportButton());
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
        find.addEventListener("click", () => findAgain());
        const sep2 = document.createElement("span");
        sep2.className = "sep";
        sep2.textContent = "·";
        row.append(label, sep1, find, sep2, makeReportButton());
      }
    } else {
      row.textContent = notice.text || "";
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
  if (videoMode) video?.onSearching();
  else video?.stop();
  if (voiceMode) voiceCall?.onSearching();
  else voiceCall?.stop();
  clearCrypto();
  reportedThisPair = false;
  reportBtn.disabled = true;
  paired = false;
  searching = true;
  peerCountry = "XX";
  revealed = false;
  matchCounted = false;
  receivedAny = false;
  distanceKm = 0;
  pairId = "";
  messages = [];
  clearReply();
  partnerTyping = false;
  ratedThisPair = false;
  notice = { kind: "searching" };
  armQuiet();
  setComposerEnabled(false);
  input.value = "";
  autoGrow();
  updateHeader();
  renderMessages();
}

function findAgain(): void {
  if (voiceMode) startFind(false, true);
  else startFind();
}

function startFind(asVideo = false, asVoice = false): void {
  videoMode = asVideo;
  voiceMode = asVoice;
  landing.hidden = true;
  document.body.classList.add("in-chat");
  chatView.hidden = false;
  inChat = true;
  startSearchState();
  if (wsOpen) {
    wsSend(findFrame());
  } else {
    pendingFind = true;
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
  peerCountry = "XX";
  distanceKm = 0;
  clearCrypto();
  setComposerEnabled(false);
  clearReply();
  ratedThisPair = false;
  voice?.reset();
  if (videoMode) video?.onPartnerLeft();
  if (voiceMode) voiceCall?.onPartnerLeft();
  reportBtn.disabled = reportedThisPair;
  notice = videoMode || voiceMode ? null : { kind: "partner_left", messages: messagesCount };
  updateHeader();
  renderMessages();
}

async function startMatch(msg: any): Promise<void> {
  invite?.onMatched?.();
  if (!inChat) {
    landing.hidden = true;
    document.body.classList.add("in-chat");
    chatView.hidden = false;
    inChat = true;
  }
  finishMatch();
  voice?.reset();
  const nextVideo = msg?.mode === "video";
  const nextVoice = msg?.mode === "voice";
  if (videoMode && !nextVideo) video?.stop();
  if (voiceMode && !nextVoice) voiceCall?.stop();
  videoMode = nextVideo;
  voiceMode = nextVoice;
  clearCrypto();
  reportedThisPair = false;
  reportBtn.disabled = false;
  messages = [];
  clearReply();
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
    if (videoMode) video?.onSecure();
    if (voiceMode) voiceCall?.onSecure();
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
    if (decoded.react) {
      const target = msgById(decoded.react.id);
      if (target) {
        target.reaction = decoded.react.emoji || undefined;
        renderMessages();
      }
      return;
    }
    if (!decoded.text && !decoded.sticker) return;
    messages.push({
      me: false,
      id: decoded.id || newId(),
      text: decoded.text,
      sticker: decoded.sticker,
      ts: Date.now(),
      reply: decoded.reply ? { text: decoded.reply.text, self: decoded.reply.self } : undefined,
    });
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
    case "rtc_start":
    case "rtc_chunk":
    case "rtc_end":
      if (voiceMode) voiceCall?.handleFrame(msg);
      else video?.handleFrame(msg);
      break;
    case "stk_start":
    case "stk_chunk":
    case "stk_end":
      customStickers?.handleFrame(msg);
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
    case "invite_created":
    case "invite_lobby":
    case "invite_queue":
    case "invite_waiting":
    case "invite_closed":
      invite?.handleFrame(msg);
      break;
    case "error":
      if (msg.message) showToast(String(msg.message), 3000);
      invite?.onError?.(String(msg.message || ""));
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
  paintVibes(Array.isArray(tData.top_countries) ? tData.top_countries : []);
}

function findFrame(): any {
  if (voiceMode) return { type: "find_voice" };
  const p = (window as any).KahalPrefs?.get?.() || {};
  return { type: videoMode ? "find_video" : "find", tag: p.tag || "", lang: p.lang || "" };
}
function wsSend(obj: unknown): boolean {
  if (!ws || ws.readyState !== WebSocket.OPEN) return false;
  ws.send(JSON.stringify(obj));
  return true;
}

function leaveToLanding(): void {
  if (wsSend({ type: "cancel" })) {
    window.setTimeout(() => window.location.assign("/"), 80);
  } else {
    window.location.assign("/");
  }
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
      wsSend(findFrame());
    }
  };
  ws.onmessage = (ev) => {
    try { handleFrame(JSON.parse(String(ev.data))); } catch { /* ignore malformed */ }
  };
  ws.onclose = () => {
    wsOpen = false;
    if (ended) return;
    if (videoMode) {
      video?.stop();
      videoMode = false;
    }
    if (voiceMode) {
      voiceCall?.stop();
      voiceMode = false;
    }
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

async function ensureWS(): Promise<boolean> {
  if (wsOpen) return true;
  const token = await getTurnstileToken();
  if (token === null) {
    showToast(t("toast.verify_failed"), 3000);
    return false;
  }
  const turn = document.getElementById("turnstile");
  if (turn) turn.hidden = true;
  await connectWS(token);
  for (let i = 0; i < 120; i++) {
    if (wsOpen) return true;
    await new Promise((r) => window.setTimeout(r, 100));
  }
  return false;
}

async function prepareInvite(mode: string): Promise<boolean> {
  if (mode === "video") return video ? await video.prepare() : false;
  if (mode === "voice") return voiceCall ? await voiceCall.prepare() : false;
  return true;
}

async function sendMessage(): Promise<void> {
  const text = input.value.trim();
  const key = sessionKey;
  if (!text || !paired || !key || !wsOpen) return;
  if (new TextEncoder().encode(text).length > 700) {
    showToast(t("toast.message_too_long"), 2500);
    return;
  }
  const reply = replyTo;
  const id = newId();
  input.value = "";
  autoGrow();
  stopTyping();
  voice?.syncComposer();
  try {
    sendCounter += 1;
    const frame = await encryptMessage(key, text, sendCounter, { id, reply: reply || undefined });
    if (key !== sessionKey || !paired) return;
    if (!wsSend({ type: "msg", iv: frame.iv, data: frame.data })) return;
    messages.push({
      me: true,
      id,
      text,
      ts: Date.now(),
      reply: reply ? { text: reply.text, self: reply.self } : undefined,
    });
    replyTo = null;
    renderReplyBar();
    voice?.onTextSent();
    if (messages.length > 250) messages = messages.slice(-250);
    renderMessages();
    voice?.syncComposer();
  } catch {
    showToast(t("toast.encrypt_failed"));
  }
}

async function sendSticker(id: string): Promise<void> {
  const key = sessionKey;
  if (!id || !paired || !key || !wsOpen) return;
  const msgId = newId();
  try {
    sendCounter += 1;
    const frame = await encryptMessage(key, "", sendCounter, { id: msgId, sticker: id });
    if (key !== sessionKey || !paired) return;
    if (!wsSend({ type: "msg", iv: frame.iv, data: frame.data })) return;
    messages.push({
      me: true,
      id: msgId,
      text: "",
      sticker: id,
      ts: Date.now(),
    });
    replyTo = null;
    renderReplyBar();
    voice?.onTextSent();
    if (messages.length > 250) messages = messages.slice(-250);
    renderMessages();
    voice?.syncComposer();
  } catch {
    showToast(t("toast.encrypt_failed"));
  }
}

async function sendReaction(target: ChatMsg, emoji: string): Promise<void> {
  const key = sessionKey;
  if (!target.id || !paired || !key || !wsOpen) return;
  const next = target.reaction === emoji ? "" : emoji;
  try {
    sendCounter += 1;
    const frame = await encryptMessage(key, "", sendCounter, { react: { id: target.id, emoji: next } });
    if (key !== sessionKey || !paired) return;
    if (!wsSend({ type: "msg", iv: frame.iv, data: frame.data })) return;
    target.reaction = next || undefined;
    renderMessages();
  } catch {
    showToast(t("toast.encrypt_failed"));
  }
}

function setReply(m: ChatMsg): void {
  if (!m.id || !m.text) return;
  replyTo = { id: m.id, text: m.text.slice(0, 140), self: m.me };
  renderReplyBar();
  renderMessages();
  input.focus();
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

function resetSkip(): void {
  confirmSkipUntil = 0;
  skipBtn.textContent = t("chat.skip");
  skipBtn.classList.remove("sure");
}
function doNext(): void {
  if (paired && skipRemainingMs() > 0) return;
  resetSkip();
  if (paired) {
    finishMatch();
    wsSend({ type: "skip" });
    startSearchState();
  } else {
    startFind(videoMode, voiceMode);
  }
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

function loadSharePassport(): Promise<void> {
  return new Promise((resolve, reject) => {
    const existing = (window as any).KahalSharePassport;
    if (existing) { resolve(); return; }
    const s = document.createElement("script");
    s.src = "/static/sharepassport.js?v=0.4.61";
    s.onload = () => resolve();
    s.onerror = () => reject(new Error("share script"));
    document.head.appendChild(s);
  });
}

async function sharePassport(): Promise<void> {
  try {
    await loadSharePassport();
    await (window as any).KahalSharePassport(passport, t, showToast);
  } catch {
    showToast(t("toast.share_card_failed"));
  }
}

async function shareSite(): Promise<void> {
  const url = "https://kahal.space/?src=share";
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
  vibesOpen.addEventListener("click", openVibes);
  landingPassport.addEventListener("click", openPassport);
  reportBtn.addEventListener("click", reportAndNext);
  sealBtn.addEventListener("click", () => { if (seal) showToast(t("chat.seal_title") + " · " + seal); });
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
  (window as any).KahalChatUI = {
    get: (id: string) => { const m = msgById(id); return m ? { id: m.id, text: m.text, me: m.me } : null; },
    reply: (id: string) => { const m = msgById(id); if (m) setReply(m); },
    react: (id: string, emoji: string) => { const m = msgById(id); if (m) void sendReaction(m, emoji); },
    sendSticker: (id: string) => { void sendSticker(id); },
  };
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
      messages.push({ ...m, id: newId() });
      if (messages.length > 250) messages = messages.slice(-250);
    },
    state: () => ({ paired, sessionKey, pairId, ended }),
  }) || null;
  customStickers = (window as any).KahalStickers?.initStickers({
    t,
    toast: showToast,
    wsSend,
    state: () => ({ paired, sessionKey, pairId }),
    addSticker: (url: string, mine: boolean) => {
      messages.push({ me: mine, id: newId(), text: "", customSticker: url, ts: Date.now() });
      if (mine) {
        replyTo = null;
        renderReplyBar();
        voice?.onTextSent();
      } else {
        receivedAny = true;
        updateSkipCooldown();
        voice?.onTextReceived();
      }
      if (messages.length > 250) messages = messages.slice(-250);
      renderMessages();
      voice?.syncComposer();
    },
  }) || null;
  voiceCall = (window as any).KahalVoiceCall?.initVoiceCall({
    t,
    toast: showToast,
    wsSend,
    startVoice: () => { void beginChat(false, true); },
    next: () => doNext(),
    leave: () => leaveToLanding(),
    state: () => ({ paired, sessionKey, pairId, ended, myPub, peerPub }),
  }) || null;
  video = (window as any).KahalVideo?.initVideo({
    t,
    toast: showToast,
    wsSend,
    startVideo: () => { void beginChat(true); },
    next: () => doNext(),
    leave: () => leaveToLanding(),
    state: () => ({ paired, sessionKey, pairId, ended, myPub, peerPub }),
  }) || null;
  invite = (window as any).KahalInvite?.initInvite({
    t,
    tReplace,
    toast: showToast,
    wsSend,
    ensureWS,
    prepare: prepareInvite,
    goHome: () => leaveToLanding(),
  }) || null;
  applyI18n();
  window.addEventListener("resize", () => updatePassportUI(), { passive: true });
  autoGrow();
  (window as any).KahalWorldMap?.initWorldMap($<SVGSVGElement>("worldmap"));
  initDialogs();
  initLanguageMenu();
  initIOSViewport();

  let startingChat = false;
  async function beginChat(asVideo = false, asVoice = false): Promise<void> {
    if (startingChat || inChat) return;
    startingChat = true;
    const startBtn = $<HTMLButtonElement>("start");
    startBtn.disabled = true;
    landingNote("");
    startFind(asVideo, asVoice);
    try {
      const token = await getTurnstileToken();
      if (token === null) {
        inChat = false;
        searching = false;
        pendingFind = false;
        video?.stop();
        videoMode = false;
        voiceCall?.stop();
        voiceMode = false;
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
    autoGrow();
    voice?.syncComposer();
    noteTyping();
  });
  replyCancel.addEventListener("click", () => {
    replyTo = null;
    renderReplyBar();
    input.focus();
  });
  skipBtn.addEventListener("click", askSkip);
  window.addEventListener("keydown", (ev) => {
    if (ev.key !== "Escape") return;
    if (document.querySelector("dialog[open]")) return;
    const inviteRoot = document.getElementById("invite-root");
    if (inviteRoot && !inviteRoot.hidden) return;
    if (inChat && !ended) { ev.preventDefault(); doNext(); }
  });

  fetch("/config")
    .then((r) => r.json())
    .then((c: Config) => {
      cfg = c || {};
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

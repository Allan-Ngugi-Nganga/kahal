import { encryptVoiceBytes, decryptVoiceBytes, toB64, fromB64 } from "../crypto";

type StickerHost = {
  t(key: string): string;
  toast(text: string, ms?: number): void;
  wsSend(obj: unknown): boolean;
  state(): { paired: boolean; sessionKey: CryptoKey | null; pairId: string };
  addSticker(url: string, mine: boolean): void;
};
type Rec = { id: string; dataUrl: string; ts: number };
type Pending = {
  chunks: number;
  iv: Uint8Array;
  mime: string;
  parts: (Uint8Array | null)[];
  got: number;
  bytes: number;
  timer: number;
};
const DB = "kahal-stickers";
const STORE = "stickers";
const CHUNK = 4096;
const MAX_BYTES = 64 << 10;
const MAX_CHUNKS = 16;
let host: StickerHost;
const pending = new Map<string, Pending>();

function hex16(): string {
  const b = crypto.getRandomValues(new Uint8Array(8));
  return Array.from(b).map((x) => x.toString(16).padStart(2, "0")).join("");
}
function req<T>(r: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    r.onsuccess = () => resolve(r.result);
    r.onerror = () => reject(r.error);
  });
}
function openDB(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const r = indexedDB.open(DB, 1);
    r.onupgradeneeded = () => {
      const db = r.result;
      if (!db.objectStoreNames.contains(STORE)) db.createObjectStore(STORE, { keyPath: "id" });
    };
    r.onsuccess = () => resolve(r.result);
    r.onerror = () => reject(r.error);
  });
}
async function allStickers(): Promise<Rec[]> {
  const db = await openDB();
  try {
    const tx = db.transaction(STORE, "readonly");
    const out = await req<Rec[]>(tx.objectStore(STORE).getAll());
    return out.sort((a, b) => b.ts - a.ts);
  } finally {
    db.close();
  }
}
async function putSticker(rec: Rec): Promise<void> {
  const db = await openDB();
  try {
    const tx = db.transaction(STORE, "readwrite");
    await req(tx.objectStore(STORE).put(rec));
  } finally {
    db.close();
  }
}
async function delSticker(id: string): Promise<void> {
  const db = await openDB();
  try {
    const tx = db.transaction(STORE, "readwrite");
    await req(tx.objectStore(STORE).delete(id));
  } finally {
    db.close();
  }
}
async function getSticker(id: string): Promise<Rec | null> {
  const db = await openDB();
  try {
    const tx = db.transaction(STORE, "readonly");
    const r = await req<Rec | undefined>(tx.objectStore(STORE).get(id));
    return r || null;
  } finally {
    db.close();
  }
}

function roundRect(ctx: CanvasRenderingContext2D, x: number, y: number, w: number, h: number, r: number): void {
  ctx.beginPath();
  ctx.moveTo(x + r, y);
  ctx.arcTo(x + w, y, x + w, y + h, r);
  ctx.arcTo(x + w, y + h, x, y + h, r);
  ctx.arcTo(x, y + h, x, y, r);
  ctx.arcTo(x, y, x + w, y, r);
  ctx.closePath();
}

async function processImage(file: File): Promise<Rec> {
  if (!/^image\/(png|jpeg|webp)$/i.test(file.type)) throw new Error("type");
  if (file.size > 12 << 20) throw new Error("large");
  const url = URL.createObjectURL(file);
  try {
    const img = new Image();
    await new Promise<void>((resolve, reject) => {
      img.onload = () => resolve();
      img.onerror = () => reject(new Error("image"));
      img.src = url;
    });
    const probe = document.createElement("canvas");
    probe.width = probe.height = 24;
    const pctx = probe.getContext("2d");
    let transparent = false;
    if (pctx) {
      pctx.drawImage(img, 0, 0, 24, 24);
      const d = pctx.getImageData(0, 0, 24, 24).data;
      for (const [x, y] of [[0, 0], [23, 0], [0, 23], [23, 23]]) {
        if (d[(y * 24 + x) * 4 + 3] < 180) { transparent = true; break; }
      }
    }
    const c = document.createElement("canvas");
    c.width = c.height = 256;
    const ctx = c.getContext("2d");
    if (!ctx) throw new Error("canvas");
    if (transparent) {
      const s = Math.min(240 / img.width, 240 / img.height);
      const w = img.width * s;
      const h = img.height * s;
      ctx.drawImage(img, (256 - w) / 2, (256 - h) / 2, w, h);
    } else {
      const size = Math.min(img.width, img.height);
      const sx = (img.width - size) / 2;
      const sy = (img.height - size) / 2;
      ctx.fillStyle = "#ffffff";
      roundRect(ctx, 0, 0, 256, 256, 48);
      ctx.fill();
      ctx.save();
      roundRect(ctx, 12, 12, 232, 232, 38);
      ctx.clip();
      ctx.drawImage(img, sx, sy, size, size, 12, 12, 232, 232);
      ctx.restore();
    }
    let dataUrl = c.toDataURL("image/webp", 0.82);
    for (const q of [0.7, 0.6, 0.5]) {
      if (dataUrl.length <= 56000) break;
      dataUrl = c.toDataURL("image/webp", q);
    }
    if (dataUrl.length > 76000) throw new Error("big");
    return { id: hex16(), dataUrl, ts: Date.now() };
  } finally {
    URL.revokeObjectURL(url);
  }
}

async function sendSticker(id: string): Promise<void> {
  try {
    const rec = await getSticker(id);
    if (!rec) {
      host.toast(host.t("sticker.failed"));
      return;
    }
    const st = host.state();
    if (!st.paired || !st.sessionKey || !st.pairId) {
      host.toast(host.t("sticker.failed"));
      return;
    }
    const bytes = fromB64(rec.dataUrl.slice(rec.dataUrl.indexOf(",") + 1));
    const sid = hex16();
    const iv = crypto.getRandomValues(new Uint8Array(12));
    const aad = new TextEncoder().encode(st.pairId + sid);
    const ct = await encryptVoiceBytes(st.sessionKey, bytes, iv, aad);
    const chunks = Math.ceil(ct.length / CHUNK);
    if (chunks < 1 || chunks > MAX_CHUNKS) throw new Error("size");
    if (!host.wsSend({ type: "stk_start", id: sid, mime: "image/webp", chunks, iv: toB64(iv) })) throw new Error("ws");
    for (let i = 0; i < chunks; i++) {
      const part = ct.slice(i * CHUNK, (i + 1) * CHUNK);
      if (!host.wsSend({ type: "stk_chunk", id: sid, seq: i, data: toB64(part) })) throw new Error("ws");
    }
    if (!host.wsSend({ type: "stk_end", id: sid })) throw new Error("ws");
    host.addSticker(rec.dataUrl, true);
  } catch {
    host.toast(host.t("sticker.failed"));
  }
}

function mountTray(el: HTMLElement, onSent?: () => void): void {
  el.textContent = "";
  const head = document.createElement("div");
  head.className = "sticker-mine-head";
  const title = document.createElement("div");
  title.className = "sticker-mine-title";
  title.textContent = host.t("sticker.mine");
  const importBtn = document.createElement("button");
  importBtn.type = "button";
  importBtn.className = "sticker-import";
  importBtn.textContent = "＋ " + host.t("sticker.import");
  const input = document.createElement("input");
  input.type = "file";
  input.accept = "image/png,image/jpeg,image/webp";
  input.hidden = true;
  head.append(title, importBtn, input);
  const grid = document.createElement("div");
  grid.className = "sticker-mine-grid";
  const hint = document.createElement("div");
  hint.className = "sticker-hint";
  hint.textContent = host.t("sticker.hint");
  el.append(head, grid, hint);

  const addTile = (): HTMLButtonElement => {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "sticker-add";
    b.innerHTML = "<b>＋</b><span></span>";
    (b.lastElementChild as HTMLElement).textContent = host.t("sticker.import");
    b.addEventListener("click", (ev) => {
      ev.stopPropagation();
      input.click();
    });
    return b;
  };
  const refresh = async (): Promise<void> => {
    let recs: Rec[] = [];
    try { recs = await allStickers(); } catch { recs = []; }
    grid.textContent = "";
    grid.appendChild(addTile());
    if (!recs.length) {
      hint.hidden = false;
      return;
    }
    hint.hidden = true;
    for (const rec of recs) {
      const tile = document.createElement("div");
      tile.className = "sticker-tile";
      const b = document.createElement("button");
      b.type = "button";
      b.className = "sticker-pick";
      b.title = host.t("sticker.send");
      b.setAttribute("aria-label", host.t("sticker.send"));
      const img = document.createElement("img");
      img.src = rec.dataUrl;
      img.alt = "";
      img.draggable = false;
      b.appendChild(img);
      b.addEventListener("click", (ev) => {
        ev.stopPropagation();
        void sendSticker(rec.id);
        onSent?.();
      });
      const del = document.createElement("button");
      del.type = "button";
      del.className = "sticker-del";
      del.textContent = "×";
      del.title = host.t("sticker.remove");
      del.setAttribute("aria-label", host.t("sticker.remove"));
      del.addEventListener("click", (ev) => {
        ev.stopPropagation();
        void delSticker(rec.id).then(refresh).catch(() => {});
      });
      tile.append(b, del);
      grid.appendChild(tile);
    }
  };
  input.addEventListener("change", () => {
    const file = input.files?.[0];
    input.value = "";
    if (!file) return;
    void processImage(file)
      .then(async (rec) => {
        await putSticker(rec);
        host.toast(host.t("sticker.saved"));
        await refresh();
      })
      .catch(() => host.toast(host.t("sticker.failed")));
  });
  void refresh();
}

function handleFrame(msg: any): void {
  const type = msg?.type;
  if (type === "stk_start") {
    const id = typeof msg.id === "string" ? msg.id : "";
    const chunks = Number(msg.chunks);
    const mime = typeof msg.mime === "string" ? msg.mime : "";
    if (!/^[0-9a-fA-F]{16}$/.test(id) || !Number.isInteger(chunks) || chunks < 1 || chunks > MAX_CHUNKS || !["image/webp", "image/png", "image/jpeg"].includes(mime) || pending.has(id)) return;
    let iv: Uint8Array;
    try { iv = fromB64(String(msg.iv || "")); } catch { return; }
    if (iv.length !== 12) return;
    const timer = window.setTimeout(() => pending.delete(id), 12000);
    pending.set(id, { chunks, iv, mime, parts: new Array(chunks).fill(null), got: 0, bytes: 0, timer });
  } else if (type === "stk_chunk") {
    const t = pending.get(typeof msg.id === "string" ? msg.id : "");
    const seq = Number(msg.seq);
    if (!t || !Number.isInteger(seq) || seq < 0 || seq >= t.chunks || t.parts[seq]) return;
    let data: Uint8Array;
    try { data = fromB64(typeof msg.data === "string" ? msg.data : ""); } catch { return; }
    if (!data.length || t.bytes + data.length > MAX_BYTES) return;
    t.bytes += data.length;
    t.parts[seq] = data;
    t.got++;
  } else if (type === "stk_end") {
    const id = typeof msg.id === "string" ? msg.id : "";
    const t = pending.get(id);
    if (!t || t.got !== t.chunks) return;
    window.clearTimeout(t.timer);
    pending.delete(id);
    const st = host.state();
    const key = st.sessionKey;
    const pairId = st.pairId;
    if (!key || !pairId || !st.paired) return;
    const total = t.parts.reduce((n, p) => n + (p ? p.length : 0), 0);
    const merged = new Uint8Array(total);
    let off = 0;
    for (const part of t.parts) {
      if (!part) return;
      merged.set(part, off);
      off += part.length;
    }
    const aad = new TextEncoder().encode(pairId + id);
    void decryptVoiceBytes(key, t.iv, merged, aad)
      .then((plain) => {
        const now = host.state();
        if (!now.paired || now.pairId !== pairId) return;
        const blob = new Blob([plain], { type: t.mime });
        host.addSticker(URL.createObjectURL(blob), false);
      })
      .catch(() => host.toast(host.t("sticker.failed")));
  }
}

const api = { send: sendSticker, mountTray, handleFrame };
export function initStickers(h: StickerHost) {
  host = h;
  return api;
}
(window as any).KahalStickers = { initStickers, ...api };

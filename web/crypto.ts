// Client-side E2EE primitives. Plaintext never leaves this module's caller;
// only public keys, IVs and AES-GCM ciphertext are handed to the relay.
export type KeyPair = CryptoKeyPair;

const enc = new TextEncoder();
const dec = new TextDecoder();
const HKDF_INFO = enc.encode("kahal-v1");

export function toB64(bytes: Uint8Array): string {
  let s = "";
  for (let i = 0; i < bytes.length; i++) s += String.fromCharCode(bytes[i]);
  return btoa(s);
}

export function fromB64(s: string): Uint8Array {
  const raw = atob(s);
  const out = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  return out;
}

export async function generateKeyPair(): Promise<KeyPair> {
  return crypto.subtle.generateKey(
    { name: "ECDH", namedCurve: "P-256" },
    false,
    ["deriveKey", "deriveBits"],
  ) as Promise<KeyPair>;
}

export async function exportPublicKey(pub: CryptoKey): Promise<string> {
  const raw = await crypto.subtle.exportKey("raw", pub);
  return toB64(new Uint8Array(raw));
}

export async function importPublicKey(rawB64: string): Promise<CryptoKey> {
  return crypto.subtle.importKey(
    "raw",
    fromB64(rawB64),
    { name: "ECDH", namedCurve: "P-256" },
    false,
    [],
  );
}

export async function deriveSessionKey(
  privateKey: CryptoKey,
  peerPublicB64: string,
  pairId: string,
): Promise<CryptoKey> {
  const peer = await importPublicKey(peerPublicB64);
  const shared = await crypto.subtle.deriveBits(
    { name: "ECDH", public: peer },
    privateKey,
    256,
  );
  const hkdfKey = await crypto.subtle.importKey(
    "raw",
    shared,
    "HKDF",
    false,
    ["deriveKey"],
  );
  return crypto.subtle.deriveKey(
    {
      name: "HKDF",
      hash: "SHA-256",
      salt: enc.encode(pairId),
      info: HKDF_INFO,
    },
    hkdfKey,
    { name: "AES-GCM", length: 256 },
    false,
    ["encrypt", "decrypt"],
  );
}

// SHA-256(sorted pubs) first 8 bytes -> 16 uppercase hex, grouped 4-4-4-4.
export async function verificationSeal(pubA: string, pubB: string): Promise<string> {
  const ordered = [pubA, pubB].sort();
  const digest = await crypto.subtle.digest(
    "SHA-256",
    enc.encode(ordered[0] + "|" + ordered[1]),
  );
  const hex = Array.from(new Uint8Array(digest))
    .slice(0, 8)
    .map((b) => b.toString(16).padStart(2, "0"))
    .join("")
    .toUpperCase();
  return `${hex.slice(0, 4)}-${hex.slice(4, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}`;
}

export type ReplyRef = { id: string; text: string; self: boolean };
export type ReactRef = { id: string; emoji: string };
export type MsgMeta = { id?: string; reply?: ReplyRef; react?: ReactRef; sticker?: string };
export type Decrypted = {
  counter: number;
  text: string;
  id?: string;
  reply?: ReplyRef;
  react?: ReactRef;
  sticker?: string;
};

export async function encryptMessage(
  key: CryptoKey,
  plaintext: string,
  counter: number,
  meta: MsgMeta = {},
): Promise<{ iv: string; data: string }> {
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const body: Record<string, unknown> = { n: counter, t: plaintext };
  if (meta.id) body.id = meta.id;
  if (meta.reply) body.r = { id: meta.reply.id, t: meta.reply.text, s: meta.reply.self };
  if (meta.react) body.x = { id: meta.react.id, e: meta.react.emoji };
  if (meta.sticker) body.k = meta.sticker;
  const payload = enc.encode(JSON.stringify(body));
  const ct = await crypto.subtle.encrypt(
    { name: "AES-GCM", iv },
    key,
    payload,
  );
  return { iv: toB64(iv), data: toB64(new Uint8Array(ct)) };
}

export async function encryptVoiceBytes(
  key: CryptoKey,
  data: Uint8Array,
  iv: Uint8Array,
  aad: Uint8Array,
): Promise<Uint8Array> {
  const ct = await crypto.subtle.encrypt(
    { name: "AES-GCM", iv, additionalData: aad },
    key,
    data,
  );
  return new Uint8Array(ct);
}

export async function decryptVoiceBytes(
  key: CryptoKey,
  iv: Uint8Array,
  data: Uint8Array,
  aad: Uint8Array,
): Promise<Uint8Array> {
  const pt = await crypto.subtle.decrypt(
    { name: "AES-GCM", iv, additionalData: aad },
    key,
    data,
  );
  return new Uint8Array(pt);
}

export async function decryptMessage(
  key: CryptoKey,
  ivB64: string,
  dataB64: string,
): Promise<Decrypted> {
  const plain = await crypto.subtle.decrypt(
    { name: "AES-GCM", iv: fromB64(ivB64) },
    key,
    fromB64(dataB64),
  );
  const parsed = JSON.parse(dec.decode(plain));
  if (!parsed || typeof parsed.n !== "number" || !Number.isInteger(parsed.n) || parsed.n < 1 || typeof parsed.t !== "string") {
    throw new Error("invalid payload");
  }
  const out: Decrypted = { counter: parsed.n, text: parsed.t };
  if (parsed.t === "" && !parsed.x && !parsed.k) throw new Error("invalid payload");
  if (parsed.k !== undefined) {
    if (typeof parsed.k !== "string" || !/^[0-9a-f]{4,8}$/.test(parsed.k)) throw new Error("invalid payload");
    out.sticker = parsed.k;
  }
  if (parsed.id !== undefined) {
    if (typeof parsed.id !== "string" || !parsed.id) throw new Error("invalid payload");
    out.id = parsed.id;
  }
  if (parsed.r !== undefined) {
    if (!parsed.r || typeof parsed.r.id !== "string" || typeof parsed.r.t !== "string" || typeof parsed.r.s !== "boolean") {
      throw new Error("invalid payload");
    }
    out.reply = { id: parsed.r.id, text: parsed.r.t.slice(0, 140), self: parsed.r.s };
  }
  if (parsed.x !== undefined) {
    if (!parsed.x || typeof parsed.x.id !== "string" || typeof parsed.x.e !== "string") {
      throw new Error("invalid payload");
    }
    out.react = { id: parsed.x.id, emoji: parsed.x.e.slice(0, 16) };
  }
  return out;
}

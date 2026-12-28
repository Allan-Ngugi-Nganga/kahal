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

export async function encryptMessage(
  key: CryptoKey,
  plaintext: string,
  counter: number,
): Promise<{ iv: string; data: string }> {
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const payload = enc.encode(JSON.stringify({ n: counter, t: plaintext }));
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
): Promise<{ counter: number; text: string }> {
  const plain = await crypto.subtle.decrypt(
    { name: "AES-GCM", iv: fromB64(ivB64) },
    key,
    fromB64(dataB64),
  );
  const parsed = JSON.parse(dec.decode(plain));
  if (!parsed || typeof parsed.n !== "number" || !Number.isInteger(parsed.n) || parsed.n < 1 || typeof parsed.t !== "string") {
    throw new Error("invalid payload");
  }
  return { counter: parsed.n, text: parsed.t };
}

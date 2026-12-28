// Client-side E2EE primitives. Plaintext never leaves this module's caller;
// only public keys, IVs and AES-GCM ciphertext are handed to the relay.
export type KeyPair = CryptoKeyPair;

const enc = new TextEncoder();
const dec = new TextDecoder();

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
    true,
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
): Promise<CryptoKey> {
  const peer = await importPublicKey(peerPublicB64);
  return crypto.subtle.deriveKey(
    { name: "ECDH", public: peer },
    privateKey,
    { name: "AES-GCM", length: 256 },
    false,
    ["encrypt", "decrypt"],
  );
}

// SHA-256(sorted(pubA, pubB))[:4] -> four uppercase hex characters.
export async function verificationSeal(pubA: string, pubB: string): Promise<string> {
  const ordered = [pubA, pubB].sort();
  const digest = await crypto.subtle.digest(
    "SHA-256",
    enc.encode(ordered[0] + "|" + ordered[1]),
  );
  return Array.from(new Uint8Array(digest))
    .slice(0, 2)
    .map((b) => b.toString(16).padStart(2, "0"))
    .join("")
    .toUpperCase();
}

export async function encryptMessage(
  key: CryptoKey,
  plaintext: string,
): Promise<{ iv: string; data: string }> {
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const ct = await crypto.subtle.encrypt(
    { name: "AES-GCM", iv },
    key,
    enc.encode(plaintext),
  );
  return { iv: toB64(iv), data: toB64(new Uint8Array(ct)) };
}

export async function decryptMessage(
  key: CryptoKey,
  ivB64: string,
  dataB64: string,
): Promise<string> {
  const plain = await crypto.subtle.decrypt(
    { name: "AES-GCM", iv: fromB64(ivB64) },
    key,
    fromB64(dataB64),
  );
  return dec.decode(plain);
}

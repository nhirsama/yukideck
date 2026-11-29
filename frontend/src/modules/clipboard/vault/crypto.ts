import type { VaultEnvelope } from '../api.gen';

const enc = new TextEncoder();
export const VAULT_FORMAT = 1;
const recoveryFormat = 'yukideck/clipboard-vault/recovery/v1';

function encode(bytes: Uint8Array): string {
  let str = '';
  for (let i = 0; i < bytes.length; i += 8192) str += String.fromCharCode(...bytes.subarray(i, i + 8192));
  return btoa(str);
}
function decode(str: string) { return Uint8Array.from(atob(str), c => c.charCodeAt(0)); }
function aad(purpose: string, box: string, id = '') {
  return enc.encode(JSON.stringify(['yukideck/clipboard-vault', VAULT_FORMAT, purpose, box, id]));
}
async function seal(key: CryptoKey, data: BufferSource, additionalData: Uint8Array<ArrayBuffer>) {
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const ciphertext = await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData }, key, data);
  const bytes = new Uint8Array(12 + ciphertext.byteLength);
  bytes.set(iv); bytes.set(new Uint8Array(ciphertext), 12);
  return encode(bytes);
}
async function open(key: CryptoKey, sealed: string, additionalData: Uint8Array<ArrayBuffer>) {
  const bytes = decode(sealed);
  return crypto.subtle.decrypt({ name: 'AES-GCM', iv: bytes.subarray(0, 12), additionalData }, key, bytes.subarray(12));
}
const importAES = (raw: BufferSource) => crypto.subtle.importKey('raw', raw, 'AES-GCM', false, ['encrypt', 'decrypt']);
const digest = async (raw: BufferSource) => encode(new Uint8Array(await crypto.subtle.digest('SHA-256', raw)));

// Keep derivation injectable for protocol tests; a fresh worker per unlock is terminated on completion.
export async function deriveKey(password: string, salt: Uint8Array<ArrayBuffer>): Promise<CryptoKey> {
  const worker = new Worker(new URL('./kdf.worker.ts', import.meta.url), { type: 'module' });
  try {
    const bytes = await new Promise<Uint8Array<ArrayBuffer>>((resolve, reject) => {
      const fail = () => reject(new Error('无法运行 Argon2id，请确认浏览器支持 WebAssembly 且有足够内存'));
      worker.onmessage = e => e.data instanceof Uint8Array ? resolve(new Uint8Array(e.data)) : fail();
      worker.onerror = fail;
      worker.onmessageerror = fail;
      worker.postMessage({ password, salt });
    });
    try { return await importAES(bytes); } finally { bytes.fill(0); }
  } finally { worker.terminate(); }
}

export async function wrapBox(raw: Uint8Array<ArrayBuffer>, box: string, password: string, revision: number, derive = deriveKey): Promise<VaultEnvelope> {
  const salt = crypto.getRandomValues(new Uint8Array(16));
  const kek = await derive(password, salt);
  return { vault_id: box, format: VAULT_FORMAT, salt: encode(salt), wrapped_key: await seal(kek, raw, aad('key', box)),
    key_digest: await digest(raw), revision };
}
export async function unwrapBox(box: VaultEnvelope, password: string, derive = deriveKey) {
  if (box.format !== VAULT_FORMAT) throw new Error('不支持的末影箱格式');
  const kek = await derive(password, decode(box.salt));
  try {
    const raw = new Uint8Array(await open(kek, box.wrapped_key, aad('key', box.vault_id)));
    if (raw.length !== 32 || await digest(raw) !== box.key_digest) { raw.fill(0); throw new Error(); }
    return raw;
  } catch { throw new Error('主密码不正确，或箱钥匙数据损坏'); }
}
export function recoveryFile(id: string, raw: Uint8Array<ArrayBuffer>) {
  return JSON.stringify({ format: recoveryFormat, vault_id: id, key: encode(raw) }, null, 2);
}
export async function readRecovery(json: string, box: VaultEnvelope) {
  try {
    const p = JSON.parse(json);
    if (box.format !== VAULT_FORMAT || p.format !== recoveryFormat || p.vault_id !== box.vault_id) throw new Error();
    const raw = decode(p.key);
    if (raw.length !== 32 || await digest(raw) !== box.key_digest) { raw.fill(0); throw new Error(); }
    return raw;
  } catch { throw new Error('恢复包损坏或不属于这个末影箱'); }
}
export const sessionKey = importAES;
export const encryptText = (key: CryptoKey, box: string, id: string, text: string) =>
  seal(key, enc.encode(text), aad('item', box, id));
export async function decryptText(key: CryptoKey, box: string, id: string, sealed: string) {
  return new TextDecoder('utf-8', { fatal: true }).decode(await open(key, sealed, aad('item', box, id)));
}

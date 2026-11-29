import test from 'node:test';
import assert from 'node:assert/strict';
import { argon2id } from 'hash-wasm';
import { wrapBox, unwrapBox, encryptText, decryptText, readRecovery, recoveryFile, sessionKey } from '../src/modules/clipboard/vault/crypto.ts';

const derive = async (password, salt) => {
  const raw = await argon2id({ password, salt, iterations: 3, parallelism: 4,
    memorySize: 65536, hashLength: 32, outputType: 'binary' });
  return sessionKey(raw);
};

test('v1: password change, offline recovery and original ciphertext are independent', async () => {
  const id = crypto.randomUUID(), item = crypto.randomUUID();
  const raw = crypto.getRandomValues(new Uint8Array(32));
  const box = await wrapBox(raw, id, 'first test passphrase', 0, derive);
  const file = recoveryFile(id, raw);
  const data = await encryptText(await sessionKey(raw), id, item, '跨设备🔐');
  assert.deepEqual(await unwrapBox(box, 'first test passphrase', derive), raw);
  await assert.rejects(unwrapBox(box, 'incorrect password', derive));
  await assert.rejects(readRecovery(file, { ...box, vault_id: crypto.randomUUID() }));
  await assert.rejects(readRecovery(recoveryFile(id, new Uint8Array(32)), box));
  const recovered = await readRecovery(file, box);
  const changed = await wrapBox(recovered, id, 'second test passphrase', 1, derive);
  assert.notEqual(changed.salt, box.salt);
  const reopened = await unwrapBox(changed, 'second test passphrase', derive);
  assert.deepEqual(await readRecovery(file, changed), reopened);
  assert.equal(await decryptText(await sessionKey(reopened), id, item, data), '跨设备🔐');
  assert.equal(JSON.stringify(box).includes(JSON.parse(file).key), false);
});

test('v1: fresh IV per save, authenticated item/box, rejects damaged ciphertext', async () => {
  const key = await sessionKey(crypto.getRandomValues(new Uint8Array(32)));
  const id = crypto.randomUUID(), box = crypto.randomUUID();
  const text = '末影箱'.repeat(40000);
  const sealed = await encryptText(key, box, id, text);
  assert.notEqual(sealed, await encryptText(key, box, id, text));
  assert.equal(await decryptText(key, box, id, sealed), text);
  await assert.rejects(decryptText(key, crypto.randomUUID(), id, sealed));
  await assert.rejects(decryptText(key, box, crypto.randomUUID(), sealed));
  const damaged = Buffer.from(sealed, 'base64');
  damaged[damaged.length - 1] ^= 1;
  await assert.rejects(decryptText(key, box, id, damaged.toString('base64')));
});

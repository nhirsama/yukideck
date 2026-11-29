import { argon2id } from 'hash-wasm';

// Parameters are immutable for envelope format 1 (RFC 9106, low-memory profile).
self.onmessage = async ({ data }: MessageEvent<{ password: string; salt: Uint8Array }>) => {
  try {
    const bytes = await argon2id({ password: data.password, salt: data.salt, iterations: 3,
      parallelism: 4, memorySize: 65536, hashLength: 32, outputType: 'binary' });
    self.postMessage(bytes, { transfer: [bytes.buffer] });
  } catch {
    self.postMessage(null);
  }
};

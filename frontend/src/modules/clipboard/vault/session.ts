import type { VaultState } from '../api.gen';

interface VaultHandoff {
  userId: number;
  state: VaultState;
  key: CryptoKey;
}

// One-shot in-memory handoff from the unlock modal on ClipboardPage to VaultPage.
// Never persisted to storage, URL, or query cache; cleared immediately upon consumption.
let pendingHandoff: VaultHandoff | null = null;

export function setVaultHandoff(userId: number, state: VaultState, key: CryptoKey) {
  pendingHandoff = { userId, state, key };
}

export function consumeVaultHandoff(userId: number): { state: VaultState; key: CryptoKey } | null {
  const current = pendingHandoff;
  pendingHandoff = null;
  if (!current || current.userId !== userId) return null;
  return { state: current.state, key: current.key };
}

export function clearVaultHandoff() {
  pendingHandoff = null;
}

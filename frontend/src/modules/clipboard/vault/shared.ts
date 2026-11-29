export const VAULT_ROOT = '/clipboard/vault';
export const VAULT_MIN_PASSWORD_LENGTH = 12;
export const VAULT_DEFAULT_TTL_MS = 30 * 24 * 3_600_000;
export const VAULT_LARGE_DEBOUNCE_BYTES = 64 * 1024;

export function getErrorMessage(err: unknown): string {
  return err instanceof Error ? err.message : '操作失败，请重试';
}

export interface VaultWorkspaceProps {
  box: string;
  secret: CryptoKey;
  maxBytes: number;
}

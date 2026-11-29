import { request } from '@/core/api';
import type { OKResponse, VaultEnvelope, VaultItem, VaultOrder, VaultPage, VaultPatch, VaultState, VaultWrite } from '../api.gen';

const path = '/api/v1/clipboard/vault';
const items = (box: string) => path + '/' + encodeURIComponent(box) + '/items';
const body = (method: string, value: unknown) => ({ method, body: JSON.stringify(value) });
export const vaultApi = {
  state: () => request<VaultState>(path),
  reset: (v: VaultEnvelope) => request<OKResponse>(path + '/' + encodeURIComponent(v.vault_id) + '?revision=' + v.revision, { method: 'DELETE' }),
  configure: (v: VaultEnvelope) => request<VaultEnvelope>(path, body(v.revision ? 'PUT' : 'POST', v)),
  page: (box: string, after: string, signal: AbortSignal) => request<VaultPage>(items(box) + '?after=' + encodeURIComponent(after), { signal }),
  get: (box: string, id: string) => request<VaultItem>(items(box) + '/' + encodeURIComponent(id)),
  save: (box: string, id: string, sealed: string, version: number) => request<VaultItem>(items(box) + '/' + encodeURIComponent(id),
    body('PUT', { sealed, expected_version: version } satisfies VaultWrite)),
  patch: (box: string, id: string, patch: VaultPatch) => request<VaultItem>(items(box) + '/' + encodeURIComponent(id), body('PATCH', patch)),
  remove: (box: string, id: string) => request<OKResponse>(items(box) + '/' + encodeURIComponent(id), { method: 'DELETE' }),
  reorder: (box: string, ids: string[]) => request<OKResponse>(items(box) + '/reorder', body('POST', { ids } satisfies VaultOrder)),
};

import { apiUrl, request } from '@/core/api';
import type {
  AccountResponse,
  ConsumablesResponse,
  DeviceDetailResponse,
  DeviceListResponse,
  HeatmapResponse,
  HistoryImportStatus,
  OverviewResponse,
  QRLoginStatusResponse,
  SeriesResponse,
  StartQRLoginRequest,
  StartQRLoginResponse,
  SyncResponse,
  UnbindAccountResponse,
  UpdatePollMetricsRequest,
  UpdateSettingsRequest,
} from './api.gen';

export type {
  AccountResponse,
  AccountView,
  AvailableMetric,
  ConsumableItem,
  ConsumablesResponse,
  DeviceDetailResponse,
  DeviceListResponse,
  DevicePropertyValue,
  DeviceSummaryMetric,
  DeviceView,
  HeatmapDay,
  HeatmapResponse,
  HistoryImportStatus,
  OverviewResponse,
  PollMetricConfig,
  QRLoginStatusResponse,
  SeriesPoint,
  SeriesResponse,
  SeriesSummary,
  StartQRLoginRequest,
  StartQRLoginResponse,
  SyncResponse,
  UnbindAccountResponse,
  UpdatePollMetricsRequest,
  UpdateSettingsRequest,
} from './api.gen';

function buildQuery(params: Record<string, string | number | boolean | undefined>): string {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== '') {
      qs.set(k, String(v));
    }
  }
  const s = qs.toString();
  return s ? `?${s}` : '';
}

export const mijiaApi = {
  getAccount: () => request<AccountResponse>('/api/v1/mijia/account'),

  startQRLogin: (payload?: StartQRLoginRequest) =>
    request<StartQRLoginResponse>('/api/v1/mijia/auth/qr', {
      method: 'POST',
      body: JSON.stringify(payload ?? {}),
    }),

  getQRLoginStatus: (sessionID: string) =>
    request<QRLoginStatusResponse>(`/api/v1/mijia/auth/qr/${encodeURIComponent(sessionID)}`),

  cancelQRLogin: (sessionID: string) =>
    request<{ cancelled: boolean }>(`/api/v1/mijia/auth/qr/${encodeURIComponent(sessionID)}`, {
      method: 'DELETE',
    }),

  unbindAccount: (purgeData: boolean) =>
    request<UnbindAccountResponse>(`/api/v1/mijia/account${buildQuery({ purge_data: purgeData })}`, {
      method: 'DELETE',
    }),

  updateSettings: (payload: UpdateSettingsRequest) =>
    request<AccountResponse>('/api/v1/mijia/account/settings', {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),

  getOverview: (tz?: string) =>
    request<OverviewResponse>(`/api/v1/mijia/overview${buildQuery({ tz })}`),

  listDevices: () => request<DeviceListResponse>('/api/v1/mijia/devices'),

  getDeviceDetail: (did: string) =>
    request<DeviceDetailResponse>(`/api/v1/mijia/devices/${encodeURIComponent(did)}`),

  updateDevicePollMetrics: (did: string, payload: UpdatePollMetricsRequest) =>
    request<DeviceDetailResponse>(`/api/v1/mijia/devices/${encodeURIComponent(did)}/poll-metrics`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  getDeviceSeries: (
    did: string,
    params: {
      metric?: string;
      granularity?: 'auto' | 'raw' | 'hour' | 'day' | 'month';
      start?: string;
      end?: string;
      tz?: string;
    },
  ) =>
    request<SeriesResponse>(
      `/api/v1/mijia/devices/${encodeURIComponent(did)}/series${buildQuery(params)}`,
    ),

  getDeviceHeatmap: (
    did: string,
    params: {
      metric?: string;
      year?: number;
      tz?: string;
    },
  ) =>
    request<HeatmapResponse>(
      `/api/v1/mijia/devices/${encodeURIComponent(did)}/heatmap${buildQuery(params)}`,
    ),

  getConsumables: () => request<ConsumablesResponse>('/api/v1/mijia/consumables'),

  sync: (params?: { force?: boolean; tz?: string }) =>
    request<SyncResponse>(`/api/v1/mijia/sync${buildQuery(params ?? {})}`, {
      method: 'POST',
    }),

  getHistoryImportStatus: () => request<HistoryImportStatus>('/api/v1/mijia/history-import'),

  startHistoryImport: () =>
    request<HistoryImportStatus>('/api/v1/mijia/history-import', {
      method: 'POST',
    }),

  iconUrl: (iconApiPath: string) => apiUrl(iconApiPath),
};

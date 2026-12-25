import { apiUrl, request } from '@/core/api';
import type {
  ClusterSummary,
  CreateNodeInput,
  HistoryPoint,
  HistorySensorKeys,
  HistoryTrafficTotals,
  NodeCapabilities,
  NodeDetailResponse,
  NodeDetailView,
  NodeHistoryResponse,
  NodeLiveStats,
  NodeLocation,
  NodesListResponse,
  NodeSummaryView,
  NodeSystemSummary,
  OKResponse,
  PhysicalDisk,
  ProbeStreamEvent,
  ReorderNodesInput,
  SensorPowerReading,
  SensorSnapshot,
  SensorTempReading,
  SetTrafficInput,
  UpdateNodeInput,
} from './api.gen';

export type {
  ClusterSummary,
  CreateNodeInput,
  HistoryPoint,
  HistorySensorKeys,
  HistoryTrafficTotals,
  NodeCapabilities,
  NodeDetailResponse,
  NodeDetailView,
  NodeHistoryResponse,
  NodeLiveStats,
  NodeLocation,
  NodesListResponse,
  NodeSummaryView,
  NodeSystemSummary,
  OKResponse,
  PhysicalDisk,
  ProbeStreamEvent,
  ReorderNodesInput,
  SensorPowerReading,
  SensorSnapshot,
  SensorTempReading,
  SetTrafficInput,
  UpdateNodeInput,
};

export type HistoryRange = '1h' | '6h' | '24h' | '7d' | '30d' | '90d' | '1y' | 'all';

export const probeApi = {
  listNodes: () => request<NodesListResponse>('/api/v1/probe/nodes'),

  getNodeDetail: (nodeId: string, revealIp = false) => {
    const qs = revealIp ? '?reveal_ip=true' : '';
    return request<NodeDetailResponse>(
      `/api/v1/probe/nodes/${encodeURIComponent(nodeId)}${qs}`,
    );
  },

  createNode: (payload: CreateNodeInput) =>
    request<NodeDetailResponse>('/api/v1/probe/nodes', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  updateNode: (nodeId: string, payload: UpdateNodeInput) =>
    request<NodeDetailResponse>(`/api/v1/probe/nodes/${encodeURIComponent(nodeId)}`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),

  setTraffic: (nodeId: string, payload: SetTrafficInput) =>
    request<NodeDetailResponse>(
      `/api/v1/probe/nodes/${encodeURIComponent(nodeId)}/traffic`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
    ),

  reorderNodes: (nodeIds: string[]) =>
    request<OKResponse>('/api/v1/probe/nodes/reorder', {
      method: 'POST',
      body: JSON.stringify({ node_ids: nodeIds } satisfies ReorderNodesInput),
    }),

  deleteNode: (nodeId: string) =>
    request<OKResponse>(`/api/v1/probe/nodes/${encodeURIComponent(nodeId)}`, {
      method: 'DELETE',
    }),

  getHistory: (
    nodeId: string,
    opts: { range?: HistoryRange; start?: string; end?: string; tz?: string },
  ) => {
    const params = new URLSearchParams();
    if (opts.start || opts.end) {
      if (opts.start) params.set('start', opts.start);
      if (opts.end) params.set('end', opts.end);
    } else if (opts.range) {
      params.set('range', opts.range);
    }
    if (opts.tz) params.set('tz', opts.tz);
    return request<NodeHistoryResponse>(
      `/api/v1/probe/nodes/${encodeURIComponent(nodeId)}/history?${params.toString()}`,
    );
  },
};

export interface ProbeStreamHandlers {
  onEvent: (event: ProbeStreamEvent) => void;
  onStatusChange?: (connected: boolean) => void;
}

export function subscribeProbeStream(handlers: ProbeStreamHandlers): () => void {
  const es = new EventSource(apiUrl('/api/v1/probe/stream'), {
    withCredentials: true,
  });

  es.onopen = () => {
    handlers.onStatusChange?.(true);
  };

  es.onerror = () => {
    handlers.onStatusChange?.(false);
  };

  const listener = (msg: MessageEvent) => {
    try {
      const parsed = JSON.parse(msg.data) as ProbeStreamEvent;
      handlers.onEvent(parsed);
    } catch {
      // ignore malformed frame
    }
  };
  es.addEventListener('probe', listener);

  return () => {
    es.removeEventListener('probe', listener);
    es.close();
  };
}

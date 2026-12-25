import { useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  Clock,
  Cpu,
  GripVertical,
  HardDrive,
  MemoryStick,
  Plus,
  Server,
  Thermometer,
  Wifi,
  Zap,
} from 'lucide-react';
import { Tooltip } from '@/components/Tooltip';
import { useToast } from '@/components/Toast';
import { coreApi } from '@/core/api';
import { useIsTouchDevice } from '@/core/responsive';
import { renderDragOverlay, useLiveReorder, useSerialReorder } from '@/core/useLiveReorder';
import {
  probeApi,
  subscribeProbeStream,
  type NodeSummaryView,
  type NodesListResponse,
  type ProbeStreamEvent,
} from './api';
import {
  formatBps,
  formatBytes,
  formatDiskBytes,
  formatLocationLabel,
  formatPercent,
  formatRelativeSeen,
  formatUptime,
} from './format';
import { FlagIcon, resolveFlagCode } from './FlagIcon';
import { formatShortOs, OsIcon } from './OsIcon';
import { InstallProbeModal, NodeFormModal } from './ProbeModals';

function ProgressBar({ percent, tone }: { percent: number; tone: 'sky' | 'emerald' | 'amber' | 'red' }) {
  const barColor =
    tone === 'red'
      ? 'bg-red-500'
      : tone === 'amber'
        ? 'bg-amber-500'
        : tone === 'emerald'
          ? 'bg-emerald-500'
          : 'bg-sky-500';
  return (
    <div className="h-1.5 w-full overflow-hidden rounded-full bg-zinc-100">
      <div
        className={`h-full rounded-full transition-all duration-300 ${barColor}`}
        style={{ width: `${Math.min(100, Math.max(0, percent)).toFixed(1)}%` }}
      />
    </div>
  );
}

function usageTone(pct: number): 'sky' | 'amber' | 'red' {
  if (pct >= 88) return 'red';
  if (pct >= 72) return 'amber';
  return 'sky';
}

type DraggableProbeNode = NodeSummaryView & { id: string };

function sortNodesByIds(nodes: NodeSummaryView[], ids: string[]): NodeSummaryView[] {
  const orderMap = new Map<string, number>(ids.map((id, idx) => [id, idx]));
  return [...nodes]
    .map((n) => (orderMap.has(n.node_id) ? { ...n, sort_order: orderMap.get(n.node_id)! } : n))
    .sort((a, b) => {
      const oa = orderMap.get(a.node_id);
      const ob = orderMap.get(b.node_id);
      if (oa !== undefined && ob !== undefined) return oa - ob;
      if (oa !== undefined) return -1;
      if (ob !== undefined) return 1;
      return a.sort_order - b.sort_order;
    });
}

export default function ProbePage() {
  const navigate = useNavigate();
  const qc = useQueryClient();
  const { showToast } = useToast();
  const isTouch = useIsTouchDevice();
  const pendingOrderRef = useRef<string[] | null>(null);

  const [sseConnected, setSseConnected] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const [installTarget, setInstallTarget] = useState<{
    id: string;
    name: string;
    token?: string;
  } | null>(null);
  const [formError, setFormError] = useState('');

  const { data, isLoading, error } = useQuery({
    queryKey: ['probe', 'nodes'],
    queryFn: () => probeApi.listNodes(),
  });

  useEffect(() => {
    const unsubscribe = subscribeProbeStream({
      onStatusChange: setSseConnected,
      onEvent: (ev: ProbeStreamEvent) => {
        if ((ev.type === 'snapshot' || ev.type === 'tick') && ev.summary && ev.nodes) {
          const pending = pendingOrderRef.current;
          qc.setQueryData<NodesListResponse>(['probe', 'nodes'], {
            summary: ev.summary,
            nodes: pending ? sortNodesByIds(ev.nodes, pending) : ev.nodes,
          });
          return;
        }
        if (ev.type === 'nodes_reordered') {
          if (!pendingOrderRef.current) {
            void qc.invalidateQueries({ queryKey: ['probe', 'nodes'] });
          }
          return;
        }
        if (ev.type === 'node_upserted' || ev.type === 'node_deleted') {
          void qc.invalidateQueries({ queryKey: ['probe', 'nodes'] });
        }
      },
    });
    return unsubscribe;
  }, [qc]);

  const handleReorder = useSerialReorder<string>(
    (ids: string[]) => probeApi.reorderNodes(ids),
    {
      onOptimistic: (ids) => {
        pendingOrderRef.current = ids;
        void qc.cancelQueries({ queryKey: ['probe', 'nodes'] });
        qc.setQueryData<NodesListResponse>(['probe', 'nodes'], (prev) => {
          if (!prev) return prev;
          return {
            ...prev,
            nodes: sortNodesByIds(prev.nodes, ids),
          };
        });
      },
      onError: (err) => {
        pendingOrderRef.current = null;
        showToast(err.message || '更新节点排序失败', 'error');
        void qc.invalidateQueries({ queryKey: ['probe', 'nodes'] });
      },
      onDrained: () => {
        pendingOrderRef.current = null;
        void qc.invalidateQueries({ queryKey: ['probe', 'nodes'] });
      },
    },
  );

  const createMut = useMutation({
    mutationFn: async (v: { name: string; autoCreateKey: boolean }) => {
      const res = await probeApi.createNode({ name: v.name });
      let plainKey: string | undefined;
      if (v.autoCreateKey) {
        try {
          const keyRes = await coreApi.createAPIKey({
            name: `探针 · ${res.node.name}`,
            enabled: true,
            policies: [{ permission: 'probe:report', resources: [res.node.node_id] }],
          });
          plainKey = keyRes.plain_key;
        } catch {
          // Node created; user can still generate key inside install modal
        }
      }
      return { node: res.node, plainKey };
    },
    onSuccess: ({ node, plainKey }) => {
      setFormError('');
      setCreateOpen(false);
      void qc.invalidateQueries({ queryKey: ['probe', 'nodes'] });
      void qc.invalidateQueries({ queryKey: ['auth', 'api-keys'] });
      void qc.invalidateQueries({ queryKey: ['auth', 'api-keys', 'schema'] });
      setInstallTarget({ id: node.node_id, name: node.name, token: plainKey });
    },
    onError: (err: Error) => setFormError(err.message),
  });

  const summary = data?.summary;
  const nodes = data?.nodes ?? [];
  const draggableNodes = useMemo<DraggableProbeNode[]>(
    () => nodes.map((n) => ({ ...n, id: n.node_id })),
    [nodes],
  );
  const canDrag = !isTouch;

  const reorder = useLiveReorder<DraggableProbeNode, string>({
    items: draggableNodes,
    enabled: canDrag,
    layout: 'grid',
    onCommit: handleReorder,
  });

  const renderNodeCardBody = (node: DraggableProbeNode, isOverlay = false) => {
    const flagCode = resolveFlagCode(node.location);
    const locTooltip = formatLocationLabel(node.location);
    const cpuPct = node.online ? node.stats.cpu_usage_pct : 0;
    const memPct = node.online
      ? formatPercent(node.stats.mem_used_bytes, node.stats.mem_total_bytes)
      : 0;
    const diskPct = formatPercent(node.stats.disk_used_bytes, node.stats.disk_total_bytes);

    return (
      <>
        <div>
          {/* Card Header: Drag Handle + Status Dot + Flag Icon + Node Name + IP Stack Badges */}
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2 min-w-0">
              {canDrag && (
                <Tooltip content="拖拽调整顺序" disabled={isOverlay || reorder.isDragging}>
                  <div
                    data-drag-handle="true"
                    className={`-ml-1 shrink-0 text-zinc-300 hover:text-zinc-500 ${
                      isOverlay ? 'cursor-grabbing text-sky-500' : 'cursor-grab active:cursor-grabbing'
                    }`}
                    onClick={(e) => e.stopPropagation()}
                  >
                    <GripVertical className="h-4 w-4" />
                  </div>
                </Tooltip>
              )}
              <span
                className={`h-2 w-2 shrink-0 rounded-full ${
                  node.online ? 'bg-emerald-500' : 'bg-zinc-300'
                }`}
              />
              <Tooltip content={locTooltip} disabled={isOverlay || reorder.isDragging || !locTooltip}>
                <span className="inline-flex shrink-0 items-center">
                  <FlagIcon location={node.location} />
                </span>
              </Tooltip>
              <Tooltip
                content={node.name}
                onlyWhenTruncated
                disabled={isOverlay || reorder.isDragging}
              >
                <h2 className="truncate text-sm font-semibold text-zinc-800">{node.name}</h2>
              </Tooltip>
              {flagCode === 'LAN' && (
                <span className="text-[11px] text-zinc-400 shrink-0">局域网</span>
              )}
            </div>

            <div className="flex shrink-0 items-center gap-1">
              {node.location.has_ipv4 && (
                <span className="rounded bg-sky-50 px-1.5 py-0.5 font-mono text-[10px] font-medium text-sky-700">
                  v4
                </span>
              )}
              {node.location.has_ipv6 && (
                <span className="rounded bg-indigo-50 px-1.5 py-0.5 font-mono text-[10px] font-medium text-indigo-700">
                  v6
                </span>
              )}
            </div>
          </div>

          {/* OS Logo + OS Name (Komari style) & Optional Whole-Machine Temp / Power */}
          <div className="mt-2.5 flex items-center justify-between gap-2 text-xs text-zinc-500">
            <div className="flex items-center gap-1.5 min-w-0">
              <OsIcon distro={node.system.os_distro} />
              <Tooltip
                content={node.system.os_distro || formatShortOs(node.system.os_distro)}
                onlyWhenTruncated
                disabled={isOverlay || reorder.isDragging}
              >
                <span className="truncate">{formatShortOs(node.system.os_distro)}</span>
              </Tooltip>
              {node.system.arch && (
                <span className="shrink-0 font-mono text-[11px] text-zinc-400">
                  {node.system.arch}
                </span>
              )}
            </div>

            <div className="flex shrink-0 items-center gap-2 font-mono text-[11px]">
              {node.online && node.stats.cpu_temp_c !== undefined && (
                <Tooltip content="整机参考温度" disabled={isOverlay || reorder.isDragging}>
                  <span className="inline-flex items-center gap-0.5 text-amber-600">
                    <Thermometer className="h-3 w-3" />
                    {node.stats.cpu_temp_c.toFixed(1)}°C
                  </span>
                </Tooltip>
              )}
              {node.online && node.stats.power_total_w !== undefined && (
                <Tooltip content="整机功耗" disabled={isOverlay || reorder.isDragging}>
                  <span className="inline-flex items-center gap-0.5 text-sky-600">
                    <Zap className="h-3 w-3" />
                    {node.stats.power_total_w.toFixed(1)}W
                  </span>
                </Tooltip>
              )}
            </div>
          </div>

          {/* Resource Bars: CPU / Physical RAM / Physical Disk */}
          <div className="mt-3 space-y-2.5">
            <div>
              <div className="mb-1 flex items-center justify-between text-xs">
                <span className="inline-flex items-center gap-1 text-zinc-500">
                  <Cpu className="h-3.5 w-3.5 text-zinc-400" />
                  CPU
                </span>
                {node.online ? (
                  <span className="font-mono text-zinc-700">
                    {cpuPct.toFixed(1)}%
                    <span className="ml-1.5 text-[11px] text-zinc-400">
                      Load {node.stats.load_1.toFixed(2)}
                    </span>
                  </span>
                ) : (
                  <span className="text-zinc-400">离线</span>
                )}
              </div>
              <ProgressBar percent={cpuPct} tone={usageTone(cpuPct)} />
            </div>

            <div>
              <div className="mb-1 flex items-center justify-between text-xs">
                <span className="inline-flex items-center gap-1 text-zinc-500">
                  <MemoryStick className="h-3.5 w-3.5 text-zinc-400" />
                  内存
                </span>
                <span className="font-mono text-zinc-700">
                  {node.online ? formatBytes(node.stats.mem_used_bytes) : '—'}
                  <span className="text-zinc-400">
                    {' '}
                    / {formatBytes(node.stats.mem_total_bytes)}
                  </span>
                </span>
              </div>
              <ProgressBar percent={memPct} tone={usageTone(memPct)} />
            </div>

            <div>
              <div className="mb-1 flex items-center justify-between text-xs">
                <span className="inline-flex items-center gap-1 text-zinc-500">
                  <HardDrive className="h-3.5 w-3.5 text-zinc-400" />
                  磁盘
                  {node.system.physical_disk_count > 1 && (
                    <span className="text-[10px] text-zinc-400">
                      ({node.system.physical_disk_count}盘)
                    </span>
                  )}
                </span>
                <span className="font-mono text-zinc-700">
                  {formatDiskBytes(node.stats.disk_used_bytes)}
                  <span className="text-zinc-400">
                    {' '}
                    / {formatDiskBytes(node.stats.disk_total_bytes)}
                  </span>
                </span>
              </div>
              <ProgressBar percent={diskPct} tone={usageTone(diskPct)} />
            </div>
          </div>
        </div>

        {/* Network Speed + Total Traffic Footer */}
        <div className="mt-4 border-t border-zinc-100 pt-3 flex items-center justify-between gap-2 text-[11px]">
          <div className="space-y-0.5 font-mono">
            <div className="flex items-center gap-2 text-zinc-700">
              <Wifi className="h-3 w-3 text-zinc-400" />
              <span className="text-emerald-600">
                ↓ {node.online ? formatBps(node.stats.rx_bps) : '0 B/s'}
              </span>
              <span className="text-sky-600">
                ↑ {node.online ? formatBps(node.stats.tx_bps) : '0 B/s'}
              </span>
            </div>
            <Tooltip content="累计网络流量" disabled={isOverlay || reorder.isDragging}>
              <div className="flex items-center gap-2 text-zinc-400">
                <ArrowUpDown className="h-3 w-3 shrink-0 text-zinc-400" />
                <span>↓ {formatBytes(node.stats.total_rx_bytes)}</span>
                <span>↑ {formatBytes(node.stats.total_tx_bytes)}</span>
              </div>
            </Tooltip>
          </div>
          <Tooltip
            content={node.online ? '已连续运行时间' : '最近上报时间'}
            disabled={isOverlay || reorder.isDragging}
          >
            <div className="inline-flex shrink-0 items-center gap-1 text-right text-zinc-400 tabular-nums">
              <Clock className="h-3 w-3 shrink-0 text-zinc-400" />
              <span>
                {node.online ? formatUptime(node.uptime_seconds) : formatRelativeSeen(node.last_seen_at)}
              </span>
            </div>
          </Tooltip>
        </div>
      </>
    );
  };

  return (
    <div className="space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <h1 className="yd-page-title">服务器探针</h1>
          <Tooltip content={sseConnected ? 'SSE 实时同步已连接' : '正在连接实时同步...'}>
            <span className="inline-flex items-center gap-1.5 rounded-full border border-zinc-200/80 bg-white px-2.5 py-0.5 text-[11px] text-zinc-500">
              <span
                className={`h-1.5 w-1.5 rounded-full ${
                  sseConnected ? 'bg-emerald-500' : 'bg-zinc-300 animate-pulse'
                }`}
              />
              {sseConnected ? '实时同步' : '连接中'}
            </span>
          </Tooltip>
        </div>

        <button
          type="button"
          onClick={() => {
            setFormError('');
            setCreateOpen(true);
          }}
          className="yd-btn-primary"
        >
          <Plus className="h-3.5 w-3.5" />
          新建节点
        </button>
      </div>

      {/* Top Cluster Summary KPIs */}
      {summary && (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-3 sm:gap-4">
          <div className="yd-card p-3.5 sm:p-4">
            <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
              <span>在线节点</span>
              <Server className="h-4 w-4 text-zinc-400 shrink-0" />
            </div>
            <div className="mt-2 sm:mt-2.5 font-mono text-xl sm:text-[26px] leading-tight font-semibold tracking-tight text-zinc-900 tabular-nums">
              {summary.online_nodes}
              <span className="text-sm font-normal text-zinc-400"> / {summary.total_nodes}</span>
            </div>
          </div>

          <div className="yd-card p-3.5 sm:p-4">
            <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
              <span>实时总带宽</span>
              <Activity className="h-4 w-4 text-zinc-400 shrink-0" />
            </div>
            <div className="mt-2 space-y-0.5 font-mono text-sm tabular-nums">
              <div className="flex items-center gap-1.5 text-emerald-600">
                <ArrowDown className="h-3.5 w-3.5" />
                <span>{formatBps(summary.rx_bps_total)}</span>
              </div>
              <div className="flex items-center gap-1.5 text-sky-600">
                <ArrowUp className="h-3.5 w-3.5" />
                <span>{formatBps(summary.tx_bps_total)}</span>
              </div>
            </div>
          </div>

          <div className="yd-card p-3.5 sm:p-4">
            <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
              <span>累计总流量</span>
              <ArrowUpDown className="h-4 w-4 text-zinc-400 shrink-0" />
            </div>
            <div className="mt-2 space-y-0.5 font-mono text-sm tabular-nums">
              <div className="flex items-center gap-1.5 text-emerald-600">
                <ArrowDown className="h-3.5 w-3.5" />
                <span>{formatBytes(summary.total_rx_bytes)}</span>
              </div>
              <div className="flex items-center gap-1.5 text-sky-600">
                <ArrowUp className="h-3.5 w-3.5" />
                <span>{formatBytes(summary.total_tx_bytes)}</span>
              </div>
            </div>
          </div>
        </div>
      )}

      {error && <div className="yd-notice-error">{(error as Error).message}</div>}

      {/* Loading / Empty / Clean Node Cards (zero action buttons on main overview cards) */}
      {isLoading ? (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {[0, 1, 2].map((i) => (
            <div key={i} className="yd-card h-52 animate-pulse p-4 bg-zinc-50/70" />
          ))}
        </div>
      ) : nodes.length === 0 ? (
        <div className="yd-empty py-14 px-6">
          <Server className="mx-auto h-9 w-9 text-zinc-300" />
          <p className="mt-3 text-sm font-medium text-zinc-600">还没有接入任何服务器节点</p>
          <p className="mt-1 text-xs text-zinc-400">
            新建节点后自动生成一键安装命令，复制到 Linux 服务器执行即可上线。
          </p>
          <div className="mt-5 flex items-center justify-center">
            <button
              type="button"
              onClick={() => {
                setFormError('');
                setCreateOpen(true);
              }}
              className="yd-btn-primary"
            >
              <Plus className="h-4 w-4" />
              新建节点
            </button>
          </div>
        </div>
      ) : (
        <>
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
            {reorder.orderedItems.map((node) => {
              const isPlaceholder = reorder.activeId === node.id;
              return (
                <div
                  key={node.id}
                  {...reorder.getItemProps(node)}
                  tabIndex={0}
                  onClick={() => navigate(`/probe/${encodeURIComponent(node.node_id)}`)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      navigate(`/probe/${encodeURIComponent(node.node_id)}`);
                    }
                  }}
                  className={`relative flex flex-col justify-between p-4 text-left ${
                    isPlaceholder
                      ? 'rounded-xl border-2 border-dashed border-sky-300 bg-sky-50/50 shadow-none'
                      : `${reorder.isDragging ? 'yd-card' : 'yd-card-interactive'} cursor-pointer`
                  }`}
                >
                  <div
                    className={`flex flex-1 flex-col justify-between ${
                      isPlaceholder ? 'pointer-events-none select-none opacity-20' : ''
                    }`}
                  >
                    {renderNodeCardBody(node)}
                  </div>
                </div>
              );
            })}
          </div>

          {renderDragOverlay(reorder.overlay, reorder.overlayRef, (node) => (
            <div className="flex h-full flex-col justify-between rounded-xl border border-sky-300 bg-white p-4 text-left shadow-[0_14px_34px_rgba(14,165,233,0.18)] ring-2 ring-sky-200/80 scale-[1.015]">
              {renderNodeCardBody(node, true)}
            </div>
          ))}
        </>
      )}

      {/* Modals for node creation -> immediate install */}
      <NodeFormModal
        open={createOpen}
        mode="create"
        submitting={createMut.isPending}
        error={formError}
        onClose={() => setCreateOpen(false)}
        onSubmit={(v) => createMut.mutate(v)}
      />

      <InstallProbeModal
        open={installTarget !== null}
        nodeId={installTarget?.id ?? ''}
        nodeName={installTarget?.name ?? ''}
        initialToken={installTarget?.token}
        onClose={() => setInstallTarget(null)}
      />
    </div>
  );
}

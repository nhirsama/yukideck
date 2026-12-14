import { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ArrowDownLeft,
  ArrowUpRight,
  Check,
  ChevronDown,
  ChevronUp,
  Clock,
  Copy,
  Image,
  KeyRound,
  MessageSquareText,
  Pause,
  Play,
  Plus,
  Send,
  Terminal,
  Trash2,
  Webhook,
  X,
} from 'lucide-react';
import { InfoTooltip } from '@/components/InfoTooltip';
import { LoadingState } from '@/components/LoadingState';
import { Select, type SelectOption } from '@/components/Select';
import { useToast } from '@/components/Toast';
import { Tooltip } from '@/components/Tooltip';
import {
  coreApi,
  type Capability,
  type Channel,
  type DriverInfo,
  type PushEndpoint,
  type PushFormatInfo,
  type UpsertChannelPayload,
  type UpsertPushEndpointPayload,
} from '@/core/api';
import { useAuth } from '@/core/auth';
import { formatDateTimeInTimezone, getActiveUserTimezone } from '@/core/timezone';

type TabKey = 'channels' | 'push-endpoints' | 'commands';
type CapFilter = 'all' | Capability;

export function MessengerPage() {
  const [tab, setTab] = useState<TabKey>('channels');

  return (
    <div className="space-y-6">
      <h1 className="yd-page-title">消息与推送</h1>

      <div className="yd-tabs">
        <button
          type="button"
          onClick={() => setTab('channels')}
          className={`yd-tab ${tab === 'channels' ? 'yd-tab-active' : 'yd-tab-idle'}`}
        >
          消息渠道
        </button>
        <button
          type="button"
          onClick={() => setTab('push-endpoints')}
          className={`yd-tab ${tab === 'push-endpoints' ? 'yd-tab-active' : 'yd-tab-idle'}`}
        >
          推送终结点
        </button>
        <button
          type="button"
          onClick={() => setTab('commands')}
          className={`yd-tab ${tab === 'commands' ? 'yd-tab-active' : 'yd-tab-idle'}`}
        >
          指令交互
        </button>
      </div>

      {tab === 'channels' ? (
        <ChannelsSection />
      ) : tab === 'push-endpoints' ? (
        <PushEndpointsSection />
      ) : (
        <InboundCommandsSection onOpenChannels={() => setTab('channels')} />
      )}
    </div>
  );
}

function CapabilityBadges({ outbound, inbound }: { outbound: boolean; inbound: boolean }) {
  return (
    <>
      {outbound && (
        <span className="yd-badge yd-badge-emerald">
          <ArrowUpRight className="h-3 w-3" />
          发送
        </span>
      )}
      {inbound && (
        <span className="yd-badge yd-badge-sky">
          <ArrowDownLeft className="h-3 w-3" />
          接收
        </span>
      )}
    </>
  );
}

function ChannelsSection() {
  const qc = useQueryClient();
  const { showToast } = useToast();
  const [capFilter, setCapFilter] = useState<CapFilter>('all');
  const [editing, setEditing] = useState<Channel | 'new' | null>(null);

  const { data: driversData } = useQuery({
    queryKey: ['messenger', 'drivers'],
    queryFn: coreApi.listDrivers,
  });
  const drivers = driversData?.drivers ?? [];

  const { data: channelsData, isLoading } = useQuery({
    queryKey: ['messenger', 'channels', capFilter],
    queryFn: () => coreApi.listChannels(capFilter === 'all' ? undefined : capFilter),
  });
  const channels = channelsData?.channels ?? [];

  const deleteMut = useMutation({
    mutationFn: (id: number) => coreApi.deleteChannel(id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['messenger', 'channels'] });
      showToast('渠道已删除');
    },
    onError: (err: Error) => showToast(`删除失败：${err.message}`, 'error'),
  });

  const testMut = useMutation({
    mutationFn: (id: number) => coreApi.testChannel(id),
    onSuccess: () => showToast('测试消息已发送'),
    onError: (err: Error) => {
      void qc.invalidateQueries({ queryKey: ['messenger', 'channels'] });
      showToast(`测试失败：${err.message}`, 'error');
    },
  });

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="yd-segment">
          {(
            [
              ['all', '全部'],
              ['outbound', '发送'],
              ['inbound', '接收'],
            ] as const
          ).map(([key, label]) => (
            <button
              key={key}
              type="button"
              onClick={() => setCapFilter(key)}
              className={`yd-segment-btn ${capFilter === key ? 'yd-segment-active' : 'yd-segment-idle'}`}
            >
              {label}
            </button>
          ))}
        </div>

        <button
          type="button"
          onClick={() => setEditing('new')}
          className="yd-btn-primary"
        >
          <Plus className="h-3.5 w-3.5" />
          新增渠道
        </button>
      </div>

      {editing && drivers.length > 0 && (
        <ChannelForm
          key={editing === 'new' ? 'new' : editing.id}
          drivers={drivers}
          initial={editing === 'new' ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={(ch) => {
            setEditing(null);
            if (ch.webhook_warning) {
              showToast(`已保存（${ch.webhook_warning}）`, 'warning');
            } else {
              showToast('渠道已保存');
            }
            void qc.invalidateQueries({ queryKey: ['messenger', 'channels'] });
          }}
        />
      )}

      {isLoading ? (
        <LoadingState label="正在加载模块..." variant="section" />
      ) : channels.length === 0 ? (
        <div className="yd-empty p-10 text-xs">暂无消息渠道。</div>
      ) : (
        <div className="space-y-2.5">
          {channels.map((ch) => (
            <div
              key={ch.id}
              className="yd-card p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-4"
            >
              <div className="space-y-1.5 min-w-0">
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="text-[13px] font-medium text-zinc-800 mr-0.5">{ch.name}</span>
                  <span className="yd-badge yd-badge-neutral font-mono">{ch.type}</span>
                  <CapabilityBadges outbound={ch.enable_outbound} inbound={ch.enable_inbound} />
                  {ch.is_default_outbound && <span className="yd-badge yd-badge-dark">默认出站</span>}
                  {!ch.enabled && <span className="yd-badge yd-badge-amber">已停用</span>}
                </div>
              </div>

              <div className="flex items-center justify-end sm:justify-start gap-1.5 shrink-0 pt-2.5 border-t border-zinc-100 sm:pt-0 sm:border-0">
                {ch.enable_outbound && (
                  <button
                    type="button"
                    disabled={testMut.isPending}
                    onClick={() => testMut.mutate(ch.id)}
                    className="yd-btn-secondary"
                  >
                    <Send className="h-3.5 w-3.5" />
                    测试
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => setEditing(ch)}
                  className="yd-btn-secondary"
                >
                  编辑
                </button>
                <Tooltip content="删除">
                  <button
                    type="button"
                    onClick={() => {
                      if (window.confirm(`确定删除渠道「${ch.name}」吗？`)) {
                        deleteMut.mutate(ch.id);
                      }
                    }}
                    className="yd-btn-danger-icon"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </Tooltip>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function initFieldsForDriver(d: DriverInfo, initial: Channel | null): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of d.fields) {
    if (!f.secret && initial?.config?.[f.key] != null) {
      out[f.key] = String(initial.config[f.key]);
    } else if (!initial && f.default != null) {
      out[f.key] = f.default;
    } else {
      out[f.key] = '';
    }
  }
  return out;
}

function ChannelForm({
  drivers,
  initial,
  onClose,
  onSaved,
}: {
  drivers: DriverInfo[];
  initial: Channel | null;
  onClose: () => void;
  onSaved: (ch: Channel) => void;
}) {
  const [type, setType] = useState(initial?.type ?? drivers[0].type);
  const driver = drivers.find((d) => d.type === type) ?? drivers[0];
  const supportsOut = driver.capabilities.includes('outbound');
  const supportsIn = driver.capabilities.includes('inbound');

  const [name, setName] = useState(initial?.name ?? '');
  const [enableOutbound, setEnableOutbound] = useState(initial ? initial.enable_outbound : supportsOut);
  const [enableInbound, setEnableInbound] = useState(initial ? initial.enable_inbound : supportsIn);
  const [isDefaultOutbound, setIsDefaultOutbound] = useState(initial?.is_default_outbound ?? true);
  const [enabled, setEnabled] = useState(initial?.enabled ?? true);
  const [fields, setFields] = useState<Record<string, string>>(() =>
    initFieldsForDriver(driver, initial),
  );
  const [clearedSecrets, setClearedSecrets] = useState<Record<string, boolean>>({});
  const [error, setError] = useState('');

  const handleTypeChange = (nextType: string) => {
    setType(nextType);
    const nextDriver = drivers.find((d) => d.type === nextType) ?? drivers[0];
    setEnableOutbound(nextDriver.capabilities.includes('outbound'));
    setEnableInbound(nextDriver.capabilities.includes('inbound'));
    setFields(initFieldsForDriver(nextDriver, null));
    setClearedSecrets({});
    setError('');
  };

  const saveMut = useMutation({
    mutationFn: (payload: UpsertChannelPayload) =>
      initial ? coreApi.updateChannel(initial.id, payload) : coreApi.createChannel(payload),
    onSuccess: (res) => onSaved(res.channel),
    onError: (err: Error) => setError(err.message),
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    const configPayload: Record<string, unknown> = { ...fields };
    for (const [k, shouldClear] of Object.entries(clearedSecrets)) {
      if (shouldClear) {
        configPayload[k] = '';
        configPayload[`clear_${k}`] = true;
      }
    }
    saveMut.mutate({
      type,
      name,
      enable_outbound: supportsOut && enableOutbound,
      enable_inbound: supportsIn && enableInbound,
      is_default_outbound: supportsOut && enableOutbound && isDefaultOutbound,
      enabled,
      config: configPayload,
    });
  };

  return (
    <form onSubmit={handleSubmit} className="yd-card p-4 sm:p-5 space-y-4">
      <div className="flex items-center justify-between">
        <h3 className="text-sm font-medium text-zinc-800">
          {initial ? '编辑渠道' : '新增渠道'}
        </h3>
        <button type="button" onClick={onClose} className="yd-btn-ghost">
          取消
        </button>
      </div>

      {error && <div className="yd-notice-error">{error}</div>}

      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <div className="block space-y-1.5">
          <span className="yd-label">渠道类型</span>
          <Select
            value={type}
            disabled={Boolean(initial)}
            onChange={handleTypeChange}
            options={drivers.map((d) => ({
              value: d.type,
              label: d.display_name,
              badge: (
                <CapabilityBadges
                  outbound={d.capabilities.includes('outbound')}
                  inbound={d.capabilities.includes('inbound')}
                />
              ),
            }))}
            size="md"
            className="w-full"
            ariaLabel="选择渠道类型"
          />
        </div>

        <label className="block space-y-1.5">
          <span className="yd-label">名称</span>
          <input
            required
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={`例如：我的 ${driver.display_name}`}
            className="yd-input"
          />
        </label>
      </div>

      {driver.description && (
        <p className="text-xs text-zinc-500 leading-relaxed">{driver.description}</p>
      )}

      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        {driver.fields.map((f) => {
          const fieldType = f.type ?? (f.secret ? 'password' : 'text');
          const hasSavedSecret = Boolean(initial?.config?.[`has_${f.key}`]);
          const maskedPreview =
            typeof initial?.config?.[`${f.key}_masked`] === 'string'
              ? String(initial.config[`${f.key}_masked`])
              : '';
          const isCleared = Boolean(clearedSecrets[f.key]);
          const spanClass = f.full_width ? 'sm:col-span-2' : '';

          return (
            <div key={f.key} className={`block space-y-1.5 ${spanClass}`}>
              <div className="flex items-center justify-between gap-2">
                <span className="yd-label">
                  {f.label}
                  {f.secret && initial && hasSavedSecret && !isCleared ? '（留空不变）' : ''}
                  {f.secret && initial && isCleared ? '（保存后将清空）' : ''}
                </span>
                {f.secret && !f.required && initial && hasSavedSecret && (
                  <button
                    type="button"
                    onClick={() =>
                      setClearedSecrets((prev) => ({ ...prev, [f.key]: !prev[f.key] }))
                    }
                    className="text-[11px] text-zinc-500 hover:text-zinc-800 transition-colors cursor-pointer"
                  >
                    {isCleared ? '撤销清空' : '清空已保存值'}
                  </button>
                )}
              </div>

              {fieldType === 'select' && f.options ? (
                <Select
                  value={fields[f.key] ?? f.default ?? ''}
                  onChange={(val) => setFields((prev) => ({ ...prev, [f.key]: val }))}
                  options={f.options}
                  size="md"
                  className="w-full"
                  ariaLabel={f.label}
                />
              ) : fieldType === 'textarea' ? (
                <textarea
                  rows={3}
                  disabled={isCleared}
                  required={f.required && !(f.secret && initial && hasSavedSecret)}
                  value={fields[f.key] ?? ''}
                  onChange={(e) => setFields((prev) => ({ ...prev, [f.key]: e.target.value }))}
                  placeholder={
                    f.secret && initial && hasSavedSecret && maskedPreview && !isCleared
                      ? `已配置：\n${maskedPreview}\n留空保持不变，重新输入将覆盖`
                      : f.placeholder
                  }
                  className="yd-input font-mono text-xs min-h-[84px] py-2 disabled:opacity-50"
                />
              ) : (
                <input
                  type={fieldType === 'password' ? 'password' : 'text'}
                  disabled={isCleared}
                  required={f.required && !(f.secret && initial && hasSavedSecret)}
                  value={fields[f.key] ?? ''}
                  onChange={(e) => setFields((prev) => ({ ...prev, [f.key]: e.target.value }))}
                  placeholder={
                    f.secret && initial && hasSavedSecret && maskedPreview && !isCleared
                      ? `已配置 (${maskedPreview})，留空保持不变`
                      : f.placeholder
                  }
                  className="yd-input disabled:opacity-50"
                />
              )}

              {f.help && <p className="text-[11px] text-zinc-400 leading-relaxed">{f.help}</p>}
            </div>
          );
        })}
      </div>

      <div className="flex flex-wrap gap-5 pt-1 text-xs text-zinc-700">
        {supportsOut && (
          <label className="inline-flex items-center gap-2 cursor-pointer">
            <input
              type="checkbox"
              checked={enableOutbound}
              onChange={(e) => setEnableOutbound(e.target.checked)}
            />
            启用发送
          </label>
        )}
        {supportsIn && (
          <label className="inline-flex items-center gap-2 cursor-pointer">
            <input
              type="checkbox"
              checked={enableInbound}
              onChange={(e) => setEnableInbound(e.target.checked)}
            />
            启用接收（双向交互）
          </label>
        )}
        {supportsOut && enableOutbound && (
          <label className="inline-flex items-center gap-2 cursor-pointer">
            <input
              type="checkbox"
              checked={isDefaultOutbound}
              onChange={(e) => setIsDefaultOutbound(e.target.checked)}
            />
            设为默认出站
          </label>
        )}
        <label className="inline-flex items-center gap-2 cursor-pointer">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          启用
        </label>
      </div>

      <div className="flex justify-end gap-2 pt-1">
        <button type="button" onClick={onClose} className="yd-btn-secondary">
          取消
        </button>
        <button type="submit" disabled={saveMut.isPending} className="yd-btn-primary">
          {saveMut.isPending ? '保存中...' : '保存'}
        </button>
      </div>
    </form>
  );
}

function formatPushTime(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return formatDateTimeInTimezone(d, getActiveUserTimezone());
}

function prettyJSON(raw?: string): string {
  if (!raw) return '';
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

function PushEndpointsSection() {
  const qc = useQueryClient();
  const { user } = useAuth();
  const { showToast } = useToast();
  const [editing, setEditing] = useState<PushEndpoint | 'new' | null>(null);
  const [copiedId, setCopiedId] = useState<string>('');

  const { data: outboundData } = useQuery({
    queryKey: ['messenger', 'channels', 'outbound'],
    queryFn: () => coreApi.listChannels('outbound'),
  });
  const outboundChannels = outboundData?.channels ?? [];
  const channelNameMap = useMemo(
    () => new Map(outboundChannels.map((c) => [c.id, c.name])),
    [outboundChannels],
  );

  const { data: formatsData } = useQuery({
    queryKey: ['messenger', 'push-formats'],
    queryFn: coreApi.listPushFormats,
  });
  const pushFormats = formatsData?.formats ?? [];
  const formatMap = useMemo(
    () => new Map(pushFormats.map((f) => [f.key, f])),
    [pushFormats],
  );

  const { data: endpointsData, isLoading } = useQuery({
    queryKey: ['messenger', 'push-endpoints'],
    queryFn: coreApi.listPushEndpoints,
  });
  const endpoints = endpointsData?.endpoints ?? [];

  const toggleEnabledMut = useMutation({
    mutationFn: (ep: PushEndpoint) =>
      coreApi.updatePushEndpoint(ep.id, {
        name: ep.name,
        slug: ep.slug,
        payload_format: ep.payload_format || 'standard',
        target_mode: ep.target_mode,
        target_channel_ids: ep.target_channel_ids,
        enabled: !ep.enabled,
      }),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['messenger', 'push-endpoints'] });
      showToast(res.endpoint.enabled ? '推送终结点已启用' : '推送终结点已停用');
    },
    onError: (err: Error) => showToast(`操作失败：${err.message}`, 'error'),
  });

  const deleteMut = useMutation({
    mutationFn: (id: number) => coreApi.deletePushEndpoint(id),
    onSuccess: (_, id) => {
      setEditing((cur) => (cur && cur !== 'new' && cur.id === id ? null : cur));
      void qc.invalidateQueries({ queryKey: ['messenger', 'push-endpoints'] });
      void qc.invalidateQueries({ queryKey: ['auth', 'api-keys', 'schema'] });
      showToast('推送终结点已删除');
    },
    onError: (err: Error) => showToast(`删除失败：${err.message}`, 'error'),
  });

  const copyText = async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedId(key);
      setTimeout(() => setCopiedId(''), 1500);
      showToast('已复制到剪贴板');
    } catch {
      showToast('复制失败，请手动复制', 'error');
    }
  };

  const editingId = editing && editing !== 'new' ? editing.id : null;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="text-xs text-zinc-500">
          鉴权复用全局 API Key，支持 Bearer Token 或 <code className="yd-code">?key=</code> 参数。
        </p>
        <div className="flex items-center gap-2 shrink-0">
          <Link to="/settings?tab=api-keys" className="yd-btn-secondary">
            <KeyRound className="h-3.5 w-3.5" />
            API Keys
          </Link>
          <button
            type="button"
            onClick={() => setEditing((cur) => (cur === 'new' ? null : 'new'))}
            className="yd-btn-primary"
          >
            {editing === 'new' ? (
              <>
                <ChevronUp className="h-3.5 w-3.5" />
                收起新建
              </>
            ) : (
              <>
                <Plus className="h-3.5 w-3.5" />
                新建终结点
              </>
            )}
          </button>
        </div>
      </div>

      {/* Inline Create Card (above list, matching APIKeysPanel) */}
      {editing === 'new' && (
        <div className="yd-card border-sky-200/90 shadow-[0_4px_16px_rgba(14,165,233,0.06)] p-4 sm:p-5">
          <PushEndpointForm
            key="new"
            userID={user?.id ?? 0}
            outboundChannels={outboundChannels}
            formats={pushFormats}
            initial={null}
            onClose={() => setEditing(null)}
            onSaved={() => {
              setEditing(null);
              void qc.invalidateQueries({ queryKey: ['messenger', 'push-endpoints'] });
              void qc.invalidateQueries({ queryKey: ['auth', 'api-keys', 'schema'] });
              showToast('推送终结点已创建');
            }}
          />
        </div>
      )}

      {isLoading ? (
        <LoadingState label="正在加载模块..." variant="section" />
      ) : endpoints.length === 0 ? (
        <div className="yd-empty p-10 text-xs">
          暂无推送终结点。创建后可配合 <code className="yd-code">messenger:push</code> 权限密钥调用。
        </div>
      ) : (
        <div className="space-y-3">
          {endpoints.map((ep) => {
            const isEditingThis = editingId === ep.id;
            const fmt = formatMap.get(ep.payload_format || 'standard');
            const isCompat = Boolean(ep.payload_format && ep.payload_format !== 'standard');
            const exampleJSON = fmt?.example_json || '{"title":"通知","content":"Hello from YukiDeck"}';
            const curlSnippet = isCompat
              ? `curl -X POST "${ep.push_url}?key=YOUR_API_KEY" -H "Content-Type: application/json" -d '${exampleJSON}'`
              : `curl -X POST "${ep.push_url}" -H "Authorization: Bearer YOUR_API_KEY" -H "Content-Type: application/json" -d '${exampleJSON}'`;
            const queryTemplate =
              fmt?.supports_get === false
                ? `${ep.push_url}?key=YOUR_API_KEY`
                : `${ep.push_url}?key=YOUR_API_KEY&title=通知&content=Hello`;
            const targetSummary =
              ep.target_mode === 'default'
                ? '默认出站渠道'
                : ep.target_channel_ids
                    .map((id) => channelNameMap.get(id) ?? `渠道 #${id}`)
                    .join('、') || '指定渠道';
            const lastCalled = formatPushTime(ep.last_called_at);

            return (
              <div
                key={ep.id}
                className={`yd-card overflow-hidden transition-all ${
                  isEditingThis
                    ? 'border-sky-200/90 shadow-[0_4px_16px_rgba(14,165,233,0.06)]'
                    : ''
                }`}
              >
                <div className={`p-4 space-y-3 transition-colors ${isEditingThis ? 'bg-sky-50/30' : ''}`}>
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-[13.5px] font-medium text-zinc-900 mr-0.5">
                          {ep.name}
                        </span>
                        {ep.enabled ? (
                          <span className="yd-badge yd-badge-emerald">启用中</span>
                        ) : (
                          <span className="yd-badge yd-badge-amber">已停用</span>
                        )}
                        {isCompat && (
                          <span className="yd-badge yd-badge-sky">
                            <Webhook className="h-3 w-3" />
                            {fmt?.display_name ?? ep.payload_format}
                          </span>
                        )}
                      </div>
                      <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-zinc-400">
                        <span className="truncate max-w-full">
                          目标：<span className="text-zinc-600">{targetSummary}</span>
                        </span>
                        {lastCalled && (
                          <span className="inline-flex items-center gap-1 tabular-nums">
                            <Clock className="h-3 w-3 text-zinc-300" />
                            <span>最近调用：</span>
                            <span className="font-mono text-zinc-500">{lastCalled}</span>
                          </span>
                        )}
                      </div>
                    </div>

                    <div className="flex items-center gap-1 shrink-0">
                      <button
                        type="button"
                        onClick={() => setEditing(isEditingThis ? null : ep)}
                        className={
                          isEditingThis
                            ? 'inline-flex items-center gap-1 rounded-lg border border-sky-200 bg-sky-50 px-2.5 py-1.5 text-xs font-medium text-sky-700 transition-colors hover:bg-sky-100/70'
                            : 'yd-btn-secondary px-2.5 py-1.5 text-xs'
                        }
                      >
                        {isEditingThis ? (
                          <>
                            <ChevronUp className="h-3.5 w-3.5" />
                            收起
                          </>
                        ) : (
                          '编辑'
                        )}
                      </button>
                      <Tooltip content={ep.enabled ? '停用' : '启用'}>
                        <button
                          type="button"
                          disabled={toggleEnabledMut.isPending}
                          onClick={() => toggleEnabledMut.mutate(ep)}
                          className="yd-btn-icon"
                          aria-label={ep.enabled ? '停用' : '启用'}
                        >
                          {ep.enabled ? (
                            <Pause className="h-3.5 w-3.5" />
                          ) : (
                            <Play className="h-3.5 w-3.5" />
                          )}
                        </button>
                      </Tooltip>
                      <Tooltip content="删除">
                        <button
                          type="button"
                          onClick={() => {
                            if (window.confirm(`确定删除推送终结点「${ep.name}」吗？`)) {
                              deleteMut.mutate(ep.id);
                            }
                          }}
                          className="yd-btn-danger-icon"
                          aria-label="删除"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </Tooltip>
                    </div>
                  </div>

                  <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2 rounded-lg bg-[#f7f9fc] border border-zinc-200/70 px-3 py-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <span className="rounded bg-white border border-zinc-200/80 px-1.5 py-0.5 font-mono text-[10px] font-medium text-zinc-500 shrink-0">
                        {fmt?.supports_get === false ? 'POST' : 'GET / POST'}
                      </span>
                      <span className="font-mono text-xs text-zinc-600 break-all select-all">
                        {ep.push_url}
                      </span>
                    </div>
                    <div className="flex items-center justify-end sm:justify-start gap-1 shrink-0 pt-1.5 border-t border-zinc-200/60 sm:pt-0 sm:border-0">
                      <button
                        type="button"
                        onClick={() => void copyText(`url-${ep.id}`, ep.push_url)}
                        className="yd-btn-ghost py-1 px-2 text-[11px]"
                      >
                        {copiedId === `url-${ep.id}` ? (
                          <Check className="h-3 w-3 text-emerald-500" />
                        ) : (
                          <Copy className="h-3 w-3" />
                        )}
                        路径
                      </button>
                      <Tooltip
                        content={
                          fmt?.supports_get === false
                            ? '复制带 ?key= 的直填 Webhook URL'
                            : '复制带 ?key= 的 GET 请求模板'
                        }
                      >
                        <button
                          type="button"
                          onClick={() => void copyText(`query-${ep.id}`, queryTemplate)}
                          className="yd-btn-ghost py-1 px-2 text-[11px]"
                        >
                          {copiedId === `query-${ep.id}` ? (
                            <Check className="h-3 w-3 text-emerald-500" />
                          ) : (
                            <Copy className="h-3 w-3" />
                          )}
                          ?key
                        </button>
                      </Tooltip>
                      <button
                        type="button"
                        onClick={() => void copyText(`curl-${ep.id}`, curlSnippet)}
                        className="yd-btn-ghost py-1 px-2 text-[11px]"
                      >
                        {copiedId === `curl-${ep.id}` ? (
                          <Check className="h-3 w-3 text-emerald-500" />
                        ) : (
                          <Copy className="h-3 w-3" />
                        )}
                        curl
                      </button>
                    </div>
                  </div>
                </div>

                {/* Inline Edit Panel (attached directly beneath the card) */}
                {isEditingThis && (
                  <div className="border-t border-zinc-200/75 bg-[#fbfcfe] p-4 sm:p-5">
                    <PushEndpointForm
                      key={ep.id}
                      inline
                      userID={user?.id ?? 0}
                      outboundChannels={outboundChannels}
                      formats={pushFormats}
                      initial={ep}
                      onClose={() => setEditing(null)}
                      onSaved={() => {
                        setEditing(null);
                        void qc.invalidateQueries({ queryKey: ['messenger', 'push-endpoints'] });
                        void qc.invalidateQueries({ queryKey: ['auth', 'api-keys', 'schema'] });
                        showToast('推送终结点已保存');
                      }}
                    />
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

function PushEndpointForm({
  inline = false,
  userID,
  outboundChannels,
  formats,
  initial,
  onClose,
  onSaved,
}: {
  inline?: boolean;
  userID: number;
  outboundChannels: Channel[];
  formats: PushFormatInfo[];
  initial: PushEndpoint | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [name, setName] = useState(initial?.name ?? '');
  const [slug, setSlug] = useState(initial?.slug ?? '');
  const [payloadFormat, setPayloadFormat] = useState(initial?.payload_format || 'standard');
  const [compatOpen, setCompatOpen] = useState(
    Boolean(initial?.payload_format && initial.payload_format !== 'standard'),
  );
  const [targetMode, setTargetMode] = useState<'default' | 'selected'>(initial?.target_mode ?? 'default');
  const [selectedIDs, setSelectedIDs] = useState<number[]>(initial?.target_channel_ids ?? []);
  const [enabled, setEnabled] = useState(initial?.enabled ?? true);
  const [copiedExample, setCopiedExample] = useState(false);
  const [error, setError] = useState('');

  const availableFormats: PushFormatInfo[] =
    formats.length > 0
      ? formats
      : [
          {
            key: 'standard',
            display_name: '标准格式',
            description: 'YukiDeck 原生协议，支持 GET Query 与 POST 扁平 JSON / Form / 纯文本',
            example_json: '{"title":"通知","content":"Hello from YukiDeck"}',
            supports_get: true,
          },
        ];

  const selectedFormat = availableFormats.find((f) => f.key === payloadFormat) ?? availableFormats[0];
  const isCompatFormat = payloadFormat !== 'standard';
  const formattedExample = useMemo(
    () => prettyJSON(selectedFormat?.example_json),
    [selectedFormat?.example_json],
  );

  const saveMut = useMutation({
    mutationFn: (payload: UpsertPushEndpointPayload) =>
      initial ? coreApi.updatePushEndpoint(initial.id, payload) : coreApi.createPushEndpoint(payload),
    onSuccess: onSaved,
    onError: (err: Error) => setError(err.message),
  });

  const toggleID = (id: number) => {
    setSelectedIDs((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    if (targetMode === 'selected' && selectedIDs.length === 0) {
      setError('选择指定渠道模式时，请至少勾选一个出站渠道');
      return;
    }
    saveMut.mutate({
      name: name.trim(),
      slug: slug.trim().toLowerCase(),
      payload_format: payloadFormat,
      target_mode: targetMode,
      target_channel_ids: targetMode === 'selected' ? selectedIDs : [],
      enabled,
    });
  };

  return (
    <form onSubmit={handleSubmit} className="space-y-5">
      {!inline && (
        <div className="flex items-center justify-between pb-2 border-b border-zinc-100">
          <h3 className="text-sm font-medium text-zinc-800">新建推送终结点</h3>
          <button type="button" onClick={onClose} className="yd-btn-icon" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>
      )}

      {error && <div className="yd-notice-error">{error}</div>}

      {/* Section 1: Basic Info */}
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        <label className="block space-y-1.5">
          <span className="yd-label">名称</span>
          <input
            required
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="例如：服务器告警 / NAS 备份"
            className="yd-input"
          />
        </label>

        <label className="block space-y-1.5">
          <span className="yd-label">路径标识 (slug)</span>
          <div className="flex items-stretch rounded-lg border border-zinc-200/90 bg-white overflow-hidden transition-colors hover:border-zinc-300/90 focus-within:border-sky-300 focus-within:ring-2 focus-within:ring-sky-500/12">
            <span className="inline-flex items-center bg-[#f8fafc] border-r border-zinc-200/80 px-2.5 font-mono text-xs text-zinc-400 select-none shrink-0">
              /push/{userID || '{uid}'}/
            </span>
            <input
              required
              value={slug}
              onChange={(e) => setSlug(e.target.value.toLowerCase())}
              pattern="^[a-z0-9][a-z0-9_-]{0,63}$"
              placeholder="alert"
              className="w-full min-w-0 bg-transparent px-2.5 py-2 font-mono text-sm text-zinc-800 placeholder:text-zinc-400 focus:outline-none"
            />
          </div>
        </label>
      </div>

      {/* Section 2: Target Routing (StorageSettingsPanel-style selectable cards) */}
      <div className="space-y-2.5">
        <span className="yd-label">转发目标</span>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <label
            className={`cursor-pointer rounded-xl border p-3.5 transition-all ${
              targetMode === 'default'
                ? 'border-sky-300 bg-sky-50/40 ring-1 ring-sky-200/70'
                : 'border-zinc-200/80 bg-white hover:border-zinc-300'
            }`}
          >
            <div className="flex items-center gap-2">
              <input
                type="radio"
                name={`target_mode_${initial?.id ?? 'new'}`}
                checked={targetMode === 'default'}
                onChange={() => setTargetMode('default')}
              />
              <span className="text-[13px] font-medium text-zinc-800">默认出站渠道</span>
            </div>
            <p className="text-xs text-zinc-500 mt-1.5 leading-relaxed">
              自动转发到「消息渠道」中设为默认的出站渠道。
            </p>
          </label>

          <label
            className={`cursor-pointer rounded-xl border p-3.5 transition-all ${
              targetMode === 'selected'
                ? 'border-sky-300 bg-sky-50/40 ring-1 ring-sky-200/70'
                : 'border-zinc-200/80 bg-white hover:border-zinc-300'
            }`}
          >
            <div className="flex items-center gap-2">
              <input
                type="radio"
                name={`target_mode_${initial?.id ?? 'new'}`}
                checked={targetMode === 'selected'}
                onChange={() => setTargetMode('selected')}
              />
              <span className="text-[13px] font-medium text-zinc-800">指定渠道</span>
            </div>
            <p className="text-xs text-zinc-500 mt-1.5 leading-relaxed">
              按需勾选 1 个或多个具备发送能力的渠道进行扇出。
            </p>
          </label>
        </div>

        {targetMode === 'selected' && (
          <div className="rounded-xl border border-zinc-200/75 bg-[#f8fafc] p-3 space-y-2">
            <div className="text-[11px] font-medium text-zinc-500">
              选择目标出站渠道（已选 {selectedIDs.length} 项）
            </div>
            {outboundChannels.length === 0 ? (
              <div className="text-xs text-zinc-400 py-1">暂无可用发送渠道，请先在「消息渠道」中添加。</div>
            ) : (
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2">
                {outboundChannels.map((ch) => {
                  const checked = selectedIDs.includes(ch.id);
                  return (
                    <label
                      key={ch.id}
                      className={`flex items-center gap-2 rounded-lg border px-2.5 py-2 text-xs cursor-pointer transition-colors ${
                        checked
                          ? 'border-sky-200 bg-sky-50/50 text-sky-900'
                          : 'border-zinc-200/75 bg-white text-zinc-700 hover:border-sky-200'
                      }`}
                    >
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => toggleID(ch.id)}
                      />
                      <span className="font-medium truncate">{ch.name}</span>
                      <span className="ml-auto font-mono text-[10px] text-zinc-400 shrink-0">
                        {ch.type}
                      </span>
                    </label>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </div>

      {/* Section 3: Collapsible Compatibility Protocol Picker */}
      <div className="rounded-xl border border-zinc-200/80 bg-white overflow-hidden">
        <button
          type="button"
          onClick={() => setCompatOpen((v) => !v)}
          className="w-full flex items-center justify-between gap-3 px-3.5 py-3 text-left hover:bg-[#f8fafc]/80 transition-colors"
        >
          <div className="flex items-center gap-2.5 min-w-0">
            <div
              className={`h-7 w-7 rounded-lg flex items-center justify-center shrink-0 transition-colors ${
                isCompatFormat ? 'bg-sky-50 text-sky-600' : 'bg-[#f3f6fa] text-zinc-500'
              }`}
            >
              <Webhook className="h-3.5 w-3.5" />
            </div>
            <div className="min-w-0">
              <div className="text-[13px] font-medium text-zinc-800">兼容性配置</div>
              <div className="text-[11px] text-zinc-400 truncate">
                将终结点切换为飞书、钉钉、企业微信、Discord 或 Slack 原生 Webhook 协议
              </div>
            </div>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <span className={`yd-badge ${isCompatFormat ? 'yd-badge-sky' : 'yd-badge-neutral'}`}>
              {selectedFormat?.display_name ?? payloadFormat}
            </span>
            <ChevronDown
              className={`h-4 w-4 text-zinc-400 transition-transform duration-150 ${
                compatOpen ? 'rotate-180' : ''
              }`}
            />
          </div>
        </button>

        {compatOpen && (
          <div className="border-t border-zinc-100 bg-[#f8fafc]/60 p-3.5 space-y-3">
            <div className="grid grid-cols-2 sm:grid-cols-3 gap-2">
              {availableFormats.map((fmt) => {
                const active = payloadFormat === fmt.key;
                return (
                  <button
                    key={fmt.key}
                    type="button"
                    onClick={() => {
                      setPayloadFormat(fmt.key);
                      setCopiedExample(false);
                    }}
                    className={`flex flex-col items-start gap-1 rounded-xl border px-3 py-2.5 text-left transition-all ${
                      active
                        ? 'border-sky-300 bg-sky-50/50 ring-1 ring-sky-200/70'
                        : 'border-zinc-200/80 bg-white hover:border-zinc-300'
                    }`}
                  >
                    <div className="w-full flex items-center justify-between gap-1.5">
                      <span
                        className={`text-xs font-medium truncate ${
                          active ? 'text-sky-900' : 'text-zinc-800'
                        }`}
                      >
                        {fmt.display_name}
                      </span>
                      <span
                        className={`rounded px-1.5 py-0 font-mono text-[10px] shrink-0 ${
                          active
                            ? 'bg-sky-100/80 text-sky-700'
                            : 'bg-[#f3f6fa] text-zinc-400'
                        }`}
                      >
                        {fmt.supports_get ? 'GET/POST' : 'POST'}
                      </span>
                    </div>
                    <span className="font-mono text-[10px] text-zinc-400">{fmt.key}</span>
                  </button>
                );
              })}
            </div>

            {selectedFormat && (
              <div className="rounded-lg border border-zinc-200/75 bg-white p-3 space-y-2">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs text-zinc-500">{selectedFormat.description}</span>
                  {formattedExample && (
                    <button
                      type="button"
                      onClick={async () => {
                        await navigator.clipboard.writeText(formattedExample);
                        setCopiedExample(true);
                        setTimeout(() => setCopiedExample(false), 1500);
                      }}
                      className="yd-btn-ghost py-0.5 px-2 text-[11px] shrink-0"
                    >
                      {copiedExample ? (
                        <Check className="h-3 w-3 text-emerald-500" />
                      ) : (
                        <Copy className="h-3 w-3" />
                      )}
                      {copiedExample ? '已复制' : '复制示例'}
                    </button>
                  )}
                </div>
                {formattedExample && (
                  <pre className="rounded-lg border border-zinc-200/65 bg-[#f8fafc] px-3 py-2 font-mono text-[11px] leading-relaxed text-zinc-600 overflow-x-auto">
                    {formattedExample}
                  </pre>
                )}
              </div>
            )}
          </div>
        )}
      </div>

      {/* Footer (matching APIKeysPanel + GeneralSettingsPanel switch) */}
      <div className="flex flex-wrap items-center justify-between gap-3 pt-3 border-t border-zinc-200/70">
        <label className="inline-flex items-center gap-2.5 text-xs text-zinc-700 cursor-pointer select-none">
          <button
            type="button"
            role="switch"
            aria-checked={enabled}
            aria-label="启用该终结点"
            onClick={() => setEnabled((v) => !v)}
            className={`relative inline-flex h-5 w-9 shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 focus:outline-none focus-visible:ring-2 focus-visible:ring-sky-500/40 ${
              enabled ? 'bg-sky-500' : 'bg-zinc-200'
            }`}
          >
            <span
              className={`pointer-events-none inline-block h-4 w-4 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ${
                enabled ? 'translate-x-4' : 'translate-x-0'
              }`}
            />
          </button>
          <span>启用该终结点</span>
        </label>

        <div className="flex items-center gap-2">
          <button type="button" onClick={onClose} className="yd-btn-secondary">
            取消
          </button>
          <button type="submit" disabled={saveMut.isPending} className="yd-btn-primary">
            {saveMut.isPending ? '保存中...' : initial ? '保存更改' : '创建终结点'}
          </button>
        </div>
      </div>
    </form>
  );
}

function InboundCommandsSection({ onOpenChannels }: { onOpenChannels: () => void }) {
  const qc = useQueryClient();
  const { showToast } = useToast();
  const { user } = useAuth();
  const userTimeZone = getActiveUserTimezone();

  const disabledKey = (user?.disabled_modules ?? []).join(',');
  const { data, isLoading } = useQuery({
    queryKey: ['messenger', 'inbound-settings', disabledKey],
    queryFn: coreApi.getInboundSettings,
  });

  const { data: inboundChannelsData } = useQuery({
    queryKey: ['messenger', 'channels', 'inbound'],
    queryFn: () => coreApi.listChannels('inbound'),
  });
  const activeInboundChannels = useMemo(
    () => (inboundChannelsData?.channels ?? []).filter((ch) => ch.enabled && ch.enable_inbound),
    [inboundChannelsData?.channels],
  );

  const [defaultText, setDefaultText] = useState('');
  const [defaultMedia, setDefaultMedia] = useState('');
  const [copiedCmd, setCopiedCmd] = useState('');

  useEffect(() => {
    if (!data) return;
    setDefaultText(data.settings.default_text_module || '');
    setDefaultMedia(data.settings.default_media_module || '');
  }, [data]);

  const textCandidates = data?.text_candidates ?? [];
  const mediaCandidates = data?.media_candidates ?? [];
  const commands = data?.commands ?? [];
  const savedText = data?.settings.default_text_module ?? '';
  const savedMedia = data?.settings.default_media_module ?? '';

  const textOptionSet = useMemo(
    () => new Set(textCandidates.map((c) => c.module_id)),
    [textCandidates],
  );
  const mediaOptionSet = useMemo(
    () => new Set(mediaCandidates.map((c) => c.module_id)),
    [mediaCandidates],
  );

  const textUnavailable = Boolean(savedText) && !textOptionSet.has(savedText);
  const mediaUnavailable = Boolean(savedMedia) && !mediaOptionSet.has(savedMedia);

  const textOptions: SelectOption[] = useMemo(() => {
    const opts: SelectOption[] = [
      { value: '', label: '不启用（静默）' },
      ...textCandidates.map((c) => ({
        value: c.module_id,
        label: c.module_name,
      })),
    ];
    if (defaultText && !textOptionSet.has(defaultText)) {
      opts.push({
        value: defaultText,
        label: `${defaultText}（已停用）`,
      });
    }
    return opts;
  }, [textCandidates, textOptionSet, defaultText]);

  const mediaOptions: SelectOption[] = useMemo(() => {
    const opts: SelectOption[] = [
      { value: '', label: '不启用（静默）' },
      ...mediaCandidates.map((c) => ({
        value: c.module_id,
        label: c.module_name,
      })),
    ];
    if (defaultMedia && !mediaOptionSet.has(defaultMedia)) {
      opts.push({
        value: defaultMedia,
        label: `${defaultMedia}（已停用）`,
      });
    }
    return opts;
  }, [mediaCandidates, mediaOptionSet, defaultMedia]);

  const isDirty = defaultText !== savedText || defaultMedia !== savedMedia;
  const hasInvalidSelection =
    (Boolean(defaultText) && !textOptionSet.has(defaultText)) ||
    (Boolean(defaultMedia) && !mediaOptionSet.has(defaultMedia));

  const saveMut = useMutation({
    mutationFn: () =>
      coreApi.updateInboundSettings({
        default_text_module: defaultText,
        default_media_module: defaultMedia,
      }),
    onSuccess: (updated) => {
      qc.setQueryData(['messenger', 'inbound-settings', disabledKey], updated);
      showToast('指令交互配置已保存');
    },
    onError: (err: Error) => showToast(`保存失败：${err.message}`, 'error'),
  });

  const handleCopyCommand = async (cmd: string) => {
    try {
      await navigator.clipboard.writeText(`/${cmd}`);
      setCopiedCmd(cmd);
      setTimeout(() => setCopiedCmd(''), 1500);
      showToast(`已复制 /${cmd}`);
    } catch {
      showToast('复制失败，请手动复制', 'error');
    }
  };

  if (isLoading) {
    return <LoadingState label="正在加载指令交互配置..." variant="section" />;
  }

  const updatedLabel = data?.settings.updated_at
    ? formatDateTimeInTimezone(data.settings.updated_at, userTimeZone)
    : '';

  return (
    <div className="space-y-4">
      {/* Default Routing Config Card */}
      <form
        onSubmit={(e) => {
          e.preventDefault();
          saveMut.mutate();
        }}
        className="yd-card p-4 sm:p-5 space-y-4"
      >
        <div className="flex flex-wrap items-center justify-between gap-2 pb-3 border-b border-zinc-200/70">
          <div className="flex items-center gap-1.5">
            <h3 className="text-sm font-medium text-zinc-900">缺省路由</h3>
            <InfoTooltip
              ariaLabel="缺省路由说明"
              content="设置不带 / 发送时的默认去向。默认均不选择，非指令消息与媒体保持静默；若所选模块已停用，运行时自动静默。"
            />
          </div>

          <div className="flex items-center gap-2.5">
            {updatedLabel && (
              <span className="inline-flex items-center gap-1 text-[11px] text-zinc-400 tabular-nums">
                <Clock className="h-3 w-3 text-zinc-300" />
                <span className="font-mono text-zinc-500">{updatedLabel}</span>
              </span>
            )}
            {activeInboundChannels.length > 0 ? (
              <span className="yd-badge yd-badge-emerald">
                <ArrowDownLeft className="h-3 w-3" />
                {activeInboundChannels.length} 个接收渠道
              </span>
            ) : (
              <button
                type="button"
                onClick={onOpenChannels}
                className="yd-btn-secondary text-xs"
              >
                <ArrowDownLeft className="h-3.5 w-3.5" />
                开启接收渠道
              </button>
            )}
          </div>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          <div className="rounded-xl border border-zinc-200/80 bg-[#f8fafc]/60 p-3.5 space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 min-w-0">
                <MessageSquareText className="h-3.5 w-3.5 text-sky-600 shrink-0" />
                <span className="text-[13px] font-medium text-zinc-800">消息缺省模块</span>
                <InfoTooltip
                  ariaLabel="消息缺省模块说明"
                  content="发送不带 / 的纯文本消息时的默认路由目标，不选则静默。"
                />
              </div>
              {textUnavailable && (
                <span className="yd-badge yd-badge-amber shrink-0">已停用</span>
              )}
            </div>

            <Select
              value={defaultText}
              onChange={setDefaultText}
              options={textOptions}
              size="md"
              ariaLabel="消息缺省模块"
              className="w-full"
            />
          </div>

          <div className="rounded-xl border border-zinc-200/80 bg-[#f8fafc]/60 p-3.5 space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 min-w-0">
                <Image className="h-3.5 w-3.5 text-sky-600 shrink-0" />
                <span className="text-[13px] font-medium text-zinc-800">媒体缺省模块</span>
                <InfoTooltip
                  ariaLabel="媒体缺省模块说明"
                  content="直接发送图片等媒体附件时的默认路由目标，不选则静默。"
                />
              </div>
              {mediaUnavailable && (
                <span className="yd-badge yd-badge-amber shrink-0">已停用</span>
              )}
            </div>

            <Select
              value={defaultMedia}
              onChange={setDefaultMedia}
              options={mediaOptions}
              size="md"
              ariaLabel="媒体缺省模块"
              className="w-full"
            />
          </div>
        </div>

        <div className="flex items-center justify-end gap-2 pt-3 border-t border-zinc-200/70">
          {isDirty && (
            <button
              type="button"
              onClick={() => {
                setDefaultText(savedText);
                setDefaultMedia(savedMedia);
              }}
              className="yd-btn-secondary"
            >
              重置
            </button>
          )}
          <button
            type="submit"
            disabled={saveMut.isPending || !isDirty || hasInvalidSelection}
            className="yd-btn-primary"
          >
            {saveMut.isPending ? '保存中...' : '保存配置'}
          </button>
        </div>
      </form>

      {/* Available Commands Reference */}
      <div className="yd-card overflow-hidden">
        <div className="px-4 py-3 border-b border-zinc-100 flex items-center gap-2">
          <Terminal className="h-4 w-4 text-sky-600" />
          <h3 className="text-sm font-medium text-zinc-900">可用指令</h3>
          <span className="yd-badge yd-badge-neutral">{commands.length}</span>
          <InfoTooltip
            ariaLabel="可用指令说明"
            content="按当前已启用模块动态生成，与在 IM 中发送 /help 返回的菜单一致。"
          />
        </div>

        {commands.length === 0 ? (
          <div className="p-8 text-center text-xs text-zinc-400">暂无可用指令</div>
        ) : (
          <div className="divide-y divide-zinc-100">
            {commands.map((cmd) => (
              <div
                key={cmd.command}
                className="px-4 py-2.5 flex flex-wrap items-center justify-between gap-3 hover:bg-[#f8fafc]/70 transition-colors"
              >
                <div className="min-w-0 flex flex-wrap items-center gap-2">
                  <code className="yd-code font-semibold text-sky-700">/{cmd.command}</code>
                  <span
                    className={`yd-badge ${
                      cmd.module_id === 'core' ? 'yd-badge-neutral' : 'yd-badge-sky'
                    }`}
                  >
                    {cmd.module_name}
                  </span>
                  <span className="font-mono text-[11px] text-zinc-500">{cmd.usage}</span>
                  <InfoTooltip ariaLabel={`/${cmd.command} 说明`} content={cmd.description} />
                </div>

                <button
                  type="button"
                  onClick={() => handleCopyCommand(cmd.command)}
                  className="yd-btn-ghost py-1 px-2 text-xs shrink-0"
                >
                  {copiedCmd === cmd.command ? (
                    <Check className="h-3.5 w-3.5 text-emerald-500" />
                  ) : (
                    <Copy className="h-3.5 w-3.5" />
                  )}
                  {copiedCmd === cmd.command ? '已复制' : '复制'}
                </button>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

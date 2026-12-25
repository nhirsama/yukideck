import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Check, Copy, Download, KeyRound, RefreshCw, RotateCcw, Trash2, X } from 'lucide-react';
import { coreApi, type APIKey } from '@/core/api';
import type { NodeSummaryView } from './api';
import { buildInstallCommand, formatBytes, UNINSTALL_COMMAND } from './format';

const MIRROR_STORAGE_KEY = 'yukideck_probe_gh_mirror';

export function findDedicatedNodeKeys(keys: APIKey[], nodeId: string): APIKey[] {
  return keys.filter(
    (k) =>
      k.policies.length === 1 &&
      k.policies[0].permission === 'probe:report' &&
      k.policies[0].resources.length === 1 &&
      k.policies[0].resources[0] === nodeId,
  );
}

interface NodeFormModalProps {
  open: boolean;
  mode: 'create' | 'edit';
  initial?: NodeSummaryView & {
    custom_region?: string;
  };
  submitting: boolean;
  error?: string;
  onClose: () => void;
  onSubmit: (values: {
    name: string;
    custom_region: string;
    autoCreateKey: boolean;
  }) => void;
}

export function NodeFormModal({
  open,
  mode,
  initial,
  submitting,
  error,
  onClose,
  onSubmit,
}: NodeFormModalProps) {
  const [name, setName] = useState('');
  const [region, setRegion] = useState('');
  const [autoCreateKey, setAutoCreateKey] = useState(true);

  useEffect(() => {
    if (!open) return;
    if (mode === 'edit' && initial) {
      setName(initial.name);
      setRegion(initial.custom_region ?? (initial.location.is_custom ? initial.location.region : ''));
    } else {
      setName('');
      setRegion('');
      setAutoCreateKey(true);
    }
  }, [open, mode, initial]);

  if (!open) return null;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-zinc-900/35 p-4 backdrop-blur-[1px] yd-fade-in"
      onClick={onClose}
    >
      <div
        className="w-full max-w-md rounded-2xl border border-zinc-200/80 bg-white p-5 shadow-xl yd-modal-in"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between">
          <h3 className="text-base font-semibold text-zinc-800">
            {mode === 'create' ? '新建节点' : '编辑节点信息'}
          </h3>
          <button type="button" onClick={onClose} className="yd-btn-icon" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>

        <form
          className="mt-4 space-y-3.5"
          onSubmit={(e) => {
            e.preventDefault();
            onSubmit({
              name: name.trim(),
              custom_region: region.trim(),
              autoCreateKey,
            });
          }}
        >
          <div>
            <label className="yd-label block mb-1">节点名称</label>
            <input
              type="text"
              required
              autoFocus
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="例如 香港主力机 / 家里 NAS"
              className="yd-input"
            />
          </div>

          {mode === 'create' ? (
            <label className="flex items-center gap-2 text-xs text-zinc-600 cursor-pointer pt-0.5">
              <input
                type="checkbox"
                checked={autoCreateKey}
                onChange={(e) => setAutoCreateKey(e.target.checked)}
              />
              <span>自动生成该节点专属 API Key 并填入安装命令</span>
            </label>
          ) : (
            <div>
              <label className="yd-label block mb-1">自定义地区（可选）</label>
              <input
                type="text"
                value={region}
                onChange={(e) => setRegion(e.target.value)}
                placeholder="留空则自动根据公网 IP 解析"
                className="yd-input"
              />
            </div>
          )}

          {error && <div className="yd-notice-error">{error}</div>}

          <div className="flex justify-end gap-2 pt-2">
            <button type="button" onClick={onClose} className="yd-btn-secondary">
              取消
            </button>
            <button type="submit" disabled={submitting} className="yd-btn-primary">
              {submitting ? '保存中…' : mode === 'create' ? '创建并安装' : '保存更改'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

interface TrafficModalProps {
  open: boolean;
  node?: NodeSummaryView;
  submitting: boolean;
  error?: string;
  onClose: () => void;
  onSubmit: (rxBytes: number, txBytes: number) => void;
}

export function TrafficCalibrationModal({
  open,
  node,
  submitting,
  error,
  onClose,
  onSubmit,
}: TrafficModalProps) {
  const [rxGiB, setRxGiB] = useState('0');
  const [txGiB, setTxGiB] = useState('0');

  useEffect(() => {
    if (!open || !node) return;
    setRxGiB((node.stats.total_rx_bytes / 1024 ** 3).toFixed(2));
    setTxGiB((node.stats.total_tx_bytes / 1024 ** 3).toFixed(2));
  }, [open, node]);

  if (!open || !node) return null;

  const handleApply = (e: React.FormEvent) => {
    e.preventDefault();
    const rx = Math.max(0, Number(rxGiB) || 0);
    const tx = Math.max(0, Number(txGiB) || 0);
    onSubmit(Math.round(rx * 1024 ** 3), Math.round(tx * 1024 ** 3));
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-zinc-900/35 p-4 backdrop-blur-[1px] yd-fade-in"
      onClick={onClose}
    >
      <div
        className="w-full max-w-md rounded-2xl border border-zinc-200/80 bg-white p-5 shadow-xl yd-modal-in"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between">
          <h3 className="text-base font-semibold text-zinc-800">
            流量校准 / 清零 · {node.name}
          </h3>
          <button type="button" onClick={onClose} className="yd-btn-icon" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>

        <p className="mt-2 text-xs text-zinc-500 leading-relaxed">
          当前累计：下行 <span className="font-mono text-zinc-700">{formatBytes(node.stats.total_rx_bytes)}</span> · 上行{' '}
          <span className="font-mono text-zinc-700">{formatBytes(node.stats.total_tx_bytes)}</span>。
          校准或清零后会自动保持当前内核计数锚点，仅累加此刻之后的真实流量增量。
        </p>

        <form className="mt-4 space-y-3.5" onSubmit={handleApply}>
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="yd-label block mb-1">累计下行基数（GiB）</label>
              <input
                type="number"
                step="0.01"
                min="0"
                value={rxGiB}
                onChange={(e) => setRxGiB(e.target.value)}
                className="yd-input font-mono"
              />
            </div>
            <div>
              <label className="yd-label block mb-1">累计上行基数（GiB）</label>
              <input
                type="number"
                step="0.01"
                min="0"
                value={txGiB}
                onChange={(e) => setTxGiB(e.target.value)}
                className="yd-input font-mono"
              />
            </div>
          </div>

          {error && <div className="yd-notice-error">{error}</div>}

          <div className="flex items-center justify-between pt-2">
            <button
              type="button"
              disabled={submitting}
              onClick={() => onSubmit(0, 0)}
              className="yd-btn-secondary text-red-600 hover:border-red-200 hover:bg-red-50 hover:text-red-700"
            >
              <RotateCcw className="h-3.5 w-3.5" />
              一键清零
            </button>
            <div className="flex gap-2">
              <button type="button" onClick={onClose} className="yd-btn-secondary">
                取消
              </button>
              <button type="submit" disabled={submitting} className="yd-btn-primary">
                {submitting ? '更新中…' : '应用基数'}
              </button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}

interface InstallModalProps {
  open: boolean;
  nodeId: string;
  nodeName: string;
  initialToken?: string;
  onClose: () => void;
}

export function InstallProbeModal({
  open,
  nodeId,
  nodeName,
  initialToken,
  onClose,
}: InstallModalProps) {
  const qc = useQueryClient();
  const [token, setToken] = useState('');
  const [tokenFresh, setTokenFresh] = useState(false);
  const [manualInput, setManualInput] = useState(false);
  const [intervalSecs, setIntervalSecs] = useState(3);
  const [iface, setIface] = useState('');
  const [mirror, setMirror] = useState(() => {
    try {
      return localStorage.getItem(MIRROR_STORAGE_KEY) || '';
    } catch {
      return '';
    }
  });
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [keyError, setKeyError] = useState('');

  useEffect(() => {
    if (!open) return;
    setToken(initialToken || '');
    setTokenFresh(Boolean(initialToken));
    setManualInput(false);
    setKeyError('');
    setCopiedKey(null);
  }, [open, nodeId, initialToken]);

  const { data: keysData, isLoading: keysLoading } = useQuery({
    queryKey: ['auth', 'api-keys'],
    queryFn: coreApi.listAPIKeys,
    enabled: open,
  });

  const dedicatedKeys = useMemo(
    () => findDedicatedNodeKeys(keysData?.api_keys ?? [], nodeId),
    [keysData, nodeId],
  );
  const primaryKey = dedicatedKeys[0];

  const createKeyMut = useMutation({
    mutationFn: () =>
      coreApi.createAPIKey({
        name: `探针 · ${nodeName}`,
        enabled: true,
        policies: [{ permission: 'probe:report', resources: [nodeId] }],
      }),
    onSuccess: (res) => {
      setKeyError('');
      setToken(res.plain_key);
      setTokenFresh(true);
      setManualInput(false);
      void qc.invalidateQueries({ queryKey: ['auth', 'api-keys'] });
    },
    onError: (err: Error) => setKeyError(err.message),
  });

  const rotateKeyMut = useMutation({
    mutationFn: (id: number) => coreApi.rotateAPIKey(id),
    onSuccess: (res) => {
      setKeyError('');
      setToken(res.plain_key);
      setTokenFresh(true);
      setManualInput(false);
      void qc.invalidateQueries({ queryKey: ['auth', 'api-keys'] });
    },
    onError: (err: Error) => setKeyError(err.message),
  });

  if (!open) return null;

  const origin =
    (import.meta.env.VITE_API_BASE_URL || '').replace(/\/+$/, '') ||
    (typeof window !== 'undefined' ? window.location.origin : 'https://your-yukideck.example.com');

  const installCmd = buildInstallCommand({
    serverUrl: origin,
    // Dedicated single-node keys auto-infer node_id on server; only attach -n for manually pasted wildcard keys
    nodeId: manualInput && !tokenFresh ? nodeId : undefined,
    apiKey: token,
    intervalSecs,
    iface,
    mirror,
  });

  const handleMirrorChange = (val: string) => {
    setMirror(val);
    try {
      localStorage.setItem(MIRROR_STORAGE_KEY, val.trim());
    } catch {
      // ignore
    }
  };

  const copyText = async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      setTimeout(() => setCopiedKey((cur) => (cur === key ? null : cur)), 1800);
    } catch {
      // ignore
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-zinc-900/35 p-4 backdrop-blur-[1px] yd-fade-in"
      onClick={onClose}
    >
      <div
        className="w-full max-w-2xl max-h-[88vh] overflow-y-auto rounded-2xl border border-zinc-200/80 bg-white p-5 shadow-xl yd-modal-in"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 min-w-0">
            <Download className="h-4 w-4 shrink-0 text-sky-600" />
            <h3 className="truncate text-base font-semibold text-zinc-800">
              安装探针 · {nodeName}
            </h3>
            <span className="yd-code shrink-0 text-[11px]">{nodeId}</span>
          </div>
          <button type="button" onClick={onClose} className="yd-btn-icon" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Token Auto-Linkage Strip */}
        <div className="mt-4 rounded-xl border border-zinc-200/80 bg-[#f8fafc] p-3 space-y-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-xs">
              <KeyRound className="h-3.5 w-3.5 text-sky-600 shrink-0" />
              {tokenFresh && token ? (
                <span className="font-medium text-emerald-700">
                  已自动填入专属密钥（仅本次明文可见）
                </span>
              ) : keysLoading ? (
                <span className="text-zinc-400">正在检查节点关联密钥…</span>
              ) : primaryKey ? (
                <span className="text-zinc-600">
                  已绑定密钥：<span className="font-medium text-zinc-800">{primaryKey.name}</span>{' '}
                  <span className="font-mono text-zinc-400">({primaryKey.key_prefix}…)</span>
                </span>
              ) : (
                <span className="text-zinc-500">该节点尚未生成专属密钥</span>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              {primaryKey ? (
                <button
                  type="button"
                  disabled={rotateKeyMut.isPending}
                  onClick={() => rotateKeyMut.mutate(primaryKey.id)}
                  className="yd-btn-secondary py-1 text-xs"
                >
                  <RefreshCw className={`h-3 w-3 ${rotateKeyMut.isPending ? 'animate-spin' : ''}`} />
                  {rotateKeyMut.isPending ? '轮换中…' : '轮换密钥并填入'}
                </button>
              ) : (
                <button
                  type="button"
                  disabled={createKeyMut.isPending || keysLoading}
                  onClick={() => createKeyMut.mutate()}
                  className="yd-btn-primary py-1 text-xs"
                >
                  <KeyRound className="h-3 w-3" />
                  {createKeyMut.isPending ? '生成中…' : '生成专属密钥并填入'}
                </button>
              )}
              <button
                type="button"
                onClick={() => setManualInput((v) => !v)}
                className="yd-btn-ghost py-1 text-xs"
              >
                {manualInput ? '收起手动输入' : '手动填入密钥'}
              </button>
            </div>
          </div>

          {manualInput && (
            <input
              type="text"
              value={token}
              onChange={(e) => {
                setToken(e.target.value);
                setTokenFresh(false);
              }}
              placeholder="粘贴已有的 ydk_... 密钥（支持通配 * 密钥）"
              className="yd-input-sm w-full font-mono text-xs"
            />
          )}

          {keyError && <div className="yd-notice-error py-1.5 text-xs">{keyError}</div>}
        </div>

        {/* One-Click Install Command */}
        <div className="mt-4">
          <div className="mb-1.5 flex items-center justify-between">
            <span className="text-xs font-medium text-zinc-700">一键安装命令（Linux · systemd / OpenRC）</span>
            <button
              type="button"
              onClick={() => copyText('install', installCmd)}
              className="yd-btn-primary py-1 px-2.5 text-xs"
            >
              {copiedKey === 'install' ? (
                <Check className="h-3.5 w-3.5" />
              ) : (
                <Copy className="h-3.5 w-3.5" />
              )}
              {copiedKey === 'install' ? '已复制' : '复制安装命令'}
            </button>
          </div>
          <pre className="overflow-x-auto whitespace-pre-wrap break-all rounded-xl border border-zinc-200/80 bg-[#f8fafc] p-3 text-xs leading-relaxed text-zinc-700 select-all">
            {installCmd}
          </pre>
        </div>

        {/* Compact Optional Parameters */}
        <div className="mt-4 grid grid-cols-1 gap-2.5 sm:grid-cols-3">
          <div>
            <label className="block mb-1 text-[11px] font-medium text-zinc-500">上报间隔（秒）</label>
            <input
              type="number"
              min={1}
              max={60}
              value={intervalSecs}
              onChange={(e) => setIntervalSecs(Math.max(1, Math.min(60, Number(e.target.value) || 3)))}
              className="yd-input-sm w-full font-mono text-xs"
            />
          </div>
          <div>
            <label className="block mb-1 text-[11px] font-medium text-zinc-500">网卡规则（选填）</label>
            <input
              type="text"
              value={iface}
              onChange={(e) => setIface(e.target.value)}
              placeholder="默认自动，如 eth0 或 -wg0"
              className="yd-input-sm w-full font-mono text-xs"
            />
          </div>
          <div>
            <label className="block mb-1 text-[11px] font-medium text-zinc-500">GitHub 加速前缀（选填）</label>
            <input
              type="text"
              value={mirror}
              onChange={(e) => handleMirrorChange(e.target.value)}
              placeholder="如 https://gh-proxy.com/"
              className="yd-input-sm w-full font-mono text-xs"
            />
          </div>
        </div>

        {/* Uninstall Command */}
        <div className="mt-4 border-t border-zinc-100 pt-3">
          <div className="mb-1 flex items-center justify-between">
            <span className="text-xs font-medium text-zinc-500">卸载命令</span>
            <button
              type="button"
              onClick={() => copyText('uninstall', UNINSTALL_COMMAND)}
              className="yd-btn-ghost py-1 text-xs"
            >
              {copiedKey === 'uninstall' ? (
                <Check className="h-3.5 w-3.5 text-emerald-600" />
              ) : (
                <Copy className="h-3.5 w-3.5" />
              )}
              {copiedKey === 'uninstall' ? '已复制' : '复制'}
            </button>
          </div>
          <pre className="overflow-x-auto rounded-lg border border-zinc-200/70 bg-[#f8fafc] px-3 py-2 text-xs text-zinc-600 select-all">
            {UNINSTALL_COMMAND}
          </pre>
        </div>
      </div>
    </div>
  );
}

interface DeleteNodeModalProps {
  open: boolean;
  node?: NodeSummaryView;
  submitting: boolean;
  error?: string;
  onClose: () => void;
  onConfirm: (revokeKeyIds: number[]) => void;
}

export function DeleteNodeModal({
  open,
  node,
  submitting,
  error,
  onClose,
  onConfirm,
}: DeleteNodeModalProps) {
  const [revokeKeys, setRevokeKeys] = useState(true);

  useEffect(() => {
    if (open) {
      setRevokeKeys(true);
    }
  }, [open, node?.node_id]);

  const { data: keysData } = useQuery({
    queryKey: ['auth', 'api-keys'],
    queryFn: coreApi.listAPIKeys,
    enabled: open && Boolean(node),
  });

  const dedicatedKeys = useMemo(
    () => (node ? findDedicatedNodeKeys(keysData?.api_keys ?? [], node.node_id) : []),
    [keysData, node],
  );

  if (!open || !node) return null;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-zinc-900/35 p-4 backdrop-blur-[1px] yd-fade-in"
      onClick={onClose}
    >
      <div
        className="w-full max-w-md rounded-2xl border border-zinc-200/80 bg-white p-5 shadow-xl yd-modal-in"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 text-red-600">
            <Trash2 className="h-4 w-4" />
            <h3 className="text-base font-semibold text-zinc-800">删除节点</h3>
          </div>
          <button type="button" onClick={onClose} className="yd-btn-icon" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>

        <p className="mt-3 text-sm text-zinc-600 leading-relaxed">
          确认删除节点 <span className="font-semibold text-zinc-800">「{node.name}」</span> 及其全部历史监控数据吗？此操作无法撤销。
        </p>

        {dedicatedKeys.length > 0 && (
          <label className="mt-3.5 flex items-start gap-2 rounded-xl border border-zinc-200/75 bg-[#f8fafc] p-3 text-xs text-zinc-700 cursor-pointer">
            <input
              type="checkbox"
              checked={revokeKeys}
              onChange={(e) => setRevokeKeys(e.target.checked)}
              className="mt-0.5"
            />
            <span>
              同时删除该节点专属 API Key（
              <span className="font-medium">
                {dedicatedKeys.map((k) => `${k.name} (${k.key_prefix}…)`).join('、')}
              </span>
              ）
            </span>
          </label>
        )}

        {error && <div className="mt-3 yd-notice-error">{error}</div>}

        <div className="mt-5 flex justify-end gap-2">
          <button type="button" onClick={onClose} className="yd-btn-secondary">
            取消
          </button>
          <button
            type="button"
            disabled={submitting}
            onClick={() => onConfirm(revokeKeys ? dedicatedKeys.map((k) => k.id) : [])}
            className="inline-flex items-center justify-center gap-1.5 rounded-lg bg-red-500 px-3.5 py-2 text-[13px] font-medium text-white transition-colors hover:bg-red-600 disabled:opacity-45"
          >
            {submitting ? '删除中…' : '确认删除'}
          </button>
        </div>
      </div>
    </div>
  );
}

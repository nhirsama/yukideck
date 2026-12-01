import { useEffect, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  AlertCircle,
  CheckCircle2,
  ExternalLink,
  History,
  Loader2,
  QrCode,
  Trash2,
  Unlink,
  X,
} from 'lucide-react';
import { LoadingState } from '@/components/LoadingState';
import { Select } from '@/components/Select';
import { useToast } from '@/components/Toast';
import { formatDateTimeInTimezone, useUserTimezone } from '@/core/timezone';
import { mijiaApi, type HistoryImportStatus, type StartQRLoginResponse } from './api';

const COUNTRY_OPTIONS = [
  { value: 'cn', label: '中国大陆 (cn)' },
  { value: 'sg', label: '新加坡 (sg)' },
  { value: 'de', label: '欧洲 (de)' },
  { value: 'us', label: '美国 (us)' },
  { value: 'ru', label: '俄罗斯 (ru)' },
];

const POLL_OPTIONS = [
  { value: '60', label: '1 分钟' },
  { value: '120', label: '2 分钟' },
  { value: '300', label: '5 分钟' },
  { value: '600', label: '10 分钟' },
];

const RETENTION_OPTIONS = [
  { value: '14', label: '14 天' },
  { value: '30', label: '30 天' },
  { value: '60', label: '60 天' },
  { value: '90', label: '90 天' },
];

function importStageLabel(st: HistoryImportStatus): string {
  switch (st.stage) {
    case 'devices':
      return '同步设备';
    case 'statistics':
      return '拉取统计';
    case 'events':
      return '拉取事件';
    case 'rolling_up':
      return '归档整理';
    case 'completed':
      return '已完成';
    case 'failed':
      return '同步失败';
    default:
      return '空闲';
  }
}

export default function MijiaSettingsPanel() {
  const qc = useQueryClient();
  const userTZ = useUserTimezone();
  const { showToast } = useToast();

  const { data, isLoading } = useQuery({
    queryKey: ['mijia', 'account'],
    queryFn: () => mijiaApi.getAccount(),
  });
  const acc = data?.account;

  const [country, setCountry] = useState('cn');
  const [pollInterval, setPollInterval] = useState('120');
  const [retentionDays, setRetentionDays] = useState('30');
  const [qrSession, setQrSession] = useState<StartQRLoginResponse | null>(null);
  const [qrRemainSec, setQrRemainSec] = useState(0);
  const [showCompletedBanner, setShowCompletedBanner] = useState(false);
  const [dismissedFailedAt, setDismissedFailedAt] = useState<string | null>(null);
  const [showUnbindModal, setShowUnbindModal] = useState(false);
  const [purgeOnUnbind, setPurgeOnUnbind] = useState(false);

  useEffect(() => {
    if (!acc) return;
    setCountry(acc.country || 'cn');
    setPollInterval(String(acc.poll_interval_seconds || 120));
    setRetentionDays(String(acc.raw_retention_days || 30));
  }, [acc]);

  useEffect(() => {
    if (!qrSession) {
      setQrRemainSec(0);
      return;
    }
    const tick = () => {
      const diff = Math.max(0, Math.floor((new Date(qrSession.expires_at).getTime() - Date.now()) / 1000));
      setQrRemainSec(diff);
    };
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => window.clearInterval(timer);
  }, [qrSession]);

  const { data: qrStatus } = useQuery({
    queryKey: ['mijia', 'qr-status', qrSession?.session_id],
    queryFn: () => mijiaApi.getQRLoginStatus(qrSession!.session_id),
    enabled: Boolean(qrSession?.session_id),
    refetchInterval: (q) => (q.state.data?.status === 'pending' || !q.state.data ? 2000 : false),
  });

  useEffect(() => {
    if (!qrStatus || !qrSession) return;
    if (qrStatus.status === 'success') {
      showToast('小米账号绑定成功');
      setQrSession(null);
      void qc.invalidateQueries({ queryKey: ['mijia'] });
    } else if (qrStatus.status === 'expired' || qrStatus.status === 'failed') {
      showToast(qrStatus.error || '扫码登录失败', 'error');
      setQrSession(null);
    } else if (qrStatus.status === 'cancelled') {
      setQrSession(null);
    }
  }, [qrStatus, qrSession, qc, showToast]);

  const { data: importStatus } = useQuery({
    queryKey: ['mijia', 'history-import'],
    queryFn: () => mijiaApi.getHistoryImportStatus(),
    enabled: Boolean(acc?.bound),
    refetchInterval: (q) => (q.state.data?.running ? 800 : false),
  });

  const prevImportRunningRef = useRef(false);
  useEffect(() => {
    const running = Boolean(importStatus?.running);
    if (prevImportRunningRef.current && !running && importStatus) {
      if (importStatus.stage === 'completed') {
        void qc.invalidateQueries({ queryKey: ['mijia'] });
        showToast(importStatus.message || '历史数据同步完成');
        setShowCompletedBanner(true);
      } else if (importStatus.stage === 'failed') {
        setDismissedFailedAt(null);
        showToast(`历史同步失败：${importStatus.error || '请稍后重试'}`, 'error');
      }
    }
    prevImportRunningRef.current = running;
  }, [importStatus, qc, showToast]);

  useEffect(() => {
    if (!showCompletedBanner) return;
    const timer = window.setTimeout(() => setShowCompletedBanner(false), 4000);
    return () => window.clearTimeout(timer);
  }, [showCompletedBanner]);

  const startQRMutation = useMutation({
    mutationFn: () => mijiaApi.startQRLogin({ country }),
    onSuccess: (res) => setQrSession(res),
    onError: (err: Error) => showToast(err.message || '获取二维码失败', 'error'),
  });

  const cancelQRMutation = useMutation({
    mutationFn: (sid: string) => mijiaApi.cancelQRLogin(sid),
    onSettled: () => setQrSession(null),
  });

  const saveSettingsMutation = useMutation({
    mutationFn: () =>
      mijiaApi.updateSettings({
        poll_interval_seconds: Number(pollInterval),
        raw_retention_days: Number(retentionDays),
      }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['mijia', 'account'] });
      showToast('配置已保存');
    },
    onError: (err: Error) => showToast(`保存失败：${err.message}`, 'error'),
  });

  const startImportMutation = useMutation({
    mutationFn: () => mijiaApi.startHistoryImport(),
    onSuccess: (st) => {
      prevImportRunningRef.current = st.running;
      setDismissedFailedAt(null);
      qc.setQueryData(['mijia', 'history-import'], st);
      setShowCompletedBanner(false);
    },
    onError: (err: Error) => showToast(`启动历史同步失败：${err.message}`, 'error'),
  });

  const unbindMutation = useMutation({
    mutationFn: (purge: boolean) => mijiaApi.unbindAccount(purge),
    onSuccess: (res) => {
      setShowUnbindModal(false);
      setPurgeOnUnbind(false);
      void qc.invalidateQueries({ queryKey: ['mijia'] });
      showToast(res.purged_data ? '已解绑并清空历史数据' : '已解绑（历史数据已保留）');
    },
    onError: (err: Error) => showToast(`解绑失败：${err.message}`, 'error'),
  });

  if (isLoading) {
    return <LoadingState label="正在加载模块..." variant="section" />;
  }

  const importing = Boolean(importStatus?.running || startImportMutation.isPending);
  const failedKey = importStatus?.finished_at || importStatus?.error || 'failed';
  const showImportProgress = Boolean(
    acc?.bound &&
      importStatus &&
      (importStatus.running ||
        (importStatus.stage === 'completed' && showCompletedBanner) ||
        (importStatus.stage === 'failed' && dismissedFailedAt !== failedKey)),
  );
  const clampedPct = Math.max(0, Math.min(100, Math.round(importStatus?.progress_pct ?? 0)));

  return (
    <>
      <div className="yd-card p-4 sm:p-6 space-y-5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold text-zinc-800">米家账号</h2>
            <p className="text-xs text-zinc-500 mt-0.5">只读同步设备状态、用电量与历史统计。</p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {acc?.bound && (
              <>
                <button
                  type="button"
                  disabled={importing}
                  onClick={() => startImportMutation.mutate()}
                  className="yd-btn-secondary"
                >
                  {importing ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <History className="h-3.5 w-3.5" />
                  )}
                  {importing ? '同步历史中...' : '同步历史数据'}
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setPurgeOnUnbind(false);
                    setShowUnbindModal(true);
                  }}
                  className="yd-btn-secondary text-red-600 hover:text-red-700"
                >
                  <Unlink className="h-3.5 w-3.5" />
                  解绑
                </button>
              </>
            )}
          </div>
        </div>

        {/* QR Login Box or Trigger Row */}
        {qrSession ? (
          <div className="yd-panel-subtle p-4 flex flex-col sm:flex-row items-center gap-4">
            <div className="bg-white p-2 rounded-xl border border-zinc-200 shrink-0">
              <img src={qrSession.qr_data_url} alt="小米登录二维码" className="h-40 w-40 object-contain" />
            </div>
            <div className="space-y-2.5 flex-1 min-w-0 text-center sm:text-left">
              <div className="inline-flex items-center gap-1.5 text-xs font-medium text-zinc-800">
                <Loader2 className="h-3.5 w-3.5 animate-spin text-sky-600" />
                <span>米家 App 扫码确认（{qrRemainSec}s）</span>
              </div>
              <div className="flex flex-wrap items-center justify-center sm:justify-start gap-2">
                {qrSession.login_url && (
                  <a
                    href={qrSession.login_url}
                    target="_blank"
                    rel="noreferrer"
                    className="yd-btn-secondary text-xs"
                  >
                    <ExternalLink className="h-3.5 w-3.5" />
                    确认链接
                  </a>
                )}
                <button
                  type="button"
                  onClick={() => cancelQRMutation.mutate(qrSession.session_id)}
                  className="yd-btn-secondary text-xs"
                >
                  <X className="h-3.5 w-3.5" />
                  取消
                </button>
              </div>
            </div>
          </div>
        ) : (
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 items-end">
            <div className="flex flex-col gap-1.5">
              <span className="yd-label block">服务器区域</span>
              <Select
                value={country}
                onChange={setCountry}
                options={COUNTRY_OPTIONS}
                size="md"
                className="w-full"
                ariaLabel="服务器区域"
              />
            </div>

            {acc?.bound && (
              <>
                <div className="flex flex-col gap-1.5">
                  <span className="yd-label block">采点间隔</span>
                  <Select
                    value={pollInterval}
                    onChange={setPollInterval}
                    options={POLL_OPTIONS}
                    size="md"
                    className="w-full"
                    ariaLabel="采点间隔"
                  />
                </div>
                <div className="flex flex-col gap-1.5">
                  <span className="yd-label block">原始点保留（超期小时归档）</span>
                  <Select
                    value={retentionDays}
                    onChange={setRetentionDays}
                    options={RETENTION_OPTIONS}
                    size="md"
                    className="w-full"
                    ariaLabel="原始点保留天数"
                  />
                </div>
              </>
            )}
          </div>
        )}

        {/* Compact Status Summary + Inline Progress (mirrors ScreenTimeSettingsPanel) */}
        {acc && (acc.bound || acc.has_history) && (
          <div className="yd-panel-subtle p-3.5 space-y-2.5">
            <div className="flex flex-wrap items-center gap-x-5 gap-y-1 text-xs text-zinc-500">
              <span>
                状态：
                {acc.status === 'active' ? (
                  <span className="text-emerald-600 font-medium">正常</span>
                ) : acc.status === 'auth_error' ? (
                  <span className="text-red-600 font-medium">登录失效</span>
                ) : acc.status === 'error' ? (
                  <span className="text-amber-600 font-medium">同步异常</span>
                ) : (
                  <span className="text-zinc-700">未绑定（保留历史）</span>
                )}
              </span>
              {acc.xiaomi_uid_masked && (
                <span>
                  账号：<span className="font-mono text-zinc-700">{acc.xiaomi_uid_masked}</span>
                </span>
              )}
              {acc.last_poll_at && (
                <span className="tabular-nums">
                  最近同步：{formatDateTimeInTimezone(acc.last_poll_at, userTZ)}
                </span>
              )}
              <span className="tabular-nums">
                历史归档：
                {acc.history_imported_at ? (
                  <span className="text-zinc-700">
                    {formatDateTimeInTimezone(acc.history_imported_at, userTZ)}
                  </span>
                ) : (
                  <span className="text-zinc-500">未导入</span>
                )}
              </span>
            </div>

            {acc.last_error && (
              <div className="flex items-start gap-1.5 text-xs text-red-600">
                <AlertCircle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
                <span className="break-all">{acc.last_error}</span>
              </div>
            )}

            {showImportProgress && importStatus && (
              <div className="pt-2.5 border-t border-zinc-200/70 space-y-2">
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                  <div className="flex items-center gap-1.5 text-zinc-700 font-medium">
                    {importStatus.running ? (
                      <Loader2 className="h-3.5 w-3.5 animate-spin text-sky-600 shrink-0" />
                    ) : importStatus.stage === 'completed' ? (
                      <CheckCircle2 className="h-3.5 w-3.5 text-emerald-600 shrink-0" />
                    ) : (
                      <AlertCircle className="h-3.5 w-3.5 text-red-600 shrink-0" />
                    )}
                    <span>
                      {importStageLabel(importStatus)}
                      {importStatus.current_device ? ` · ${importStatus.current_device}` : ''}
                    </span>
                  </div>
                  <div className="flex items-center gap-2">
                    <span className="font-mono text-zinc-600 tabular-nums">{clampedPct}%</span>
                    {importStatus.stage === 'failed' && (
                      <button
                        type="button"
                        onClick={() => setDismissedFailedAt(failedKey)}
                        className="text-[11px] text-zinc-400 hover:text-zinc-600"
                      >
                        关闭
                      </button>
                    )}
                  </div>
                </div>
                <div className="h-1.5 w-full rounded-full bg-zinc-200/80 overflow-hidden">
                  <div
                    className={`h-full rounded-full transition-all duration-300 ${
                      importStatus.stage === 'failed'
                        ? 'bg-red-500'
                        : importStatus.stage === 'completed'
                          ? 'bg-emerald-500'
                          : 'bg-sky-500'
                    }`}
                    style={{ width: `${Math.max(importStatus.running ? 4 : 0, clampedPct)}%` }}
                  />
                </div>
                <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 text-[11px] text-zinc-500 tabular-nums">
                  <span className={importStatus.stage === 'failed' ? 'text-red-600 break-all' : ''}>
                    {importStatus.stage === 'failed'
                      ? importStatus.error || importStatus.message
                      : importStatus.message}
                  </span>
                  <span className="font-mono text-zinc-400 shrink-0">
                    统计 {importStatus.rollups_imported} · 事件 {importStatus.samples_imported}
                    {importStatus.earliest_date ? ` · ${importStatus.earliest_date}` : ''}
                  </span>
                </div>
              </div>
            )}
          </div>
        )}

        {/* Footer Actions */}
        {!qrSession && (
          <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={() => startQRMutation.mutate()}
              disabled={startQRMutation.isPending}
              className={acc?.bound ? 'yd-btn-secondary' : 'yd-btn-primary'}
            >
              {startQRMutation.isPending ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <QrCode className="h-3.5 w-3.5" />
              )}
              {acc?.bound ? '重新扫码' : '扫码绑定'}
            </button>
            {acc?.bound && (
              <button
                type="button"
                onClick={() => saveSettingsMutation.mutate()}
                disabled={saveSettingsMutation.isPending}
                className="yd-btn-primary"
              >
                {saveSettingsMutation.isPending ? '保存中...' : '保存配置'}
              </button>
            )}
          </div>
        )}
      </div>

      {/* Unbind Confirmation Modal */}
      {showUnbindModal && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-zinc-950/35 backdrop-blur-[1px] p-4">
          <div className="w-full max-w-sm rounded-2xl border border-zinc-200 bg-white p-5 shadow-xl space-y-4">
            <div className="flex items-center justify-between gap-2">
              <h3 className="text-sm font-semibold text-zinc-900">解绑小米账号</h3>
              <button
                type="button"
                onClick={() => setShowUnbindModal(false)}
                className="rounded-lg p-1 text-zinc-400 hover:bg-zinc-100 hover:text-zinc-700"
                aria-label="关闭"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <label className="flex items-start gap-2.5 rounded-xl border border-zinc-200 bg-zinc-50/70 p-3 cursor-pointer">
              <input
                type="checkbox"
                checked={purgeOnUnbind}
                onChange={(e) => setPurgeOnUnbind(e.target.checked)}
                className="mt-0.5 h-4 w-4 rounded border-zinc-300 text-red-600 focus:ring-red-500"
              />
              <span className="text-xs text-zinc-700 leading-relaxed">
                同时清空已同步的设备与历史数据（不勾选则保留历史图表）
              </span>
            </label>

            <div className="flex items-center justify-end gap-2">
              <button type="button" onClick={() => setShowUnbindModal(false)} className="yd-btn-secondary">
                取消
              </button>
              <button
                type="button"
                onClick={() => unbindMutation.mutate(purgeOnUnbind)}
                disabled={unbindMutation.isPending}
                className="inline-flex items-center gap-1.5 rounded-lg bg-red-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-red-700 disabled:opacity-50"
              >
                {unbindMutation.isPending ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : purgeOnUnbind ? (
                  <Trash2 className="h-3.5 w-3.5" />
                ) : (
                  <Unlink className="h-3.5 w-3.5" />
                )}
                {purgeOnUnbind ? '解绑并清空' : '确认解绑'}
              </button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}

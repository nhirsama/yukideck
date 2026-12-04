import { useEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { BarChart3, ChevronLeft, ChevronRight, Cpu, Layers, Settings, Terminal, X } from 'lucide-react';
import { DatePicker } from '@/components/DatePicker';
import {
  HeatmapRangeOverlay,
  useTemporaryRangeHighlight,
} from '@/components/HeatmapRangeOverlay';
import { InfoTooltip } from '@/components/InfoTooltip';
import { LoadingState } from '@/components/LoadingState';
import { Select } from '@/components/Select';
import { Tooltip } from '@/components/Tooltip';
import { isTouchPrimary } from '@/core/responsive';
import { useUserTimezone } from '@/core/timezone';
import { aiUsageApi, type BreakdownItem, type HeatmapDay } from './api';
import {
  buildAxisScale,
  formatDateTime,
  formatPercent,
  formatTokens,
  formatUSD,
  localDateISO,
  type ChartScaleMode,
} from './format';

const SERIES_COLORS = [
  '#38bdf8',
  '#60a5fa',
  '#34d399',
  '#fbbf24',
  '#a78bfa',
  '#f472b6',
  '#2dd4bf',
  '#cbd5e1',
];

const HEATMAP_CLASSES = [
  'bg-zinc-100',
  'bg-sky-100',
  'bg-sky-200',
  'bg-sky-400',
  'bg-sky-500',
];

type RangePreset = '7d' | '30d' | '90d' | '365d';

export default function AIUsagePage() {
  const tz = useUserTimezone();
  const [preset, setPreset] = useState<RangePreset>('30d');
  const [startDate, setStartDate] = useState(() => localDateISO(-29, tz));
  const [endDate, setEndDate] = useState(() => localDateISO(0, tz));
  const [agent, setAgent] = useState('');
  const [model, setModel] = useState('');
  const [deviceId, setDeviceId] = useState('');
  const [project, setProject] = useState('');

  const [granularity, setGranularity] = useState<'hour' | 'day' | 'week' | 'month'>('day');
  const [groupBy, setGroupBy] = useState<'agent' | 'model' | 'device' | 'project' | 'total'>('agent');
  const [metric, setMetric] = useState<'tokens' | 'cost'>('tokens');
  const [scaleMode, setScaleMode] = useState<ChartScaleMode>('log');
  const [breakdownTab, setBreakdownTab] = useState<'agent' | 'model' | 'device' | 'project'>('model');

  const [page, setPage] = useState(1);
  const [selectedSession, setSelectedSession] = useState<{ sessionId: string; deviceId: string } | null>(null);
  const [activeTrendBucket, setActiveTrendBucket] = useState<string | null>(null);
  const [activeHeatmapDate, setActiveHeatmapDate] = useState<string | null>(null);
  const [activeHourBucket, setActiveHourBucket] = useState<string | null>(null);
  const { visible: rangeHighlightVisible, trigger: triggerRangeHighlight } =
    useTemporaryRangeHighlight(3000);
  const heatmapScrollRef = useRef<HTMLDivElement>(null);

  const prevTzRef = useRef(tz);
  useEffect(() => {
    if (prevTzRef.current === tz) return;
    prevTzRef.current = tz;
    const days = preset === '7d' ? 6 : preset === '30d' ? 29 : preset === '90d' ? 89 : 364;
    setStartDate(localDateISO(-days, tz));
    setEndDate(localDateISO(0, tz));
  }, [tz, preset]);

  const applyPreset = (p: RangePreset) => {
    setPreset(p);
    const days = p === '7d' ? 6 : p === '30d' ? 29 : p === '90d' ? 89 : 364;
    setStartDate(localDateISO(-days, tz));
    setEndDate(localDateISO(0, tz));
    triggerRangeHighlight();
    setPage(1);
  };

  const queryParams = useMemo(
    () => ({
      start: startDate,
      end: endDate,
      tz,
      agent: agent || undefined,
      model: model || undefined,
      device_id: deviceId || undefined,
      project: project || undefined,
    }),
    [startDate, endDate, tz, agent, model, deviceId, project],
  );

  const [recent24hEndHourMs] = useState(() => {
    const d = new Date();
    d.setMinutes(0, 0, 0);
    return d.getTime() + 3_600_000;
  });

  const heatmapParams = useMemo(
    () => ({
      start: localDateISO(-364, tz),
      end: localDateISO(0, tz),
      tz,
      agent: agent || undefined,
      model: model || undefined,
      device_id: deviceId || undefined,
      project: project || undefined,
    }),
    [tz, agent, model, deviceId, project],
  );

  const recent24hParams = useMemo(
    () => ({
      start: new Date(recent24hEndHourMs - 24 * 3_600_000).toISOString(),
      end: new Date(recent24hEndHourMs).toISOString(),
      tz,
      granularity: 'hour' as const,
      group_by: 'total' as const,
      agent: agent || undefined,
      model: model || undefined,
      device_id: deviceId || undefined,
      project: project || undefined,
    }),
    [recent24hEndHourMs, tz, agent, model, deviceId, project],
  );

  const { data: summary, isLoading: loadingSummary } = useQuery({
    queryKey: ['ai-usage', 'summary', queryParams],
    queryFn: () => aiUsageApi.summary(queryParams),
  });

  const { data: trends } = useQuery({
    queryKey: ['ai-usage', 'trends', queryParams, granularity, groupBy],
    queryFn: () => aiUsageApi.trends({ ...queryParams, granularity, group_by: groupBy }),
  });

  const { data: heatmap } = useQuery({
    queryKey: ['ai-usage', 'heatmap', heatmapParams],
    queryFn: () => aiUsageApi.heatmap(heatmapParams),
  });

  const { data: recent24h } = useQuery({
    queryKey: ['ai-usage', 'recent-24h', recent24hParams],
    queryFn: () => aiUsageApi.trends(recent24hParams),
  });

  const {
    data: sessionsRes,
    isLoading: loadingSessions,
    isFetching: fetchingSessions,
  } = useQuery({
    queryKey: ['ai-usage', 'sessions', queryParams, page],
    queryFn: () => aiUsageApi.sessions({ ...queryParams, page, page_size: 15 }),
    placeholderData: keepPreviousData,
  });

  const { data: toolsRes } = useQuery({
    queryKey: ['ai-usage', 'tools', queryParams],
    queryFn: () => aiUsageApi.tools(queryParams),
  });

  const { data: sessionDetail, isLoading: loadingDetail } = useQuery({
    queryKey: ['ai-usage', 'session-detail', selectedSession],
    queryFn: () => aiUsageApi.sessionDetail(selectedSession!.sessionId, selectedSession!.deviceId),
    enabled: Boolean(selectedSession),
  });

  const filters = summary?.filters;
  const breakdownItems: BreakdownItem[] = useMemo(() => {
    if (!summary) return [];
    switch (breakdownTab) {
      case 'agent':
        return summary.by_agent;
      case 'device':
        return summary.by_device;
      case 'project':
        return summary.by_project;
      default:
        return summary.by_model;
    }
  }, [summary, breakdownTab]);

  // Build 365-day heatmap grid aligned by week columns in user's configured timezone
  const heatmapGrid = useMemo(() => {
    const map = new Map<string, HeatmapDay>();
    for (const d of heatmap?.days ?? []) {
      map.set(d.date, d);
    }
    const todayISO = localDateISO(0, tz);
    const [ty, tm, td] = todayISO.split('-').map(Number);
    const todayUTC = new Date(Date.UTC(ty, tm - 1, td));
    const startUTC = new Date(todayUTC);
    startUTC.setUTCDate(todayUTC.getUTCDate() - 364);
    // rewind to Sunday
    startUTC.setUTCDate(startUTC.getUTCDate() - startUTC.getUTCDay());
    const weeks: { date: string; day?: HeatmapDay }[][] = [];
    const cur = new Date(startUTC);
    while (cur <= todayUTC) {
      const col: { date: string; day?: HeatmapDay }[] = [];
      for (let i = 0; i < 7; i++) {
        const y = cur.getUTCFullYear();
        const m = String(cur.getUTCMonth() + 1).padStart(2, '0');
        const dd = String(cur.getUTCDate()).padStart(2, '0');
        const iso = `${y}-${m}-${dd}`;
        col.push({ date: iso, day: map.get(iso) });
        cur.setUTCDate(cur.getUTCDate() + 1);
      }
      weeks.push(col);
    }
    return weeks;
  }, [heatmap, tz]);

  const heatmapMonthLabels = useMemo(() => {
    const labels = new Map<number, string>();
    const firstDayCols: { wi: number; month: number }[] = [];
    heatmapGrid.forEach((week, wi) => {
      const first = week.find((cell) => cell.date.endsWith('-01'));
      if (first) {
        firstDayCols.push({ wi, month: Number(first.date.slice(5, 7)) });
      }
    });
    if (heatmapGrid.length > 0 && (firstDayCols.length === 0 || firstDayCols[0].wi >= 3)) {
      const m0 = Number(heatmapGrid[0][0].date.slice(5, 7));
      labels.set(0, `${m0}月`);
    }
    for (const item of firstDayCols) {
      labels.set(item.wi, `${item.month}月`);
    }
    return labels;
  }, [heatmapGrid]);

  const trendPoints = trends?.points ?? [];
  const trendLabelStep = Math.max(1, Math.ceil(trendPoints.length / 10));

  const trendScale = useMemo(() => {
    const vals = trendPoints.map((pt) => (metric === 'cost' ? pt.cost_usd : pt.total_tokens));
    return buildAxisScale(vals, metric, scaleMode, { maxTicks: 6, minVisiblePct: 2 });
  }, [trendPoints, metric, scaleMode]);

  const hourItems = useMemo(() => {
    const byBucket = new Map<string, { total_tokens: number; cost_usd: number; request_count: number }>();
    for (const pt of recent24h?.points ?? []) {
      byBucket.set(pt.bucket, {
        total_tokens: pt.total_tokens,
        cost_usd: pt.cost_usd,
        request_count: pt.request_count,
      });
    }
    const startMs = recent24hEndHourMs - 24 * 3_600_000;
    return Array.from({ length: 24 }, (_, idx) => {
      const d = new Date(startMs + idx * 3_600_000);
      const y = d.getFullYear();
      const m = String(d.getMonth() + 1).padStart(2, '0');
      const day = String(d.getDate()).padStart(2, '0');
      const hh = String(d.getHours()).padStart(2, '0');
      const bucket = `${y}-${m}-${day} ${hh}:00`;
      const hit = byBucket.get(bucket);
      return {
        bucket,
        shortLabel: `${m}-${day} ${hh}:00`,
        hour: d.getHours(),
        total_tokens: hit?.total_tokens ?? 0,
        cost_usd: hit?.cost_usd ?? 0,
        request_count: hit?.request_count ?? 0,
      };
    });
  }, [recent24h, recent24hEndHourMs]);

  const hourScale = useMemo(() => {
    const vals = hourItems.map((h) => h.total_tokens);
    return buildAxisScale(vals, 'tokens', 'linear', { maxTicks: 4, minVisiblePct: 3 });
  }, [hourItems]);

  const totalPages = Math.max(1, Math.ceil((sessionsRes?.total ?? 0) / (sessionsRes?.page_size ?? 15)));

  const hasActiveFilters = Boolean(agent || model || deviceId || project);

  useEffect(() => {
    const el = heatmapScrollRef.current;
    if (!el) return;
    if (el.scrollWidth > el.clientWidth) {
      el.scrollLeft = el.scrollWidth;
    }
  }, [heatmapGrid.length]);

  const activeTrendPoint = useMemo(
    () => (activeTrendBucket ? trendPoints.find((pt) => pt.bucket === activeTrendBucket) ?? null : null),
    [activeTrendBucket, trendPoints],
  );

  const activeHeatmapCell = useMemo(() => {
    if (!activeHeatmapDate) return null;
    for (const week of heatmapGrid) {
      const hit = week.find((c) => c.date === activeHeatmapDate);
      if (hit) return hit;
    }
    return null;
  }, [activeHeatmapDate, heatmapGrid]);

  const activeHourItem = useMemo(
    () => (activeHourBucket ? hourItems.find((h) => h.bucket === activeHourBucket) ?? null : null),
    [activeHourBucket, hourItems],
  );

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="yd-page-title">AI 用量统计</h1>
        <Link to="/settings?tab=ai-usage" className="yd-btn-secondary">
          <Settings className="h-3.5 w-3.5" />
          配置
        </Link>
      </div>

      {/* Filters */}
      <div className="yd-card p-3.5 space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="yd-segment-scroll">
            {(['7d', '30d', '90d', '365d'] as RangePreset[]).map((p) => (
              <button
                key={p}
                type="button"
                onClick={() => applyPreset(p)}
                className={`yd-segment-btn ${preset === p ? 'yd-segment-active' : 'yd-segment-idle'}`}
              >
                {p === '7d' ? '近 7 天' : p === '30d' ? '近 30 天' : p === '90d' ? '近 90 天' : '近 1 年'}
              </button>
            ))}
          </div>

          <div className="grid w-full grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] sm:flex sm:w-auto sm:flex-wrap items-center gap-1.5">
            <DatePicker
              ariaLabel="开始日期"
              value={startDate}
              max={endDate || undefined}
              onChange={(v) => {
                if (!v) return;
                setStartDate(v);
                triggerRangeHighlight();
                setPage(1);
              }}
              className="w-full sm:w-[132px] min-w-0"
            />
            <span className="text-xs text-zinc-400 text-center">~</span>
            <DatePicker
              ariaLabel="结束日期"
              value={endDate}
              min={startDate || undefined}
              onChange={(v) => {
                if (!v) return;
                setEndDate(v);
                triggerRangeHighlight();
                setPage(1);
              }}
              className="w-full sm:w-[132px] min-w-0"
            />
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="grid flex-1 grid-cols-2 sm:grid-cols-4 gap-2">
            <Select
              value={agent}
              onChange={(v) => {
                setAgent(v);
                setPage(1);
              }}
              options={[
                { value: '', label: '全部 Agent' },
                ...(filters?.agents ?? []).map((a) => ({
                  value: a,
                  label: filters?.agent_labels?.[a] || a,
                })),
              ]}
              className="w-full"
              ariaLabel="筛选 Agent"
            />
            <Select
              value={model}
              onChange={(v) => {
                setModel(v);
                setPage(1);
              }}
              options={[
                { value: '', label: '全部模型' },
                ...(filters?.models ?? []).map((m) => ({ value: m, label: m })),
              ]}
              className="w-full"
              ariaLabel="筛选模型"
            />
            <Select
              value={deviceId}
              onChange={(v) => {
                setDeviceId(v);
                setPage(1);
              }}
              options={[
                { value: '', label: '全部设备' },
                ...(filters?.devices ?? []).map((d) => ({
                  value: d.device_id,
                  label: d.name || d.device_id,
                })),
              ]}
              className="w-full"
              ariaLabel="筛选设备"
            />
            <Select
              value={project}
              onChange={(v) => {
                setProject(v);
                setPage(1);
              }}
              options={[
                { value: '', label: '全部项目' },
                ...(filters?.projects ?? []).map((p) => ({ value: p, label: p })),
              ]}
              className="w-full"
              ariaLabel="筛选项目"
            />
          </div>
          {hasActiveFilters && (
            <button
              type="button"
              onClick={() => {
                setAgent('');
                setModel('');
                setDeviceId('');
                setProject('');
                setPage(1);
              }}
              className="yd-btn-ghost shrink-0"
            >
              重置
            </button>
          )}
        </div>
      </div>

      {/* KPI Cards */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3 sm:gap-4">
        <div className="yd-card p-3.5 sm:p-4">
          <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
            <span>总 Token 消耗</span>
            <Layers className="h-4 w-4 text-zinc-400 shrink-0" />
          </div>
          <div className="mt-2 sm:mt-2.5 font-mono text-xl sm:text-[26px] leading-tight font-semibold tracking-tight text-zinc-900 tabular-nums">
            {loadingSummary ? '—' : formatTokens(summary?.tokens.total_tokens ?? 0)}
          </div>
          <div className="mt-1.5 text-[11px] sm:text-xs text-zinc-400 tabular-nums leading-relaxed">
            输入 {formatTokens(summary?.tokens.input_tokens ?? 0)} · 输出{' '}
            {formatTokens(summary?.tokens.output_tokens ?? 0)} · 缓存读{' '}
            {formatTokens(summary?.tokens.cache_read_tokens ?? 0)}
          </div>
        </div>

        <div className="yd-card p-3.5 sm:p-4">
          <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
            <span>等效 API 费用</span>
            <BarChart3 className="h-4 w-4 text-zinc-400 shrink-0" />
          </div>
          <div className="mt-2 sm:mt-2.5 font-mono text-xl sm:text-[26px] leading-tight font-semibold tracking-tight text-zinc-900 tabular-nums">
            {loadingSummary ? '—' : formatUSD(summary?.cost_usd ?? 0)}
          </div>
          <div className="mt-1.5 text-[11px] sm:text-xs text-emerald-700 tabular-nums leading-relaxed">
            缓存命中率 {formatPercent(summary?.cache_hit_rate ?? 0)} · 节省{' '}
            {formatUSD(summary?.cache_savings_usd ?? 0)}
          </div>
        </div>

        <div className="yd-card p-3.5 sm:p-4">
          <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
            <span>会话 / 请求轮次</span>
            <Cpu className="h-4 w-4 text-zinc-400 shrink-0" />
          </div>
          <div className="mt-2 sm:mt-2.5 font-mono text-xl sm:text-[26px] leading-tight font-semibold tracking-tight text-zinc-900 tabular-nums">
            {summary?.session_count ?? 0}
            <span className="text-xs sm:text-[13px] font-normal text-zinc-400 ml-1 sm:ml-1.5">
              / {summary?.request_count ?? 0} 轮
            </span>
          </div>
          <div className="mt-1.5 text-[11px] sm:text-xs text-zinc-400 tabular-nums leading-relaxed">
            活跃 {summary?.active_days ?? 0} 天 · 子代理 {formatTokens(summary?.subagent_tokens ?? 0)}
          </div>
        </div>

        <div className="yd-card p-3.5 sm:p-4">
          <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
            <span>工具调用 / 峰值上下文</span>
            <Terminal className="h-4 w-4 text-zinc-400 shrink-0" />
          </div>
          <div className="mt-2 sm:mt-2.5 font-mono text-xl sm:text-[26px] leading-tight font-semibold tracking-tight text-zinc-900 tabular-nums">
            {summary?.tool_call_count ?? 0}
          </div>
          <div className="mt-1.5 text-[11px] sm:text-xs text-zinc-400 tabular-nums leading-relaxed">
            单轮最大上下文 {formatTokens(summary?.max_context_tokens ?? 0)}
          </div>
        </div>
      </div>

      {/* Trends Chart */}
      <section className="yd-card p-4 sm:p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-[15px] font-medium text-zinc-900">用量趋势</h2>
          <div className="flex flex-wrap items-center gap-2 text-[13px]">
            <Select
              value={granularity}
              onChange={(v) => setGranularity(v as 'hour' | 'day' | 'week' | 'month')}
              options={[
                { value: 'hour', label: '按小时' },
                { value: 'day', label: '按天' },
                { value: 'week', label: '按周' },
                { value: 'month', label: '按月' },
              ]}
              className="py-1"
              ariaLabel="时间粒度"
            />
            <Select
              value={groupBy}
              onChange={(v) =>
                setGroupBy(v as 'agent' | 'model' | 'device' | 'project' | 'total')
              }
              options={[
                { value: 'agent', label: '按 Agent 堆叠' },
                { value: 'model', label: '按模型堆叠' },
                { value: 'device', label: '按设备堆叠' },
                { value: 'project', label: '按项目堆叠' },
                { value: 'total', label: '总计' },
              ]}
              className="py-1"
              ariaLabel="堆叠维度"
            />
            <div className="yd-segment">
              <button
                type="button"
                onClick={() => setMetric('tokens')}
                className={`yd-segment-btn py-0.5 ${
                  metric === 'tokens' ? 'yd-segment-active' : 'yd-segment-idle'
                }`}
              >
                Tokens
              </button>
              <button
                type="button"
                onClick={() => setMetric('cost')}
                className={`yd-segment-btn py-0.5 ${
                  metric === 'cost' ? 'yd-segment-active' : 'yd-segment-idle'
                }`}
              >
                费用
              </button>
            </div>
            <div className="yd-segment">
              <button
                type="button"
                onClick={() => setScaleMode('log')}
                className={`yd-segment-btn py-0.5 ${
                  scaleMode === 'log' ? 'yd-segment-active' : 'yd-segment-idle'
                }`}
              >
                对数
              </button>
              <button
                type="button"
                onClick={() => setScaleMode('linear')}
                className={`yd-segment-btn py-0.5 ${
                  scaleMode === 'linear' ? 'yd-segment-active' : 'yd-segment-idle'
                }`}
              >
                线性
              </button>
            </div>
          </div>
        </div>

        {trendPoints.length === 0 ? (
          <div className="h-44 flex items-center justify-center text-sm text-zinc-400">
            选定时间范围内暂无数据
          </div>
        ) : (
          <>
            <div className="flex flex-wrap gap-x-4 gap-y-1.5 text-xs text-zinc-500">
              {(trends?.series_keys ?? []).map((key, idx) => (
                <span key={key} className="inline-flex items-center gap-1.5">
                  <span
                    className="h-2 w-2 rounded-full"
                    style={{ backgroundColor: SERIES_COLORS[idx % SERIES_COLORS.length] }}
                  />
                  {key}
                </span>
              ))}
            </div>
            <div className="flex gap-2">
              {trendScale.ticks.length > 0 && (
                <div className="w-12 shrink-0 pt-3 pb-[22px]">
                  <div className="relative h-44">
                    {trendScale.ticks.map((t) => (
                      <span
                        key={t.value}
                        style={{ bottom: `${t.pct}%` }}
                        className="absolute right-0 translate-y-1/2 text-[11px] leading-none text-zinc-400 tabular-nums whitespace-nowrap select-none"
                      >
                        {t.label}
                      </span>
                    ))}
                  </div>
                </div>
              )}
              <div className="flex-1 min-w-0 overflow-x-auto">
                <div className="min-w-[480px] pt-3">
                  <div className="relative h-44 border-b border-zinc-200/80">
                    {trendScale.ticks.map((t) =>
                      t.pct > 0 ? (
                        <div
                          key={t.value}
                          style={{ bottom: `${t.pct}%` }}
                          className="pointer-events-none absolute inset-x-0 border-t border-dashed border-zinc-100"
                        />
                      ) : null,
                    )}
                    <div className="relative z-10 flex items-end gap-1.5 h-full">
                      {trendPoints.map((pt) => {
                        const totalVal = metric === 'cost' ? pt.cost_usd : pt.total_tokens;
                        const pct = trendScale.toPct(totalVal);
                        return (
                          <Tooltip
                            key={pt.bucket}
                            delay={80}
                            content={`${pt.bucket}\nTokens: ${formatTokens(pt.total_tokens)}\n费用: ${formatUSD(pt.cost_usd)}\n请求: ${pt.request_count}`}
                          >
                            <div
                              onClick={() => {
                                if (isTouchPrimary()) {
                                  setActiveTrendBucket((cur) => (cur === pt.bucket ? null : pt.bucket));
                                }
                              }}
                              className="flex-1 min-w-[10px] flex flex-col items-center h-full justify-end group"
                            >
                              <div
                                className="w-full max-w-[26px] rounded-t-[4px] overflow-hidden flex flex-col-reverse transition-opacity group-hover:opacity-80"
                                style={{ height: `${pct}%` }}
                              >
                                {(trends?.series_keys ?? []).map((sKey, idx) => {
                                  const sv = pt.series[sKey];
                                  if (!sv) return null;
                                  const v = metric === 'cost' ? sv.cost_usd : sv.total_tokens;
                                  if (v <= 0 || totalVal <= 0) return null;
                                  return (
                                    <div
                                      key={sKey}
                                      style={{
                                        height: `${(v / totalVal) * 100}%`,
                                        backgroundColor: SERIES_COLORS[idx % SERIES_COLORS.length],
                                      }}
                                    />
                                  );
                                })}
                              </div>
                            </div>
                          </Tooltip>
                        );
                      })}
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5 h-[22px] pt-1.5">
                    {trendPoints.map((pt, i) => {
                      const showLabel =
                        i % trendLabelStep === 0 ||
                        (i === trendPoints.length - 1 &&
                          trendPoints.length -
                            1 -
                            Math.floor((trendPoints.length - 1) / trendLabelStep) * trendLabelStep >=
                            Math.ceil(trendLabelStep / 2));
                      return (
                        <div key={pt.bucket} className="relative flex-1 min-w-[10px] h-full">
                          {showLabel ? (
                            <span
                              className={`absolute top-0 text-[11px] leading-none text-zinc-400 whitespace-nowrap tabular-nums select-none ${
                                i === 0
                                  ? 'left-0'
                                  : i === trendPoints.length - 1
                                    ? 'right-0'
                                    : 'left-1/2 -translate-x-1/2'
                              }`}
                            >
                              {pt.bucket.slice(5)}
                            </span>
                          ) : null}
                        </div>
                      );
                    })}
                  </div>
                </div>
              </div>
            </div>
            {activeTrendPoint && (
              <div className="sm:hidden flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[#f8fafc] border border-zinc-200/75 px-3 py-2 text-xs text-zinc-600 tabular-nums">
                <span className="font-mono font-medium text-zinc-800">{activeTrendPoint.bucket}</span>
                <span>
                  {formatTokens(activeTrendPoint.total_tokens)} · {formatUSD(activeTrendPoint.cost_usd)} ·{' '}
                  {activeTrendPoint.request_count} 轮
                </span>
              </div>
            )}
          </>
        )}
      </section>

      {/* Heatmap + 24h Distribution */}
      <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
        <section className="lg:col-span-2 yd-card p-4 sm:p-5 flex flex-col justify-between gap-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-[15px] font-medium text-zinc-800">年度活跃</h2>
            <div className="flex items-center gap-1 text-xs text-zinc-400">
              <span>少</span>
              {HEATMAP_CLASSES.map((cls, idx) => (
                <span key={idx} className={`h-2.5 w-2.5 rounded-[2px] ${cls}`} />
              ))}
              <span>多</span>
            </div>
          </div>
          <div ref={heatmapScrollRef} className="overflow-x-auto pb-1 sm:overflow-visible sm:pb-0">
            <div className="min-w-[640px] sm:min-w-0 space-y-1.5">
              <div
                className="grid w-full gap-[2px] sm:gap-[3px] h-4"
                style={{ gridTemplateColumns: `repeat(${Math.max(heatmapGrid.length, 1)}, minmax(0, 1fr))` }}
              >
                {heatmapGrid.map((_, wi) => {
                  const label = heatmapMonthLabels.get(wi);
                  return (
                    <div key={wi} className="relative min-w-0">
                      {label ? (
                        <span
                          className={`absolute top-0 text-[11px] leading-none text-zinc-400 whitespace-nowrap select-none tabular-nums ${
                            wi >= heatmapGrid.length - 2 ? 'right-0' : 'left-0'
                          }`}
                        >
                          {label}
                        </span>
                      ) : null}
                    </div>
                  );
                })}
              </div>
              <div className="relative">
                <div
                  className="grid w-full gap-[2px] sm:gap-[3px]"
                  style={{ gridTemplateColumns: `repeat(${Math.max(heatmapGrid.length, 1)}, minmax(0, 1fr))` }}
                >
                  {heatmapGrid.map((week, wi) => (
                    <div key={wi} className="grid grid-rows-7 gap-[2px] sm:gap-[3px]">
                      {week.map((cell) => {
                        const lvl = cell.day?.level ?? 0;
                        return (
                          <Tooltip
                            key={cell.date}
                            delay={80}
                            content={
                              cell.day
                                ? `${cell.date}: ${formatTokens(cell.day.total_tokens)} · ${formatUSD(cell.day.cost_usd)} · ${cell.day.session_count} 会话`
                                : `${cell.date}: 无记录`
                            }
                          >
                            <div
                              onClick={() => {
                                if (isTouchPrimary()) {
                                  setActiveHeatmapDate((cur) => (cur === cell.date ? null : cell.date));
                                }
                              }}
                              className={`w-full aspect-square rounded-[2px] ring-1 ring-inset ring-black/[0.04] transition-opacity hover:opacity-75 ${HEATMAP_CLASSES[lvl] ?? HEATMAP_CLASSES[0]}`}
                            />
                          </Tooltip>
                        );
                      })}
                    </div>
                  ))}
                </div>
                <HeatmapRangeOverlay
                  weeks={heatmapGrid}
                  startDate={startDate}
                  endDate={endDate}
                  visible={rangeHighlightVisible}
                />
              </div>
            </div>
          </div>
          {activeHeatmapCell && (
            <div className="sm:hidden flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[#f8fafc] border border-zinc-200/75 px-3 py-1.5 text-xs text-zinc-600 tabular-nums">
              <span className="font-mono font-medium text-zinc-800">{activeHeatmapCell.date}</span>
              <span>
                {activeHeatmapCell.day
                  ? `${formatTokens(activeHeatmapCell.day.total_tokens)} · ${formatUSD(activeHeatmapCell.day.cost_usd)} · ${activeHeatmapCell.day.session_count} 会话`
                  : '无记录'}
              </span>
            </div>
          )}
        </section>

        <section className="yd-card p-4 sm:p-5 flex flex-col justify-between gap-3">
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-[15px] font-medium text-zinc-800">时段分布</h2>
            <span className="text-xs text-zinc-400">近 24 小时</span>
          </div>
          <div className="flex gap-2 items-stretch">
            {hourScale.ticks.length > 0 && (
              <div className="w-10 shrink-0 pt-2 pb-[20px]">
                <div className="relative h-28">
                  {hourScale.ticks.map((t) => (
                    <span
                      key={t.value}
                      style={{ bottom: `${t.pct}%` }}
                      className="absolute right-0 translate-y-1/2 text-[11px] leading-none text-zinc-400 tabular-nums whitespace-nowrap select-none"
                    >
                      {t.label}
                    </span>
                  ))}
                </div>
              </div>
            )}
            <div className="flex-1 min-w-0 pt-2">
              <div className="relative h-28 border-b border-zinc-200/80">
                {hourScale.ticks.map((t) =>
                  t.pct > 0 ? (
                    <div
                      key={t.value}
                      style={{ bottom: `${t.pct}%` }}
                      className="pointer-events-none absolute inset-x-0 border-t border-dashed border-zinc-100"
                    />
                  ) : null,
                )}
                <div className="relative z-10 grid grid-cols-[repeat(24,minmax(0,1fr))] gap-[2px] sm:gap-[3px] h-full items-end">
                  {hourItems.map((h) => {
                    const pct = hourScale.toPct(h.total_tokens);
                    return (
                      <Tooltip
                        key={h.bucket}
                        delay={80}
                        content={`${h.shortLabel} — ${formatTokens(h.total_tokens)} · ${formatUSD(h.cost_usd)}`}
                      >
                        <div
                          onClick={() => {
                            if (isTouchPrimary()) {
                              setActiveHourBucket((cur) => (cur === h.bucket ? null : h.bucket));
                            }
                          }}
                          className="min-w-0 h-full flex items-end rounded-t hover:bg-zinc-100/70 transition-colors group"
                        >
                          <div
                            className="w-full rounded-t-[2px] bg-sky-400 group-hover:bg-sky-500 transition-colors"
                            style={{ height: `${pct}%` }}
                          />
                        </div>
                      </Tooltip>
                    );
                  })}
                </div>
              </div>
              <div className="grid grid-cols-[repeat(24,minmax(0,1fr))] gap-[2px] sm:gap-[3px] h-[20px] pt-1.5">
                {hourItems.map((h, idx) => (
                  <div key={h.bucket} className="relative min-w-0 h-full">
                    {h.hour % 4 === 0 ? (
                      <span
                        className={`absolute top-0 text-[11px] leading-none text-zinc-400 tabular-nums whitespace-nowrap select-none ${
                          idx === 0
                            ? 'left-0'
                            : idx === hourItems.length - 1
                              ? 'right-0'
                              : 'left-1/2 -translate-x-1/2'
                        }`}
                      >
                        {h.hour}
                      </span>
                    ) : null}
                  </div>
                ))}
              </div>
            </div>
          </div>
          {activeHourItem && (
            <div className="sm:hidden flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[#f8fafc] border border-zinc-200/75 px-3 py-1.5 text-xs text-zinc-600 tabular-nums">
              <span className="font-mono font-medium text-zinc-800">{activeHourItem.shortLabel}</span>
              <span>
                {formatTokens(activeHourItem.total_tokens)} · {formatUSD(activeHourItem.cost_usd)}
              </span>
            </div>
          )}
        </section>
      </div>

      {/* Breakdown & Tools */}
      <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
        <section className="lg:col-span-2 yd-card p-4 sm:p-5 space-y-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-[15px] font-medium text-zinc-900">多维分布</h2>
            <div className="yd-segment">
              {(
                [
                  ['model', '模型'],
                  ['agent', 'Agent'],
                  ['device', '设备'],
                  ['project', '项目'],
                ] as const
              ).map(([k, label]) => (
                <button
                  key={k}
                  type="button"
                  onClick={() => setBreakdownTab(k)}
                  className={`yd-segment-btn py-0.5 ${
                    breakdownTab === k ? 'yd-segment-active' : 'yd-segment-idle'
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>
          <div className="overflow-x-auto">
            <table className="yd-table">
              <thead className="yd-thead">
                <tr>
                  <th className="py-2 pr-3 font-medium">名称</th>
                  <th className="py-2 pr-3 font-medium text-right whitespace-nowrap">总 Token</th>
                  <th className="py-2 sm:pr-3 font-medium text-right whitespace-nowrap">费用</th>
                  <th className="hidden sm:table-cell py-2 pr-3 font-medium text-right">轮次</th>
                  <th className="hidden sm:table-cell py-2 font-medium text-right">会话</th>
                </tr>
              </thead>
              <tbody className="yd-tbody tabular-nums">
                {breakdownItems.slice(0, 12).map((item) => {
                  const merged =
                    breakdownTab === 'model' && item.merged_raw_models && item.merged_raw_models.length > 0
                      ? item.merged_raw_models
                      : null;
                  return (
                    <tr key={item.key} className="hover:bg-zinc-50/70 transition-colors">
                      <td className="py-2.5 pr-3 font-mono text-zinc-800 max-w-[170px] sm:max-w-none">
                        <div className="inline-flex items-center gap-1.5 min-w-0 max-w-full">
                          <span className="truncate">{item.label}</span>
                          {merged && (
                            <InfoTooltip
                              ariaLabel={`查看合并到 ${item.label} 的原始模型`}
                              content={
                                <div className="space-y-1">
                                  <div className="font-medium text-zinc-500">已合并以下原始模型：</div>
                                  <ul className="space-y-0.5 font-mono text-zinc-800">
                                    {merged.map((raw) => (
                                      <li key={raw} className="break-all">
                                        {raw}
                                      </li>
                                    ))}
                                  </ul>
                                </div>
                              }
                            />
                          )}
                        </div>
                        <div className="sm:hidden mt-0.5 font-sans text-[11px] text-zinc-400">
                          {item.request_count} 轮 · {item.session_count} 会话
                        </div>
                      </td>
                      <td className="py-2.5 pr-3 text-right text-zinc-700 whitespace-nowrap">
                        {formatTokens(item.total_tokens)}
                      </td>
                      <td className="py-2.5 sm:pr-3 text-right text-zinc-700 whitespace-nowrap">
                        {formatUSD(item.cost_usd)}
                      </td>
                      <td className="hidden sm:table-cell py-2.5 pr-3 text-right text-zinc-500">
                        {item.request_count}
                      </td>
                      <td className="hidden sm:table-cell py-2.5 text-right text-zinc-500">
                        {item.session_count}
                      </td>
                    </tr>
                  );
                })}
                {breakdownItems.length === 0 && (
                  <tr>
                    <td colSpan={5} className="py-6 text-center text-zinc-400">
                      暂无数据
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </section>

        <section className="yd-card p-4 sm:p-5 space-y-3.5">
          <div className="flex items-center justify-between">
            <h2 className="text-[15px] font-medium text-zinc-900">工具调用排行</h2>
            <span className="text-xs text-zinc-400 tabular-nums">
              共 {toolsRes?.total_calls ?? 0} 次
            </span>
          </div>
          <div className="space-y-3">
            {(toolsRes?.tools ?? []).slice(0, 10).map((t) => (
              <div key={t.name} className="space-y-1.5">
                <div className="flex justify-between text-[13px]">
                  <span className="font-mono text-zinc-800 truncate">{t.name}</span>
                  <span className="text-zinc-500 shrink-0 ml-2 tabular-nums">
                    {t.count} <span className="text-zinc-400">({formatPercent(t.share)})</span>
                  </span>
                </div>
                <div className="h-1.5 rounded-full bg-[#f1f5f9] overflow-hidden">
                  <div
                    className="h-full bg-sky-400 rounded-full"
                    style={{ width: `${Math.max(2, t.share * 100)}%` }}
                  />
                </div>
              </div>
            ))}
            {(toolsRes?.tools?.length ?? 0) === 0 && (
              <div className="py-6 text-center text-sm text-zinc-400">暂无工具调用记录</div>
            )}
          </div>
        </section>
      </div>

      {/* Sessions Table */}
      <section className="yd-card p-4 sm:p-5 space-y-4">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2">
            <h2 className="text-[15px] font-medium text-zinc-800">会话记录</h2>
            <span className="text-[13px] text-zinc-400 tabular-nums">
              {loadingSessions ? '—' : `共 ${sessionsRes?.total ?? 0} 条`}
            </span>
          </div>
          <div className="flex items-center gap-2 text-[13px]">
            <div className="flex items-center gap-1">
              <button
                type="button"
                disabled={loadingSessions || page <= 1 || fetchingSessions}
                onClick={() => setPage((p) => Math.max(1, p - 1))}
                className="yd-btn-icon border border-zinc-200"
              >
                <ChevronLeft className="h-4 w-4" />
              </button>
              <span className="px-2 text-zinc-500 tabular-nums">
                {loadingSessions ? '— / —' : `${page} / ${totalPages}`}
              </span>
              <button
                type="button"
                disabled={loadingSessions || page >= totalPages || fetchingSessions}
                onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                className="yd-btn-icon border border-zinc-200"
              >
                <ChevronRight className="h-4 w-4" />
              </button>
            </div>
          </div>
        </div>

        {loadingSessions || fetchingSessions ? (
          <LoadingState label="正在加载会话记录..." variant="section" />
        ) : (
          <>
            {/* Mobile Sessions Cards (< md) */}
            <div className="md:hidden space-y-2.5">
              {(sessionsRes?.sessions?.length ?? 0) === 0 ? (
                <div className="py-8 text-center text-sm text-zinc-400">暂无会话记录</div>
              ) : (
                (sessionsRes?.sessions ?? []).map((s) => (
                  <div
                    key={`m-${s.device_id}-${s.agent}-${s.session_id}`}
                    onClick={() => setSelectedSession({ sessionId: s.session_id, deviceId: s.device_id })}
                    className="rounded-xl border border-zinc-200/75 bg-[#fafcff] p-3.5 space-y-2 active:bg-sky-50/40 transition-colors cursor-pointer"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div
                          className={`text-[13px] truncate ${
                            s.project ? 'font-medium text-zinc-900' : 'text-zinc-400'
                          }`}
                        >
                          {s.project || '未标记项目'}
                        </div>
                        <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] text-zinc-400">
                          <span className="font-mono">{s.session_id.slice(0, 14)}</span>
                          <span>· {s.agent_label || s.agent}</span>
                          {s.device_name && <span>· {s.device_name}</span>}
                          {s.subagent_count > 0 && (
                            <span className="rounded bg-zinc-100 px-1.5 py-0.5 text-[10px] text-zinc-600">
                              +{s.subagent_count} 子代理
                            </span>
                          )}
                        </div>
                      </div>
                      <div className="text-[11px] text-zinc-400 shrink-0 tabular-nums">
                        {formatDateTime(s.last_event_at, tz)}
                      </div>
                    </div>

                    <div className="flex flex-wrap gap-1">
                      {s.models.map((m) => (
                        <span
                          key={m}
                          className="rounded bg-white border border-zinc-200/75 px-1.5 py-0.5 font-mono text-[11px] text-zinc-700 break-all"
                        >
                          {m}
                        </span>
                      ))}
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-2 pt-1.5 border-t border-zinc-200/60 text-xs tabular-nums">
                      <span className="font-mono font-medium text-zinc-800">
                        {formatTokens(s.tokens.total_tokens)} · {formatUSD(s.cost_usd)}
                      </span>
                      <span className="text-[11px] text-zinc-400">
                        峰值 {formatTokens(s.max_context_tokens)} · 工具 {s.tool_call_count}
                      </span>
                    </div>
                  </div>
                ))
              )}
            </div>

            {/* Desktop Sessions Table (>= md, identical to original) */}
            <div className="hidden md:block overflow-x-auto">
            <table className="yd-table">
              <thead className="yd-thead">
                <tr>
                  <th className="py-2.5 pr-4 font-medium whitespace-nowrap">项目 / 会话</th>
                  <th className="py-2.5 pr-4 font-medium whitespace-nowrap">Agent / 设备</th>
                  <th className="py-2.5 pr-4 font-medium">模型</th>
                  <th className="py-2.5 pr-4 font-medium text-right whitespace-nowrap">总 Token</th>
                  <th className="py-2.5 pr-4 font-medium text-right whitespace-nowrap">费用</th>
                  <th className="py-2.5 pr-4 font-medium text-right whitespace-nowrap">峰值上下文</th>
                  <th className="py-2.5 pr-4 font-medium text-right whitespace-nowrap">工具</th>
                  <th className="py-2.5 font-medium text-right whitespace-nowrap">最近活跃</th>
                </tr>
              </thead>
              <tbody className="yd-tbody tabular-nums">
                {(sessionsRes?.sessions?.length ?? 0) === 0 ? (
                  <tr>
                    <td colSpan={8} className="py-8 text-center text-zinc-400">
                      暂无会话记录
                    </td>
                  </tr>
                ) : (
                  (sessionsRes?.sessions ?? []).map((s) => (
                  <tr
                    key={`${s.device_id}-${s.agent}-${s.session_id}`}
                    onClick={() => setSelectedSession({ sessionId: s.session_id, deviceId: s.device_id })}
                    className="hover:bg-zinc-50/80 cursor-pointer transition-colors"
                  >
                    <td className="py-3 pr-4 whitespace-nowrap">
                      <div className={s.project ? 'font-medium text-zinc-900' : 'text-zinc-400'}>
                        {s.project || '未标记项目'}
                      </div>
                      <div className="mt-0.5 flex items-center gap-1.5 text-xs text-zinc-400">
                        <Tooltip content={s.session_id}>
                          <span className="font-mono">
                            {s.session_id.slice(0, 14)}
                          </span>
                        </Tooltip>
                        {s.subagent_count > 0 && (
                          <span className="rounded bg-zinc-100 px-1.5 py-0.5 text-[11px] text-zinc-600">
                            +{s.subagent_count} 子代理
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="py-3 pr-4 whitespace-nowrap">
                      <div className="font-medium text-zinc-800">{s.agent_label || s.agent}</div>
                      <div className="mt-0.5 text-xs text-zinc-400">{s.device_name}</div>
                    </td>
                    <td className="py-3 pr-4">
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        {s.models.map((m, idx) => {
                          const raws = s.model_aliases?.[m];
                          return (
                            <span
                              key={m}
                              className="inline-flex items-center gap-1 font-mono text-[13px] text-zinc-700"
                            >
                              <span className="break-all">{m}</span>
                              {raws && raws.length > 0 && (
                                <InfoTooltip
                                  ariaLabel={`查看 ${m} 的原始模型名`}
                                  content={
                                    <div className="space-y-1">
                                      <div className="font-medium text-zinc-500">实际使用的原始模型：</div>
                                      <ul className="space-y-0.5 font-mono text-zinc-800">
                                        {raws.map((raw) => (
                                          <li key={raw} className="break-all">
                                            {raw}
                                          </li>
                                        ))}
                                      </ul>
                                    </div>
                                  }
                                />
                              )}
                              {idx < s.models.length - 1 && (
                                <span className="text-zinc-300 select-none">,</span>
                              )}
                            </span>
                          );
                        })}
                      </div>
                    </td>
                    <td className="py-3 pr-4 text-right text-zinc-700 whitespace-nowrap">
                      {formatTokens(s.tokens.total_tokens)}
                    </td>
                    <td className="py-3 pr-4 text-right text-zinc-700 whitespace-nowrap">
                      {formatUSD(s.cost_usd)}
                    </td>
                    <td className="py-3 pr-4 text-right text-zinc-500 whitespace-nowrap">
                      {formatTokens(s.max_context_tokens)}
                    </td>
                    <td className="py-3 pr-4 text-right text-zinc-500 whitespace-nowrap">
                      {s.tool_call_count}
                    </td>
                    <td className="py-3 text-right text-zinc-400 whitespace-nowrap">
                      {formatDateTime(s.last_event_at, tz)}
                    </td>
                  </tr>
                  ))
                )}
              </tbody>
            </table>
            </div>
          </>
        )}
      </section>

      {/* Session Detail Drawer */}
      {selectedSession && (
        <div
          className="fixed inset-0 z-50 bg-slate-900/15 backdrop-blur-[2px] flex justify-end"
          onClick={() => setSelectedSession(null)}
        >
          <div
            className="w-full max-w-2xl bg-white h-full overflow-y-auto p-4 pb-[max(1.5rem,env(safe-area-inset-bottom))] sm:p-6 shadow-2xl border-l border-zinc-200/80 space-y-5"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="sticky -top-4 sm:static -mx-4 px-4 pt-4 sm:mx-0 sm:px-0 sm:pt-0 bg-white/95 sm:bg-transparent backdrop-blur-xs sm:backdrop-blur-none z-10 flex items-start justify-between gap-2 pb-3.5 sm:pb-4 border-b border-zinc-100">
              <div>
                <h3 className="text-base font-semibold text-zinc-900">会话逐小时明细</h3>
                <div className="text-xs font-mono text-zinc-400 mt-0.5 break-all">
                  {selectedSession.sessionId}
                </div>
              </div>
              <button
                type="button"
                onClick={() => setSelectedSession(null)}
                className="yd-btn-icon"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            {loadingDetail || !sessionDetail ? (
              <LoadingState label="正在加载模块..." variant="section" />
            ) : (
              <>
                <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 text-[13px] tabular-nums">
                  <div className="yd-panel-subtle p-3">
                    <div className="text-xs text-zinc-500">总 Token</div>
                    <div className="font-semibold text-zinc-900 mt-1 text-base">
                      {formatTokens(sessionDetail.session.tokens.total_tokens)}
                    </div>
                  </div>
                  <div className="yd-panel-subtle p-3">
                    <div className="text-xs text-zinc-500">等效费用</div>
                    <div className="font-semibold text-zinc-900 mt-1 text-base">
                      {formatUSD(sessionDetail.session.cost_usd)}
                    </div>
                  </div>
                  <div className="yd-panel-subtle p-3">
                    <div className="text-xs text-zinc-500">峰值上下文</div>
                    <div className="font-semibold text-zinc-900 mt-1 text-base">
                      {formatTokens(sessionDetail.session.max_context_tokens)}
                    </div>
                  </div>
                  <div className="yd-panel-subtle p-3">
                    <div className="text-xs text-zinc-500">跨度小时 / 子代理</div>
                    <div className="font-semibold text-zinc-900 mt-1 text-base">
                      {sessionDetail.session.hour_count}h / {sessionDetail.session.subagent_count}
                    </div>
                  </div>
                </div>

                <div className="space-y-2.5">
                  {sessionDetail.slices.map((sl, idx) => (
                    <div
                      key={`${sl.hour_bucket}-${sl.session_id}-${sl.raw_model}-${idx}`}
                      className="yd-card p-3.5 text-[13px] space-y-1.5"
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="font-mono font-medium text-zinc-900 tabular-nums">
                            {formatDateTime(sl.hour_bucket, tz)}
                          </span>
                          <span className="yd-code">{sl.model}</span>
                          {sl.raw_model && sl.raw_model.toLowerCase() !== sl.model.toLowerCase() && (
                            <InfoTooltip
                              ariaLabel="查看原始模型名"
                              content={
                                <div className="space-y-0.5">
                                  <div className="font-medium text-zinc-500">原始模型名：</div>
                                  <div className="font-mono text-zinc-800 break-all">{sl.raw_model}</div>
                                </div>
                              }
                            />
                          )}
                          {sl.is_subagent && (
                            <span className="yd-badge yd-badge-amber">
                              子代理 {sl.session_id.slice(0, 8)}
                            </span>
                          )}
                        </div>
                        <span className="font-medium text-zinc-900 tabular-nums">
                          {formatTokens(sl.tokens.total_tokens)} · {formatUSD(sl.cost_usd)}
                        </span>
                      </div>
                      <div className="text-xs text-zinc-500 flex flex-wrap gap-x-3 gap-y-0.5 tabular-nums">
                        <span>输入 {formatTokens(sl.tokens.input_tokens)}</span>
                        <span>输出 {formatTokens(sl.tokens.output_tokens)}</span>
                        <span>缓存读 {formatTokens(sl.tokens.cache_read_tokens)}</span>
                        <span>
                          缓存写 {formatTokens(sl.tokens.cache_write_tokens + sl.tokens.cache_write_1h_tokens)}
                        </span>
                        {sl.tokens.reasoning_tokens > 0 && (
                          <span>思考 {formatTokens(sl.tokens.reasoning_tokens)}</span>
                        )}
                        <span>峰值上下文 {formatTokens(sl.max_context_tokens)}</span>
                        <span>{sl.request_count} 轮</span>
                      </div>
                      {Object.keys(sl.tool_calls || {}).length > 0 && (
                        <div className="flex flex-wrap gap-1.5 pt-1">
                          {Object.entries(sl.tool_calls)
                            .sort((a, b) => b[1] - a[1])
                            .map(([name, cnt]) => (
                              <span
                                key={name}
                                className="rounded bg-zinc-50 border border-zinc-200/80 px-2 py-0.5 font-mono text-xs text-zinc-600 tabular-nums"
                              >
                                {name} ×{cnt}
                              </span>
                            ))}
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              </>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

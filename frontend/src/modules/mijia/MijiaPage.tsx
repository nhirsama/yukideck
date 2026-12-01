import { useEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  AlertTriangle,
  Flame,
  Home,
  Info,
  Loader2,
  Settings,
  Wifi,
  X,
  Zap,
} from 'lucide-react';
import {
  Area,
  Bar,
  BarChart,
  CartesianGrid,
  ComposedChart,
  Line,
  ResponsiveContainer,
  Tooltip as RechartsTooltip,
  XAxis,
  YAxis,
} from 'recharts';
import { DatePicker } from '@/components/DatePicker';
import { LoadingState } from '@/components/LoadingState';
import { Select } from '@/components/Select';
import {
  formatDateTimeInTimezone,
  getDateOffsetISOInTimezone,
  useUserTimezone,
} from '@/core/timezone';
import { DeviceIcon } from './DeviceIcon';
import {
  mijiaApi,
  type DevicePropertyValue,
  type DeviceView,
  type SeriesPoint,
} from './api';

type RangePreset = 'today' | '7d' | '30d' | '90d' | '365d';
type EnergyGranularity = 'hour' | 'day' | 'month';
type GaugeStatMode = 'avg' | 'p95';
type HighlightSeries = 'power' | 'temp' | null;

const PRESET_OPTIONS: Array<{ key: RangePreset; label: string }> = [
  { key: 'today', label: '今日' },
  { key: '7d', label: '近 7 天' },
  { key: '30d', label: '近 30 天' },
  { key: '90d', label: '近 90 天' },
  { key: '365d', label: '近 1 年' },
];

function computePresetDates(preset: RangePreset, tz: string): { start: string; end: string } {
  const today = getDateOffsetISOInTimezone(0, tz);
  switch (preset) {
    case 'today':
      return { start: today, end: today };
    case '7d':
      return { start: getDateOffsetISOInTimezone(-6, tz), end: today };
    case '30d':
      return { start: getDateOffsetISOInTimezone(-29, tz), end: today };
    case '90d':
      return { start: getDateOffsetISOInTimezone(-89, tz), end: today };
    case '365d':
      return { start: getDateOffsetISOInTimezone(-364, tz), end: today };
  }
}

function diffDaysInclusive(startISO: string, endISO: string): number {
  const [sy, sm, sd] = startISO.split('-').map(Number);
  const [ey, em, ed] = endISO.split('-').map(Number);
  if (!sy || !sm || !sd || !ey || !em || !ed) return 0;
  const s = Date.UTC(sy, sm - 1, sd);
  const e = Date.UTC(ey, em - 1, ed);
  return Math.max(0, Math.round((e - s) / 86_400_000) + 1);
}

/**
 * Computes a tight, clean Y-axis ceiling and evenly spaced ticks from the actual data max
 * so charts don't leave excessive empty headroom above the peak.
 */
function buildNiceAxis(
  dataMax: number,
  minFloor = 0,
  integerOnly = false,
): { domain: [number, number]; ticks: number[] } {
  if (!Number.isFinite(dataMax) || dataMax <= minFloor) {
    const top = minFloor > 0 ? minFloor + 4 : 1;
    const step = (top - minFloor) / 4;
    return {
      domain: [minFloor, top],
      ticks: [0, 1, 2, 3, 4].map((i) => Number((minFloor + step * i).toPrecision(10))),
    };
  }

  const span = dataMax - minFloor;
  const targetTop = dataMax + span * 0.03;
  const mults = [1, 1.2, 1.25, 1.5, 2, 2.5, 3, 4, 5, 6, 7.5, 8, 10];
  let best: { score: number; domain: [number, number]; ticks: number[] } | null = null;

  for (const count of [4, 5, 3]) {
    const rawStep = (targetTop - minFloor) / count;
    const exp = Math.floor(Math.log10(Math.max(rawStep, 1e-9)));
    for (const e of [exp - 1, exp, exp + 1]) {
      const mag = Math.pow(10, e);
      for (const m of mults) {
        const step = Number((m * mag).toPrecision(10));
        if (integerOnly && (!Number.isInteger(step) || step < 1)) continue;
        const bottom = minFloor > 0 ? Math.floor(minFloor / step) * step : 0;
        const top = Number((bottom + step * count).toPrecision(10));
        if (top + 1e-9 < targetTop) continue;

        const waste = (top - dataMax) / Math.max(span, 1e-9);
        const countPenalty = count === 4 ? 0 : count === 5 ? 0.015 : 0.03;
        const cleanPenalty =
          m === 1 || m === 2 || m === 2.5 || m === 5 || m === 10 ? 0 : 0.01;
        const score = waste + countPenalty + cleanPenalty;

        if (!best || score < best.score) {
          const ticks = Array.from({ length: count + 1 }, (_, i) =>
            Number((bottom + step * i).toPrecision(10)),
          );
          best = { score, domain: [bottom, top], ticks };
        }
      }
    }
  }

  if (best) return { domain: best.domain, ticks: best.ticks };
  const fallbackTop = Math.ceil(targetTop);
  const fallbackStep = (fallbackTop - minFloor) / 4;
  return {
    domain: [minFloor, fallbackTop],
    ticks: [0, 1, 2, 3, 4].map((i) => Number((minFloor + fallbackStep * i).toPrecision(10))),
  };
}

function formatAxisTick(v: number): string {
  if (v === 0) return '0';
  if (Math.abs(v) >= 100) return Math.round(v).toString();
  if (Number.isInteger(v)) return v.toString();
  return Number(v.toFixed(2)).toString();
}

function formatAxisTime(
  msOrIso: number | string,
  granularity: string,
  tz: string,
  singleDay = false,
): string {
  const d = new Date(msOrIso);
  if (Number.isNaN(d.getTime())) return String(msOrIso);
  try {
    if (granularity === 'month') {
      return new Intl.DateTimeFormat('zh-CN', {
        timeZone: tz,
        year: '2-digit',
        month: '2-digit',
      }).format(d);
    }
    if (granularity === 'day') {
      return new Intl.DateTimeFormat('zh-CN', {
        timeZone: tz,
        month: '2-digit',
        day: '2-digit',
      }).format(d);
    }
    if (singleDay) {
      return new Intl.DateTimeFormat('zh-CN', {
        timeZone: tz,
        hour: '2-digit',
        minute: '2-digit',
        hour12: false,
      }).format(d);
    }
    return new Intl.DateTimeFormat('zh-CN', {
      timeZone: tz,
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).format(d);
  } catch {
    return d.toISOString().slice(0, 16);
  }
}

function formatNumber(v?: number, suffix = ''): string {
  if (v === undefined || v === null || Number.isNaN(v)) return '—';
  const formatted = Math.abs(v) >= 100 ? v.toFixed(1) : v.toFixed(2);
  return suffix ? `${formatted} ${suffix}` : formatted;
}

function deviceStatusMeta(dev: DeviceView): { dotClass: string; label: string; badgeClass: string } {
  if (!dev.is_online) {
    return {
      dotClass: 'bg-zinc-300',
      label: '离线',
      badgeClass: 'bg-zinc-100 text-zinc-600',
    };
  }
  if (dev.is_powered_on === false) {
    return {
      dotClass: 'bg-red-500',
      label: '已关机',
      badgeClass: 'bg-red-50 text-red-600',
    };
  }
  return {
    dotClass: 'bg-emerald-500',
    label: '运行中',
    badgeClass: 'bg-emerald-50 text-emerald-700',
  };
}

interface CuratedProperty {
  label: string;
  valueText: string;
  numeric?: boolean;
}

function curateUsefulProperties(props: DevicePropertyValue[]): CuratedProperty[] {
  const out: CuratedProperty[] = [];
  for (const p of props) {
    if (p.code !== 0 || p.siid <= 1 || p.value === null || p.value === undefined) continue;
    const st = (p.service_type || '').toLowerCase();
    const pt = (p.prop_type || '').toLowerCase();

    if (pt.includes(':on:') && st.includes(':switch:')) {
      out.push({ label: '开关状态', valueText: p.value ? '已开启' : '已关闭' });
    } else if (pt.includes(':electric-power:')) {
      out.push({ label: '实时功率', valueText: `${p.value} W`, numeric: true });
    } else if (pt.includes(':temperature:')) {
      out.push({ label: '设备温度', valueText: `${p.value} ℃`, numeric: true });
    } else if (pt.includes(':fault:')) {
      out.push({ label: '设备故障', valueText: Number(p.value) === 0 ? '无故障' : `异常 (${p.value})` });
    } else if (pt.includes(':physical-controls-locked:')) {
      out.push({ label: '童锁', valueText: p.value ? '已开启' : '关闭' });
    } else if (pt.includes(':on:') && st.includes('indicator-light')) {
      out.push({ label: '指示灯', valueText: p.value ? '开启' : '关闭' });
    } else if (st.includes('max-power-limit') && pt.includes(':power:')) {
      out.push({ label: '最大功率保护', valueText: `${p.value} W`, numeric: true });
    } else if (st.includes('charging-protection') && pt.includes(':on:')) {
      out.push({ label: '充电保护', valueText: p.value ? '开启' : '关闭' });
    } else if (pt.includes(':download-speed:')) {
      out.push({ label: '下载速率', valueText: `${p.value} ${p.unit || 'B/s'}`, numeric: true });
    } else if (pt.includes(':upload-speed:')) {
      out.push({ label: '上传速率', valueText: `${p.value} ${p.unit || 'B/s'}`, numeric: true });
    } else if (pt.includes(':connected-device-number:')) {
      out.push({ label: '在线终端数', valueText: `${p.value} 台`, numeric: true });
    } else if (pt.includes(':relative-humidity:')) {
      out.push({ label: '相对湿度', valueText: `${p.value} %`, numeric: true });
    } else if (pt.includes(':battery-level:')) {
      out.push({ label: '电池电量', valueText: `${p.value} %`, numeric: true });
    } else if (pt.includes(':pm2.5-density:')) {
      out.push({ label: 'PM2.5', valueText: `${p.value} μg/m³`, numeric: true });
    } else if (pt.includes(':brightness:')) {
      out.push({ label: '亮度', valueText: `${p.value} %`, numeric: true });
    } else if (pt.includes(':color-temperature:')) {
      out.push({ label: '色温', valueText: `${p.value} K`, numeric: true });
    }
  }
  return out;
}

function extractGaugePointValue(
  pt: SeriesPoint,
  granularity: string,
  statMode: GaugeStatMode,
): number | undefined {
  if (granularity === 'raw') {
    return pt.value;
  }
  if (statMode === 'p95') {
    return pt.p95 ?? pt.max ?? pt.avg ?? pt.min ?? pt.value;
  }
  if (pt.avg !== undefined) {
    return pt.avg;
  }
  if (pt.min !== undefined && pt.max !== undefined) {
    return Number(((pt.min + pt.max) / 2).toFixed(1));
  }
  return pt.max ?? pt.min ?? pt.value;
}

export default function MijiaPage() {
  const qc = useQueryClient();
  const tz = useUserTimezone();
  const todayISO = useMemo(() => getDateOffsetISOInTimezone(0, tz), [tz]);

  const { data: overview, isLoading: overviewLoading } = useQuery({
    queryKey: ['mijia', 'overview', tz],
    queryFn: () => mijiaApi.getOverview(tz),
  });

  const { data: devicesData, isLoading: devicesLoading } = useQuery({
    queryKey: ['mijia', 'devices'],
    queryFn: () => mijiaApi.listDevices(),
  });

  const { data: consumablesData } = useQuery({
    queryKey: ['mijia', 'consumables'],
    queryFn: () => mijiaApi.getConsumables(),
  });

  const devices = devicesData?.devices ?? [];
  const acc = overview?.account;

  // Unified global date range state (exact parity with ScreenTimePage & AIUsagePage)
  const [preset, setPreset] = useState<RangePreset | null>('30d');
  const [startDate, setStartDate] = useState(() => computePresetDates('30d', tz).start);
  const [endDate, setEndDate] = useState(() => computePresetDates('30d', tz).end);
  const [energyGranularity, setEnergyGranularity] = useState<EnergyGranularity>('day');
  const [selectedGaugeMetric, setSelectedGaugeMetric] = useState<string>('');
  const [gaugeStatMode, setGaugeStatMode] = useState<GaugeStatMode>('avg');
  const [highlightSeries, setHighlightSeries] = useState<HighlightSeries>(null);
  const [infoModalDID, setInfoModalDID] = useState<string | null>(null);

  const prevTzRef = useRef(tz);
  useEffect(() => {
    if (prevTzRef.current === tz) return;
    prevTzRef.current = tz;
    if (preset) {
      const next = computePresetDates(preset, tz);
      setStartDate(next.start);
      setEndDate(next.end);
    }
  }, [tz, preset]);

  const applyPreset = (p: RangePreset) => {
    setPreset(p);
    const next = computePresetDates(p, tz);
    setStartDate(next.start);
    setEndDate(next.end);
    if (p === 'today') {
      setEnergyGranularity('hour');
    } else if (p === '365d') {
      setEnergyGranularity('month');
    } else {
      setEnergyGranularity('day');
    }
  };

  const selectedSpanDays = useMemo(
    () => diffDaysInclusive(startDate, endDate),
    [startDate, endDate],
  );

  // Silent visit-triggered sync
  const [syncingVisit, setSyncingVisit] = useState(false);
  const visitSyncedRef = useRef(false);
  useEffect(() => {
    if (!acc?.bound || acc.status === 'auth_error' || visitSyncedRef.current) return;
    visitSyncedRef.current = true;
    setSyncingVisit(true);
    void mijiaApi
      .sync({ tz })
      .then((res) => {
        if (res.synced) {
          void qc.invalidateQueries({ queryKey: ['mijia'] });
        }
      })
      .catch(() => {})
      .finally(() => setSyncingVisit(false));
  }, [acc?.bound, acc?.status, tz, qc]);

  const [selectedDID, setSelectedDID] = useState<string>('');
  useEffect(() => {
    if (devices.length === 0) return;
    if (selectedDID && devices.some((d) => d.did === selectedDID)) return;
    const preferred = devices.find((d) => d.supports_energy || d.supports_power) ?? devices[0];
    setSelectedDID(preferred.did);
  }, [devices, selectedDID]);

  const { data: detail } = useQuery({
    queryKey: ['mijia', 'device', selectedDID],
    queryFn: () => mijiaApi.getDeviceDetail(selectedDID),
    enabled: Boolean(selectedDID),
  });

  const { data: infoModalDetail, isLoading: infoModalLoading } = useQuery({
    queryKey: ['mijia', 'device', infoModalDID],
    queryFn: () => mijiaApi.getDeviceDetail(infoModalDID!),
    enabled: Boolean(infoModalDID),
  });

  const selectedDevice = detail?.device ?? devices.find((d) => d.did === selectedDID);

  const gaugeMetrics = useMemo(
    () => (detail?.available_metrics ?? []).filter((m) => m.kind === 'gauge'),
    [detail?.available_metrics],
  );

  const hasPowerAndTemp = useMemo(() => {
    const keys = new Set(gaugeMetrics.map((m) => m.metric_key));
    return keys.has('electric_power_w') && keys.has('temperature_c');
  }, [gaugeMetrics]);

  // When device has both power and temperature, render them together on one dual-axis chart;
  // otherwise allow switching between other gauge metrics (e.g. router speed / connected devices).
  const selectableGaugeMetrics = useMemo(
    () =>
      hasPowerAndTemp
        ? gaugeMetrics.filter((m) => m.metric_key !== 'temperature_c')
        : gaugeMetrics,
    [gaugeMetrics, hasPowerAndTemp],
  );

  useEffect(() => {
    if (selectableGaugeMetrics.length === 0) {
      setSelectedGaugeMetric('');
      return;
    }
    if (!selectableGaugeMetrics.some((m) => m.metric_key === selectedGaugeMetric)) {
      setSelectedGaugeMetric(selectableGaugeMetrics[0].metric_key);
    }
  }, [selectableGaugeMetrics, selectedGaugeMetric]);

  useEffect(() => {
    setHighlightSeries(null);
  }, [selectedDID, selectedGaugeMetric]);

  // Reuse hourly rollups + range band for <= 90 days (including single-day views) and daily rollups for > 90 days.
  const gaugeGranularity: 'hour' | 'day' = selectedSpanDays <= 90 ? 'hour' : 'day';

  const { data: energySeries } = useQuery({
    queryKey: ['mijia', 'series', selectedDID, 'energy_kwh', energyGranularity, startDate, endDate, tz],
    queryFn: () =>
      mijiaApi.getDeviceSeries(selectedDID, {
        metric: 'energy_kwh',
        granularity: energyGranularity,
        start: startDate,
        end: endDate,
        tz,
      }),
    enabled: Boolean(selectedDID && selectedDevice?.supports_energy),
  });

  const { data: gaugeSeries } = useQuery({
    queryKey: ['mijia', 'series', selectedDID, selectedGaugeMetric, gaugeGranularity, startDate, endDate, tz],
    queryFn: () =>
      mijiaApi.getDeviceSeries(selectedDID, {
        metric: selectedGaugeMetric,
        granularity: gaugeGranularity,
        start: startDate,
        end: endDate,
        tz,
      }),
    enabled: Boolean(selectedDID && selectedGaugeMetric),
  });

  const showTempOverlay = Boolean(hasPowerAndTemp && selectedGaugeMetric === 'electric_power_w');

  const { data: tempSeries } = useQuery({
    queryKey: ['mijia', 'series', selectedDID, 'temperature_c', gaugeGranularity, startDate, endDate, tz],
    queryFn: () =>
      mijiaApi.getDeviceSeries(selectedDID, {
        metric: 'temperature_c',
        granularity: gaugeGranularity,
        start: startDate,
        end: endDate,
        tz,
      }),
    enabled: Boolean(selectedDID && showTempOverlay),
  });

  // Energy chart data + tight dynamic Y-axis
  const energyChartData = useMemo(
    () =>
      (energySeries?.points ?? []).map((pt: SeriesPoint) => ({
        ts: pt.timestamp,
        label: formatAxisTime(
          pt.timestamp,
          energySeries?.granularity ?? energyGranularity,
          tz,
          selectedSpanDays <= 1,
        ),
        kwh: Number((pt.sum ?? pt.value ?? 0).toFixed(2)),
      })),
    [energySeries, energyGranularity, tz, selectedSpanDays],
  );

  const energyAxis = useMemo(() => {
    let maxV = 0;
    for (const d of energyChartData) {
      if (d.kwh > maxV) maxV = d.kwh;
    }
    return buildNiceAxis(maxV, 0);
  }, [energyChartData]);

  // Combined real-time numeric timeline for Power (+ Temperature overlay).
  // For electric_power_w in hour/day mode, Xiaomi Cloud omits buckets during silent 0 W stretches,
  // so fill intermediate missing slots with explicit 0 W to prevent 0 W segments from disappearing.
  const combinedGaugeData = useMemo(() => {
    type Row = {
      tsMs: number;
      primary?: number;
      rangeBand?: [number, number];
      temp?: number;
    };
    const byTs = new Map<number, Row>();
    const mainGran = gaugeSeries?.granularity ?? gaugeGranularity;
    const powerTsList: number[] = [];
    for (const pt of gaugeSeries?.points ?? []) {
      const ms = new Date(pt.timestamp).getTime();
      if (Number.isNaN(ms)) continue;
      const primary = extractGaugePointValue(pt, mainGran, gaugeStatMode);
      const rangeBand =
        mainGran !== 'raw' && pt.min !== undefined && pt.max !== undefined
          ? ([pt.min, pt.max] as [number, number])
          : undefined;
      byTs.set(ms, { tsMs: ms, primary, rangeBand });
      powerTsList.push(ms);
    }

    if (
      selectedGaugeMetric === 'electric_power_w' &&
      (mainGran === 'hour' || mainGran === 'day') &&
      powerTsList.length >= 2
    ) {
      powerTsList.sort((a, b) => a - b);
      const stepMs = mainGran === 'hour' ? 3_600_000 : 86_400_000;
      const maxFillSlots = 2400;
      let filled = 0;
      for (let i = 1; i < powerTsList.length && filled < maxFillSlots; i++) {
        const prev = powerTsList[i - 1];
        const next = powerTsList[i];
        const diff = next - prev;
        if (diff >= stepMs * 1.5) {
          for (let t = prev + stepMs; t <= next - stepMs * 0.5 && filled < maxFillSlots; t += stepMs) {
            if (!byTs.has(t)) {
              byTs.set(t, { tsMs: t, primary: 0, rangeBand: [0, 0] });
              filled++;
            }
          }
        }
      }
    }

    if (showTempOverlay) {
      const tGran = tempSeries?.granularity ?? gaugeGranularity;
      for (const pt of tempSeries?.points ?? []) {
        const ms = new Date(pt.timestamp).getTime();
        if (Number.isNaN(ms)) continue;
        const tv = extractGaugePointValue(pt, tGran, 'avg');
        const cur = byTs.get(ms) ?? { tsMs: ms };
        cur.temp = tv;
        byTs.set(ms, cur);
      }
    }
    return Array.from(byTs.values()).sort((a, b) => a.tsMs - b.tsMs);
  }, [gaugeSeries, tempSeries, gaugeGranularity, gaugeStatMode, showTempOverlay, selectedGaugeMetric]);

  const gaugeAxis = useMemo(() => {
    let maxV = 0;
    for (const d of combinedGaugeData) {
      if (d.primary !== undefined && d.primary > maxV) maxV = d.primary;
      if (d.rangeBand && d.rangeBand[1] > maxV) maxV = d.rangeBand[1];
    }
    return buildNiceAxis(maxV, 0);
  }, [combinedGaugeData]);

  const tempAxis = useMemo(() => {
    let minV = Number.POSITIVE_INFINITY;
    let maxV = Number.NEGATIVE_INFINITY;
    for (const d of combinedGaugeData) {
      if (d.temp !== undefined) {
        if (d.temp < minV) minV = d.temp;
        if (d.temp > maxV) maxV = d.temp;
      }
    }
    if (!Number.isFinite(minV) || !Number.isFinite(maxV)) {
      return buildNiceAxis(50, 0, true);
    }
    const pad = Math.max(2, Math.ceil((maxV - minV) * 0.15));
    const floor = Math.max(0, Math.floor(minV - pad));
    return buildNiceAxis(Math.ceil(maxV + pad), floor, true);
  }, [combinedGaugeData]);

  const hasTempData = useMemo(
    () => showTempOverlay && combinedGaugeData.some((d) => d.temp !== undefined),
    [showTempOverlay, combinedGaugeData],
  );

  if (overviewLoading || devicesLoading) {
    return <LoadingState label="正在加载米家..." variant="module" />;
  }

  if (!acc?.bound && !acc?.has_history && devices.length === 0) {
    return (
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h1 className="yd-page-title">米家</h1>
          <Link to="/settings?tab=mijia" className="yd-btn-secondary">
            <Settings className="h-3.5 w-3.5" />
            配置
          </Link>
        </div>
        <div className="yd-empty max-w-lg mx-auto my-10 p-8 sm:p-10 space-y-3.5 text-center">
          <div className="h-11 w-11 rounded-xl bg-sky-50 text-sky-600 flex items-center justify-center mx-auto">
            <Home className="h-5 w-5" />
          </div>
          <h2 className="text-base font-medium text-zinc-800">绑定小米账号</h2>
          <p className="text-xs text-zinc-500 leading-relaxed">
            扫码绑定后即可查看设备状态、用电量与实时功率图表，并支持一键导入历史记录。
          </p>
          <div className="pt-1.5">
            <Link to="/settings?tab=mijia" className="yd-btn-primary">
              <Settings className="h-3.5 w-3.5" />
              前往配置
            </Link>
          </div>
        </div>
      </div>
    );
  }

  const consumables = consumablesData?.items ?? [];
  const powerDimmed = highlightSeries === 'temp';
  const tempDimmed = highlightSeries === 'power';
  const powerFocused = highlightSeries === 'power';
  const tempFocused = highlightSeries === 'temp';

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          <h1 className="yd-page-title">米家</h1>
          {syncingVisit && (
            <span className="inline-flex items-center gap-1.5 text-xs text-sky-600">
              <Loader2 className="h-3 w-3 animate-spin" />
              同步中…
            </span>
          )}
          {!syncingVisit && acc?.status === 'auth_error' && (
            <Link
              to="/settings?tab=mijia"
              className="inline-flex items-center gap-1 rounded-full border border-red-200 bg-red-50 px-2.5 py-0.5 text-xs text-red-700 hover:bg-red-100 transition-colors"
            >
              <AlertTriangle className="h-3 w-3" />
              登录失效
            </Link>
          )}
          {!syncingVisit && !acc?.bound && acc?.has_history && (
            <Link
              to="/settings?tab=mijia"
              className="inline-flex items-center gap-1 rounded-full border border-amber-200 bg-amber-50 px-2.5 py-0.5 text-xs text-amber-700 hover:bg-amber-100 transition-colors"
            >
              已解绑 · 历史只读
            </Link>
          )}
        </div>

        <div className="flex items-center gap-2.5">
          {acc?.last_poll_at && (
            <span className="hidden sm:inline text-xs text-zinc-400 tabular-nums">
              最近同步 {formatDateTimeInTimezone(acc.last_poll_at, tz)}
            </span>
          )}
          <Link to="/settings?tab=mijia" className="yd-btn-secondary">
            <Settings className="h-3.5 w-3.5" />
            配置
          </Link>
        </div>
      </div>

      {/* Unified Time Range Filter Card (identical to ScreenTimePage & AIUsagePage) */}
      <div className="yd-card p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="yd-segment-scroll">
            {PRESET_OPTIONS.map((opt) => (
              <button
                key={opt.key}
                type="button"
                onClick={() => applyPreset(opt.key)}
                className={`yd-segment-btn ${
                  preset === opt.key ? 'yd-segment-active' : 'yd-segment-idle'
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>

          <div className="grid w-full grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] sm:flex sm:w-auto sm:flex-wrap items-center gap-1.5">
            <DatePicker
              ariaLabel="开始日期"
              value={startDate}
              max={endDate || todayISO}
              onChange={(v) => {
                if (!v) return;
                setPreset(null);
                setStartDate(v);
              }}
              className="w-full sm:w-[132px] min-w-0"
            />
            <span className="text-xs text-zinc-400 text-center">~</span>
            <DatePicker
              ariaLabel="结束日期"
              value={endDate}
              min={startDate || undefined}
              max={todayISO}
              onChange={(v) => {
                if (!v) return;
                setPreset(null);
                setEndDate(v);
              }}
              className="w-full sm:w-[132px] min-w-0"
            />
          </div>
        </div>
      </div>

      {/* KPI Cards */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3 sm:gap-4">
        <div className="yd-card p-3.5 sm:p-4">
          <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
            <span>在线设备</span>
            <Wifi className="h-4 w-4 text-zinc-400 shrink-0" />
          </div>
          <div className="mt-2 sm:mt-2.5 font-mono text-xl sm:text-[26px] leading-tight font-semibold tracking-tight text-zinc-900 tabular-nums">
            {overview?.online_devices ?? 0}
            <span className="text-sm font-normal text-zinc-400"> / {overview?.total_devices ?? 0}</span>
          </div>
          <div className="mt-1.5 text-[11px] sm:text-xs text-zinc-400 tabular-nums">
            {overview?.offline_devices ? `${overview.offline_devices} 台离线` : '全部在线'}
          </div>
        </div>

        <div className="yd-card p-3.5 sm:p-4">
          <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
            <span>实时功率</span>
            <Activity className="h-4 w-4 text-zinc-400 shrink-0" />
          </div>
          <div className="mt-2 sm:mt-2.5 font-mono text-xl sm:text-[26px] leading-tight font-semibold tracking-tight text-zinc-900 tabular-nums">
            {formatNumber(overview?.current_power_w, 'W')}
          </div>
          <div className="mt-1.5 text-[11px] sm:text-xs text-zinc-400 tabular-nums">
            {overview?.peak_power_today_w !== undefined ? `今日峰值 ${overview.peak_power_today_w.toFixed(0)} W` : '—'}
            {overview?.plug_temperature_c !== undefined ? ` · ${overview.plug_temperature_c.toFixed(0)} ℃` : ''}
          </div>
        </div>

        <div className="yd-card p-3.5 sm:p-4">
          <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
            <span>今日用电</span>
            <Zap className="h-4 w-4 text-zinc-400 shrink-0" />
          </div>
          <div className="mt-2 sm:mt-2.5 font-mono text-xl sm:text-[26px] leading-tight font-semibold tracking-tight text-zinc-900 tabular-nums">
            {formatNumber(overview?.today_energy_kwh, 'kWh')}
          </div>
          <div className="mt-1.5 text-[11px] sm:text-xs text-zinc-400 tabular-nums">
            {overview?.yesterday_energy_kwh !== undefined
              ? `昨日 ${overview.yesterday_energy_kwh.toFixed(2)} kWh`
              : '—'}
          </div>
        </div>

        <div className="yd-card p-3.5 sm:p-4">
          <div className="flex items-center justify-between text-xs sm:text-[13px] text-zinc-500">
            <span>本月用电</span>
            <Flame className="h-4 w-4 text-zinc-400 shrink-0" />
          </div>
          <div className="mt-2 sm:mt-2.5 font-mono text-xl sm:text-[26px] leading-tight font-semibold tracking-tight text-zinc-900 tabular-nums">
            {formatNumber(overview?.month_energy_kwh, 'kWh')}
          </div>
          <div className="mt-1.5 text-[11px] sm:text-xs text-zinc-400 tabular-nums">
            {overview?.total_energy_kwh !== undefined
              ? `累计 ${overview.total_energy_kwh.toFixed(1)} kWh`
              : '—'}
          </div>
        </div>
      </div>

      {/* Device Strip: gray=offline, red=powered off, green=on + top-right Info button */}
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
        {devices.map((dev) => {
          const active = dev.did === selectedDID;
          const status = deviceStatusMeta(dev);
          return (
            <div
              key={dev.did}
              role="button"
              tabIndex={0}
              onClick={() => setSelectedDID(dev.did)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault();
                  setSelectedDID(dev.did);
                }
              }}
              className={`yd-card p-3.5 text-left transition-all flex items-start gap-3 cursor-pointer ${
                active ? 'ring-2 ring-sky-500/70 border-sky-300 bg-sky-50/20' : 'hover:border-zinc-300'
              }`}
            >
              <DeviceIcon
                category={dev.category}
                name={dev.name}
                iconApiPath={dev.icon_api_path}
                hasIcon={dev.has_icon}
              />
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-1.5 min-w-0">
                    <span
                      className={`h-2 w-2 rounded-full shrink-0 ${status.dotClass}`}
                      title={status.label}
                    />
                    <span className="font-medium text-sm text-zinc-900 truncate">
                      {dev.name || dev.model}
                    </span>
                  </div>
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      setInfoModalDID(dev.did);
                    }}
                    className="yd-btn-icon p-1 -mr-1 -mt-0.5 shrink-0"
                    title="设备详情"
                    aria-label={`查看 ${dev.name || dev.model} 详情`}
                  >
                    <Info className="h-3.5 w-3.5" />
                  </button>
                </div>
                <div className="text-[11px] text-zinc-400 truncate">
                  {dev.room_name || dev.home_name || dev.model}
                  {dev.rssi ? ` · ${dev.rssi} dBm` : ''}
                </div>
                {dev.summary_metrics.length > 0 ? (
                  <div className="flex flex-wrap gap-1.5 pt-0.5">
                    {dev.summary_metrics.slice(0, 3).map((m) => (
                      <span
                        key={m.key}
                        className="inline-flex items-center rounded-md bg-zinc-100/90 px-1.5 py-0.5 text-[11px] text-zinc-700 tabular-nums"
                      >
                        {m.value}
                        {m.unit ? ` ${m.unit}` : ''}
                      </span>
                    ))}
                  </div>
                ) : (
                  <div className="text-[11px] text-zinc-400 pt-0.5">{status.label}</div>
                )}
              </div>
            </div>
          );
        })}
      </div>

      {/* Selected Device Charts */}
      {selectedDevice && (
        <div className="space-y-5">
          {selectedDevice.supports_energy && (
            <section className="yd-card p-4 sm:p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h2 className="text-[15px] font-medium text-zinc-900">用电量</h2>
                  {energySeries?.summary.total !== undefined && (
                    <p className="text-xs text-zinc-500 mt-0.5 tabular-nums">
                      合计 {energySeries.summary.total.toFixed(2)} kWh
                      {energySeries.summary.avg !== undefined && ` · 均值 ${energySeries.summary.avg.toFixed(2)} kWh`}
                      {energySeries.summary.max !== undefined && ` · 峰值 ${energySeries.summary.max.toFixed(2)} kWh`}
                    </p>
                  )}
                </div>
                <Select
                  value={energyGranularity}
                  onChange={(v) => setEnergyGranularity(v as EnergyGranularity)}
                  options={[
                    { value: 'hour', label: '按小时' },
                    { value: 'day', label: '按天' },
                    { value: 'month', label: '按月' },
                  ]}
                  className="py-1"
                  ariaLabel="时间粒度"
                />
              </div>

              {energyChartData.length === 0 ? (
                <div className="h-52 flex items-center justify-center text-xs text-zinc-400">
                  选定时间范围内暂无数据
                </div>
              ) : (
                <div className="h-64 w-full">
                  <ResponsiveContainer width="100%" height="100%">
                    <BarChart data={energyChartData} margin={{ top: 8, right: 12, left: -8, bottom: 0 }}>
                      <CartesianGrid strokeDasharray="3 3" stroke="#e4e4e7" vertical={false} />
                      <XAxis dataKey="label" tick={{ fontSize: 11, fill: '#71717a' }} tickLine={false} axisLine={false} />
                      <YAxis
                        domain={energyAxis.domain}
                        ticks={energyAxis.ticks}
                        tickFormatter={(v) => `${formatAxisTick(Number(v))} kWh`}
                        tick={{ fontSize: 11, fill: '#71717a' }}
                        tickLine={false}
                        axisLine={false}
                        width={66}
                      />
                      <RechartsTooltip
                        contentStyle={{
                          borderRadius: 10,
                          border: '1px solid #e4e4e7',
                          fontSize: 12,
                          boxShadow: '0 4px 12px rgba(0,0,0,0.06)',
                        }}
                        formatter={(val) => [`${Number(val ?? 0).toFixed(2)} kWh`, '用电量']}
                      />
                      <Bar dataKey="kwh" fill="#10b981" radius={[4, 4, 0, 0]} maxBarSize={32} />
                    </BarChart>
                  </ResponsiveContainer>
                </div>
              )}
            </section>
          )}

          {selectableGaugeMetrics.length > 0 && selectedGaugeMetric && (
            <section className="yd-card p-4 sm:p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h2 className="text-[15px] font-medium text-zinc-900">
                    {showTempOverlay ? '实时功率与温度' : gaugeSeries?.label || '指标趋势'}
                  </h2>
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-zinc-500 mt-0.5 tabular-nums">
                    {gaugeSeries?.summary.avg !== undefined && (
                      <span>均值 {gaugeSeries.summary.avg.toFixed(1)} {gaugeSeries.unit}</span>
                    )}
                    {gaugeSeries?.summary.p95 !== undefined && (
                      <span className="text-sky-700">P95 {gaugeSeries.summary.p95.toFixed(1)} {gaugeSeries.unit}</span>
                    )}
                    {gaugeSeries?.summary.max !== undefined && (
                      <span>峰值 {gaugeSeries.summary.max.toFixed(1)} {gaugeSeries.unit}</span>
                    )}
                    {gaugeSeries?.summary.min !== undefined && (
                      <span>谷值 {gaugeSeries.summary.min.toFixed(1)} {gaugeSeries.unit}</span>
                    )}
                    {hasTempData && tempSeries?.summary.avg !== undefined && (
                      <span className="text-amber-600">
                        温度 {tempSeries.summary.avg.toFixed(1)} ℃
                      </span>
                    )}
                  </div>
                </div>

                <div className="flex flex-wrap items-center gap-2 text-xs">
                  {selectableGaugeMetrics.length > 1 && (
                    <Select
                      value={selectedGaugeMetric}
                      onChange={setSelectedGaugeMetric}
                      options={selectableGaugeMetrics.map((m) => ({
                        value: m.metric_key,
                        label: `${m.label}${m.unit ? ` (${m.unit})` : ''}`,
                      }))}
                      className="py-1"
                      ariaLabel="选择指标"
                    />
                  )}
                  {gaugeSeries?.granularity !== 'raw' && (
                    <div className="yd-segment">
                      <button
                        type="button"
                        onClick={() => setGaugeStatMode('avg')}
                        className={`yd-segment-btn py-0.5 ${
                          gaugeStatMode === 'avg' ? 'yd-segment-active' : 'yd-segment-idle'
                        }`}
                      >
                        均值
                      </button>
                      <button
                        type="button"
                        onClick={() => setGaugeStatMode('p95')}
                        className={`yd-segment-btn py-0.5 ${
                          gaugeStatMode === 'p95' ? 'yd-segment-active' : 'yd-segment-idle'
                        }`}
                      >
                        P95
                      </button>
                    </div>
                  )}
                </div>
              </div>

              {combinedGaugeData.length === 0 ? (
                <div className="h-52 flex items-center justify-center text-xs text-zinc-400">
                  选定时间范围内暂无数据
                </div>
              ) : (
                <div className="space-y-2.5">
                  <div className="h-64 w-full">
                    <ResponsiveContainer width="100%" height="100%">
                      <ComposedChart
                        data={combinedGaugeData}
                        margin={{ top: 8, right: hasTempData ? 4 : 12, left: -8, bottom: 0 }}
                      >
                        <CartesianGrid strokeDasharray="3 3" stroke="#e4e4e7" vertical={false} />
                        <XAxis
                          dataKey="tsMs"
                          type="number"
                          scale="time"
                          domain={['dataMin', 'dataMax']}
                          tickFormatter={(v) =>
                            formatAxisTime(
                              Number(v),
                              gaugeSeries?.granularity ?? gaugeGranularity,
                              tz,
                              selectedSpanDays <= 1,
                            )
                          }
                          tick={{ fontSize: 11, fill: '#71717a' }}
                          tickLine={false}
                          axisLine={false}
                        />
                        <YAxis
                          yAxisId="power"
                          domain={gaugeAxis.domain}
                          ticks={gaugeAxis.ticks}
                          padding={{ top: 6, bottom: 8 }}
                          tickFormatter={(v) =>
                            gaugeSeries?.unit
                              ? `${formatAxisTick(Number(v))} ${gaugeSeries.unit}`
                              : formatAxisTick(Number(v))
                          }
                          tick={{ fontSize: 11, fill: powerDimmed ? '#d4d4d8' : powerFocused ? '#0284c7' : '#71717a' }}
                          tickLine={false}
                          axisLine={false}
                          width={62}
                        />
                        {hasTempData && (
                          <YAxis
                            yAxisId="temp"
                            orientation="right"
                            domain={tempAxis.domain}
                            ticks={tempAxis.ticks}
                            padding={{ top: 6, bottom: 8 }}
                            tickFormatter={(v) => `${formatAxisTick(Number(v))} ℃`}
                            tick={{ fontSize: 11, fill: tempDimmed ? '#d4d4d8' : '#d97706' }}
                            tickLine={false}
                            axisLine={false}
                            width={52}
                          />
                        )}
                        <RechartsTooltip
                          contentStyle={{
                            borderRadius: 10,
                            border: '1px solid #e4e4e7',
                            fontSize: 12,
                            boxShadow: '0 4px 12px rgba(0,0,0,0.06)',
                          }}
                          labelFormatter={(label) =>
                            formatAxisTime(Number(label), gaugeSeries?.granularity ?? gaugeGranularity, tz)
                          }
                          formatter={(val, name) => {
                            const unit = gaugeSeries?.unit ? ` ${gaugeSeries.unit}` : '';
                            if (name === 'rangeBand' && Array.isArray(val)) {
                              return [`${Number(val[0]).toFixed(1)} ~ ${Number(val[1]).toFixed(1)}${unit}`, '谷值 ~ 峰值'];
                            }
                            if (name === 'temp') {
                              return [`${Number(val ?? 0).toFixed(1)} ℃`, '设备温度'];
                            }
                            const lbl =
                              name === 'primary'
                                ? gaugeSeries?.granularity === 'raw'
                                  ? gaugeSeries.label
                                  : gaugeStatMode === 'p95'
                                    ? 'P95'
                                    : '均值'
                                : String(name);
                            return [`${Number(val ?? 0).toFixed(1)}${unit}`, lbl];
                          }}
                        />
                        {gaugeSeries?.granularity !== 'raw' && (
                          <Area
                            yAxisId="power"
                            type="monotone"
                            dataKey="rangeBand"
                            stroke="none"
                            fill="#bae6fd"
                            fillOpacity={powerDimmed ? 0.08 : powerFocused ? 0.55 : 0.4}
                            connectNulls
                            isAnimationActive={false}
                          />
                        )}
                        <Line
                          yAxisId="power"
                          type="monotone"
                          dataKey="primary"
                          stroke="#0284c7"
                          strokeWidth={powerFocused ? 3 : powerDimmed ? 1.25 : 2}
                          strokeOpacity={powerDimmed ? 0.18 : 1}
                          dot={false}
                          connectNulls
                          isAnimationActive={false}
                        />
                        {hasTempData && (
                          <Line
                            yAxisId="temp"
                            type="monotone"
                            dataKey="temp"
                            stroke="#f59e0b"
                            strokeWidth={tempFocused ? 3 : tempDimmed ? 1.25 : 1.75}
                            strokeOpacity={tempDimmed ? 0.18 : 0.92}
                            dot={false}
                            connectNulls
                            isAnimationActive={false}
                          />
                        )}
                      </ComposedChart>
                    </ResponsiveContainer>
                  </div>

                  {showTempOverlay && (
                    <div className="flex flex-wrap items-center justify-center gap-2 pt-0.5">
                      <button
                        type="button"
                        onClick={() => setHighlightSeries((cur) => (cur === 'power' ? null : 'power'))}
                        className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs transition-all cursor-pointer ${
                          powerFocused
                            ? 'border-sky-300 bg-sky-50 text-sky-700 font-medium shadow-xs'
                            : powerDimmed
                              ? 'border-zinc-200 bg-white text-zinc-400 opacity-45 hover:opacity-80'
                              : 'border-zinc-200 bg-white text-zinc-600 hover:border-zinc-300'
                        }`}
                      >
                        <span className="h-2 w-2 rounded-full bg-sky-600" />
                        实时功率 (W)
                      </button>
                      <button
                        type="button"
                        disabled={!hasTempData}
                        onClick={() => setHighlightSeries((cur) => (cur === 'temp' ? null : 'temp'))}
                        className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs transition-all ${
                          !hasTempData
                            ? 'border-zinc-100 bg-zinc-50 text-zinc-400 cursor-not-allowed'
                            : tempFocused
                              ? 'border-amber-300 bg-amber-50 text-amber-700 font-medium shadow-xs cursor-pointer'
                              : tempDimmed
                                ? 'border-zinc-200 bg-white text-zinc-400 opacity-45 hover:opacity-80 cursor-pointer'
                                : 'border-zinc-200 bg-white text-zinc-600 hover:border-zinc-300 cursor-pointer'
                        }`}
                      >
                        <span className={`h-2 w-2 rounded-full ${hasTempData ? 'bg-amber-500' : 'bg-zinc-300'}`} />
                        设备温度 (℃){!hasTempData ? ' · 暂无数据' : ''}
                      </button>
                    </div>
                  )}
                </div>
              )}
            </section>
          )}

          {consumables.length > 0 && (
            <section className="yd-card p-4 sm:p-5 space-y-3">
              <h2 className="text-[15px] font-medium text-zinc-900">耗材寿命</h2>
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                {consumables.map((c, idx) => (
                  <div key={`${c.did}-${idx}`} className="rounded-xl border border-zinc-200/80 p-3 space-y-1.5">
                    <div className="flex items-center justify-between text-xs">
                      <span className="font-medium text-zinc-800 truncate">{c.device_name}</span>
                      <span className="tabular-nums text-zinc-600">
                        {c.remaining_pct !== undefined ? `${c.remaining_pct.toFixed(0)}%` : c.raw_value}
                      </span>
                    </div>
                    <div className="text-[11px] text-zinc-500">{c.description}</div>
                    {c.remaining_pct !== undefined && (
                      <div className="h-1.5 rounded-full bg-zinc-100 overflow-hidden">
                        <div
                          className={`h-full ${c.remaining_pct <= 20 ? 'bg-rose-500' : 'bg-emerald-500'}`}
                          style={{ width: `${Math.max(0, Math.min(100, c.remaining_pct))}%` }}
                        />
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </section>
          )}
        </div>
      )}

      {/* Curated Device Info Modal */}
      {infoModalDID && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-zinc-950/35 backdrop-blur-[1px] p-4"
          onClick={() => setInfoModalDID(null)}
        >
          <div
            className="w-full max-w-md rounded-2xl border border-zinc-200 bg-white p-5 shadow-xl space-y-4 max-h-[82vh] overflow-y-auto"
            onClick={(e) => e.stopPropagation()}
          >
            {infoModalLoading || !infoModalDetail ? (
              <LoadingState label="加载设备信息..." variant="section" />
            ) : (
              (() => {
                const dev = infoModalDetail.device;
                const status = deviceStatusMeta(dev);
                const curated = curateUsefulProperties(infoModalDetail.properties);
                return (
                  <>
                    <div className="flex items-start justify-between gap-3">
                      <div className="flex items-center gap-3 min-w-0">
                        <DeviceIcon
                          category={dev.category}
                          name={dev.name}
                          iconApiPath={dev.icon_api_path}
                          hasIcon={dev.has_icon}
                        />
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <h3 className="text-sm font-semibold text-zinc-900 truncate">
                              {dev.name || dev.model}
                            </h3>
                            <span
                              className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium shrink-0 ${status.badgeClass}`}
                            >
                              <span className={`h-1.5 w-1.5 rounded-full ${status.dotClass}`} />
                              {status.label}
                            </span>
                          </div>
                          <div className="text-xs text-zinc-400 font-mono truncate mt-0.5">{dev.model}</div>
                        </div>
                      </div>
                      <button
                        type="button"
                        onClick={() => setInfoModalDID(null)}
                        className="yd-btn-icon p-1 shrink-0"
                        aria-label="关闭"
                      >
                        <X className="h-4 w-4" />
                      </button>
                    </div>

                    <div className="yd-panel-subtle p-3.5 grid grid-cols-2 gap-x-4 gap-y-2 text-xs">
                      <div>
                        <span className="text-zinc-400">房间</span>
                        <div className="text-zinc-800 mt-0.5">{dev.room_name || dev.home_name || '—'}</div>
                      </div>
                      <div>
                        <span className="text-zinc-400">固件版本</span>
                        <div className="text-zinc-800 font-mono mt-0.5">{dev.firmware_version || '—'}</div>
                      </div>
                      <div>
                        <span className="text-zinc-400">Wi-Fi / 信号</span>
                        <div className="text-zinc-800 mt-0.5 tabular-nums">
                          {dev.ssid || '—'}
                          {dev.rssi ? ` (${dev.rssi} dBm)` : ''}
                        </div>
                      </div>
                      <div>
                        <span className="text-zinc-400">局域网 IP</span>
                        <div className="text-zinc-800 font-mono mt-0.5">{dev.local_ip || '—'}</div>
                      </div>
                      {dev.last_seen_at && (
                        <div className="col-span-2">
                          <span className="text-zinc-400">最近在线</span>
                          <div className="text-zinc-800 tabular-nums mt-0.5">
                            {formatDateTimeInTimezone(dev.last_seen_at, tz)}
                          </div>
                        </div>
                      )}
                    </div>

                    {curated.length > 0 && (
                      <div className="space-y-2">
                        <div className="text-xs font-medium text-zinc-500">运行状态</div>
                        <div className="divide-y divide-zinc-100 rounded-xl border border-zinc-200/80">
                          {curated.map((item) => (
                            <div
                              key={item.label}
                              className="flex items-center justify-between px-3 py-2 text-xs"
                            >
                              <span className="text-zinc-500">{item.label}</span>
                              <span
                                className={
                                  item.numeric
                                    ? 'font-mono tabular-nums text-zinc-800'
                                    : 'text-zinc-800'
                                }
                              >
                                {item.valueText}
                              </span>
                            </div>
                          ))}
                        </div>
                      </div>
                    )}
                  </>
                );
              })()
            )}
          </div>
        </div>
      )}
    </div>
  );
}

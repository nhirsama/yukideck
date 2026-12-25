import { memo, useEffect, useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Area,
  AreaChart,
  CartesianGrid,
  ComposedChart,
  Legend,
  Line,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import {
  ArrowLeft,
  Check,
  Copy,
  Cpu,
  Download,
  Eye,
  EyeOff,
  Globe,
  HardDrive,
  Pencil,
  RotateCcw,
  Thermometer,
  Trash2,
  Zap,
} from 'lucide-react';
import { DatePicker } from '@/components/DatePicker';
import { Tooltip as HoverTooltip } from '@/components/Tooltip';
import { coreApi } from '@/core/api';
import { getDateOffsetISOInTimezone, useUserTimezone } from '@/core/timezone';
import {
  probeApi,
  subscribeProbeStream,
  type HistoryRange,
  type NodeDetailResponse,
  type ProbeStreamEvent,
} from './api';
import {
  formatBps,
  formatBytes,
  formatDiskBytes,
  formatDiskKind,
  formatLocationLabel,
  formatPercent,
  formatRelativeSeen,
  formatSignedDiskBytes,
  formatUptime,
} from './format';
import {
  DeleteNodeModal,
  InstallProbeModal,
  NodeFormModal,
  TrafficCalibrationModal,
} from './ProbeModals';
import { FlagIcon, formatRegionWithoutCountry } from './FlagIcon';
import { OsIcon } from './OsIcon';

const RANGE_OPTIONS: { value: HistoryRange; label: string }[] = [
  { value: '1h', label: '近 1 小时' },
  { value: '6h', label: '近 6 小时' },
  { value: '24h', label: '近 24 小时' },
  { value: '7d', label: '近 7 天' },
];

const GRANULARITY_LABELS: Record<string, string> = {
  raw: '实时秒级',
  minute: '每分钟',
  '15m': '每 15 分钟',
  hour: '每小时',
  day: '按天',
};

function computePresetDates(range: HistoryRange, tz: string): { start: string; end: string } {
  const today = getDateOffsetISOInTimezone(0, tz);
  switch (range) {
    case '1h':
    case '6h':
      return { start: today, end: today };
    case '24h':
      return { start: getDateOffsetISOInTimezone(-1, tz), end: today };
    case '7d':
      return { start: getDateOffsetISOInTimezone(-6, tz), end: today };
    case '30d':
      return { start: getDateOffsetISOInTimezone(-29, tz), end: today };
    case '90d':
      return { start: getDateOffsetISOInTimezone(-89, tz), end: today };
    case '1y':
      return { start: getDateOffsetISOInTimezone(-364, tz), end: today };
    case 'all':
      return { start: '', end: today };
  }
}

const SENSOR_COLORS = ['#0ea5e9', '#f59e0b', '#10b981', '#8b5cf6', '#ef4444', '#ec4899', '#14b8a6'];
const TEMP_COLORS = ['#f59e0b', '#ef4444', '#ec4899', '#f97316', '#eab308', '#d946ef'];
const POWER_COLORS = ['#0284c7', '#6366f1', '#14b8a6', '#8b5cf6', '#0ea5e9', '#10b981'];
const DISK_COLORS = ['#6366f1', '#0ea5e9', '#10b981', '#f59e0b', '#ec4899', '#8b5cf6', '#14b8a6'];
const EMPTY_KEYS: string[] = [];

const CPU_TEMP_KEY_RE = /^(cpu|k10temp|zenpower|coretemp|soc_thermal|cpu_thermal|x86_pkg|tsens)(\d*)(?:_(.+))?$/i;
const GPU_TEMP_KEY_RE = /^(gpu|amdgpu|nouveau|nvidia|xe|i915)(\d*)(?:_(.+))?$/i;
const CPU_POWER_KEY_RE = /^(cpu(\d*)_power|rapl_package_(\d+)|rapl_.*|zenpower(\d*)_.*|k10temp(\d*)_.*)$/i;
const GPU_POWER_KEY_RE = /^(gpu|amdgpu|nouveau|nvidia|xe|i915)(\d*)(?:_(.+))?$/i;

/**
 * Whitelists ONLY CPU and GPU temperature sensors (dropping disks, NICs, Wi-Fi, etc.),
 * collapsing multi-channel keys (e.g. amdgpu_edge/junction/mem, k10temp_tctl, cpu) into
 * canonical `cpu` / `gpu` keys so historical and live series seamlessly merge.
 */
function normalizeTempKey(key: string): { key: string; priority: number } | null {
  const cm = CPU_TEMP_KEY_RE.exec(key);
  if (cm) {
    const prefix = cm[1].toLowerCase();
    const inst = cm[2] && prefix !== 'tsens' ? cm[2] : '';
    const channel = (cm[3] || '').toLowerCase();
    let priority = 70;
    if (prefix === 'cpu' && !channel) priority = 100;
    else if (channel.includes('tdie')) priority = 98;
    else if (channel.includes('tctl') || channel.includes('package')) priority = 95;
    return { key: `cpu${inst}`, priority };
  }
  const gm = GPU_TEMP_KEY_RE.exec(key);
  if (gm) {
    const inst = gm[2] || '';
    const channel = (gm[3] || '').toLowerCase();
    let priority = 60;
    if (!channel || channel === 'edge') priority = 100;
    else if (channel === 'junction' || channel === 'hotspot') priority = 80;
    else if (channel === 'mem' || channel === 'memory') priority = 40;
    return { key: `gpu${inst}`, priority };
  }
  return null;
}

/**
 * Whitelists ONLY CPU and GPU power sensors and normalizes historical/new keys to `cpu` / `gpu`.
 */
function normalizePowerKey(key: string): { key: string; priority: number } | null {
  const gm = GPU_POWER_KEY_RE.exec(key);
  if (gm) {
    const inst = gm[2] || '';
    const channel = (gm[3] || '').toLowerCase();
    const priority = channel === 'power' || channel === 'ppt' ? 100 : 80;
    return { key: `gpu${inst}`, priority };
  }
  const cm = CPU_POWER_KEY_RE.exec(key);
  if (cm) {
    const rawInst = cm[2] || (cm[3] && cm[3] !== '0' ? cm[3] : '') || cm[4] || cm[5] || '';
    const priority = key.toLowerCase().startsWith('cpu') ? 100 : 90;
    return { key: `cpu${rawInst}`, priority };
  }
  return null;
}

function formatSensorDisplayName(key: string, kind: 'temp' | 'power'): string {
  const suffix = kind === 'temp' ? '温度' : '功耗';
  const cpuMatch = /^cpu(\d*)$/i.exec(key);
  if (cpuMatch) {
    return cpuMatch[1] ? `CPU ${cpuMatch[1]} ${suffix}` : `CPU ${suffix}`;
  }
  const gpuMatch = /^gpu(\d*)$/i.exec(key);
  if (gpuMatch) {
    return gpuMatch[1] ? `GPU ${gpuMatch[1]} ${suffix}` : `GPU ${suffix}`;
  }
  return key;
}

function formatChartTick(iso: string, granularity: string, tz: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  if (granularity === 'day') {
    return d.toLocaleDateString('zh-CN', { timeZone: tz, month: '2-digit', day: '2-digit' });
  }
  if (granularity === 'hour' || granularity === '15m') {
    return d.toLocaleString('zh-CN', {
      timeZone: tz,
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    });
  }
  return d.toLocaleTimeString('zh-CN', {
    timeZone: tz,
    hour: '2-digit',
    minute: '2-digit',
    second: granularity === 'raw' ? '2-digit' : undefined,
    hour12: false,
  });
}

function formatTooltipTime(iso: string, tz: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString('zh-CN', {
    timeZone: tz,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  });
}

type ChartRow = Record<string, string | number | null | undefined>;

const LOAD_AXIS_DOMAIN: [number, (dataMax: number) => number] = [
  0,
  (dataMax: number) => Math.max(1, Math.ceil((Number.isFinite(dataMax) ? dataMax : 0) * 1.2)),
];
const CHART_MARGIN = { top: 10, right: 12, left: 0, bottom: 0 };
const TOOLTIP_STYLE = {
  borderRadius: 10,
  border: '1px solid #e4e4e7',
  fontSize: 12,
  boxShadow: '0 4px 12px rgba(0,0,0,0.06)',
};

/**
 * Tight, clean Y-axis domain & evenly spaced ticks (mirrors MijiaPage).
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
  const targetTop = dataMax + span * 0.05;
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

function buildTightSensorAxis(
  rows: ChartRow[],
  keys: string[],
  fallbackKey: string,
  integerOnly: boolean,
  minPad: number,
  defaultMax: number,
): { domain: [number, number]; ticks: number[] } {
  let minV = Number.POSITIVE_INFINITY;
  let maxV = Number.NEGATIVE_INFINITY;
  const activeKeys = keys.length > 0 ? keys : [fallbackKey];

  for (const row of rows) {
    for (const k of activeKeys) {
      const v = row[k];
      if (typeof v === 'number' && Number.isFinite(v)) {
        if (v < minV) minV = v;
        if (v > maxV) maxV = v;
      }
    }
  }

  if (!Number.isFinite(minV) || !Number.isFinite(maxV)) {
    return buildNiceAxis(defaultMax, 0, integerOnly);
  }
  const span = Math.max(maxV - minV, minPad);
  const pad = Math.max(minPad, integerOnly ? Math.ceil(span * 0.18) : span * 0.15);
  const floor = Math.max(0, integerOnly ? Math.floor(minV - pad) : Math.floor((minV - pad) * 10) / 10);
  const ceil = integerOnly ? Math.ceil(maxV + pad) : maxV + pad;
  return buildNiceAxis(ceil, floor, integerOnly);
}

interface ByteAxisSpec {
  domain: [number, number];
  ticks: number[];
  formatTick: (bytes: number) => string;
}

const BINARY_UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
const DECIMAL_UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
const BPS_UNITS = ['B/s', 'KB/s', 'MB/s', 'GB/s', 'TB/s'];

function pickByteUnit(maxVal: number, base: 1000 | 1024, units: string[]): { factor: number; unit: string } {
  if (!Number.isFinite(maxVal) || maxVal <= 0) {
    return { factor: 1, unit: units[0] };
  }
  const idx = Math.min(units.length - 1, Math.floor(Math.log(maxVal) / Math.log(base)));
  return { factor: Math.pow(base, idx), unit: units[idx] };
}

function decimalsForTickStep(stepInUnit: number, isBaseUnit: boolean): number {
  if (isBaseUnit) return 0;
  if (!Number.isFinite(stepInUnit) || stepInUnit <= 0) return 1;
  if (stepInUnit < 0.05) return 3;
  if (stepInUnit < 0.5) return 2;
  if (stepInUnit < 5) return 1;
  return 0;
}

/**
 * Builds crisp, duplicate-free Y-axis ticks in the chosen byte unit (e.g. GiB / GB / MB/s)
 * with either tight dynamic floor or 0-based floor.
 */
function buildByteAxis(
  minBytes: number,
  maxBytes: number,
  base: 1000 | 1024,
  units: string[],
  tightFloor: boolean,
  minSpanBytes: number,
  hardCeilingBytes?: number,
): ByteAxisSpec {
  const safeMax = Number.isFinite(maxBytes) && maxBytes > 0 ? maxBytes : minSpanBytes;
  const safeMin = Number.isFinite(minBytes) && minBytes >= 0 ? minBytes : 0;
  const { factor, unit } = pickByteUnit(safeMax, base, units);
  const isBase = factor === 1;

  let loUnit = 0;
  let hiUnit = safeMax / factor;

  if (tightFloor) {
    const rawSpan = Math.max(safeMax - safeMin, minSpanBytes);
    const pad = rawSpan * 0.18;
    const loBytes = Math.max(0, safeMin - pad);
    const hiBytes =
      hardCeilingBytes && hardCeilingBytes > 0
        ? Math.min(hardCeilingBytes, safeMax + pad)
        : safeMax + pad;
    loUnit = loBytes / factor;
    hiUnit = Math.max(loUnit + minSpanBytes / factor, hiBytes / factor);
  }

  const axis = buildNiceAxis(hiUnit, tightFloor ? loUnit : 0, isBase);
  const stepUnit =
    axis.ticks.length >= 2 ? Math.abs(axis.ticks[1] - axis.ticks[0]) : hiUnit / 4;
  const dec = decimalsForTickStep(stepUnit, isBase);

  return {
    domain: [axis.domain[0] * factor, axis.domain[1] * factor],
    ticks: axis.ticks.map((t) => t * factor),
    formatTick: (val: number) => {
      if (!Number.isFinite(val)) return `0 ${unit}`;
      if (val <= 0) return `0 ${unit}`;
      return `${(val / factor).toFixed(dec)} ${unit}`;
    },
  };
}

/**
 * Centered triangular weighted moving average to soften bursty packet spikes
 * while preserving trend peaks and endpoint alignment.
 */
function smoothNumericSeries(values: number[]): number[] {
  const n = values.length;
  if (n < 4) return values;
  const weights = n >= 7 ? [1, 2, 3, 2, 1] : [1, 2, 1];
  const half = Math.floor(weights.length / 2);
  return values.map((_, i) => {
    let sum = 0;
    let wSum = 0;
    for (let k = -half; k <= half; k++) {
      const idx = i + k;
      if (idx >= 0 && idx < n) {
        const w = weights[k + half];
        sum += values[idx] * w;
        wSum += w;
      }
    }
    return wSum > 0 ? Math.round(sum / wSum) : values[i];
  });
}

const ProbeHistoryCharts = memo(function ProbeHistoryCharts({
  chartRows,
  tz,
  totals,
  memTotalBytes,
  diskTotalBytes,
  diskKeys,
  tempKeys,
  powerKeys,
  showDiskIOChart,
  showTempChart,
  showPowerChart,
}: {
  chartRows: ChartRow[];
  tz: string;
  totals?: {
    rx_bytes_delta: number;
    tx_bytes_delta: number;
    disk_read_bytes_delta: number;
    disk_write_bytes_delta: number;
  };
  memTotalBytes: number;
  diskTotalBytes: number;
  diskKeys: string[];
  tempKeys: string[];
  powerKeys: string[];
  showDiskIOChart: boolean;
  showTempChart: boolean;
  showPowerChart: boolean;
}) {
  const [sensorFocus, setSensorFocus] = useState<'temp' | 'power' | null>(null);

  const tooltipLabelFormatter = (_: unknown, payload: ReadonlyArray<{ payload?: ChartRow }>) => {
    const ts = payload?.[0]?.payload?.ts;
    return typeof ts === 'string' ? formatTooltipTime(ts, tz) : '';
  };

  // Physical RAM tight dynamic byte axis (binary GiB/MiB, no percentage)
  const memAxis = useMemo(() => {
    let minV = Number.POSITIVE_INFINITY;
    let maxV = 0;
    for (const r of chartRows) {
      const v = r.memUsedBytes;
      if (typeof v === 'number' && Number.isFinite(v)) {
        if (v < minV) minV = v;
        if (v > maxV) maxV = v;
      }
    }
    if (!Number.isFinite(minV)) minV = 0;
    const minSpan = Math.max(16 * 1024 * 1024, memTotalBytes * 0.02);
    return buildByteAxis(minV, maxV, 1024, BINARY_UNITS, true, minSpan, memTotalBytes || undefined);
  }, [chartRows, memTotalBytes]);

  // Order disks largest-first so the stacked rainbow bands have a stable base
  const orderedDiskKeys = useMemo(() => {
    if (diskKeys.length <= 1) return diskKeys;
    const latest = new Map<string, number>();
    for (let i = chartRows.length - 1; i >= 0; i--) {
      const row = chartRows[i];
      for (const k of diskKeys) {
        if (!latest.has(k)) {
          const u = row[`d_${k}`];
          if (typeof u === 'number' && Number.isFinite(u)) {
            latest.set(k, u);
          }
        }
      }
      if (latest.size === diskKeys.length) break;
    }
    return [...diskKeys].sort((a, b) => (latest.get(b) ?? 0) - (latest.get(a) ?? 0));
  }, [chartRows, diskKeys]);

  // Disk space byte axis: 0-based for multi-disk rainbow stack (preserves exact share proportions),
  // tight dynamic floor for single-disk view so subtle growth stays clearly visible.
  const diskSpaceAxis = useMemo(() => {
    const isStackedMulti = orderedDiskKeys.length > 1;
    let minV = Number.POSITIVE_INFINITY;
    let maxV = 0;
    for (const r of chartRows) {
      let totalUsed = typeof r.diskUsedBytes === 'number' && Number.isFinite(r.diskUsedBytes) ? r.diskUsedBytes : 0;
      if (isStackedMulti) {
        let sum = 0;
        for (const k of orderedDiskKeys) {
          const u = r[`d_${k}`];
          if (typeof u === 'number' && Number.isFinite(u) && u > 0) sum += u;
        }
        if (sum > totalUsed) totalUsed = sum;
      }
      if (totalUsed >= 0) {
        if (totalUsed < minV) minV = totalUsed;
        if (totalUsed > maxV) maxV = totalUsed;
      }
    }
    if (!Number.isFinite(minV)) minV = 0;
    const minSpan = Math.max(1_000_000, maxV * 0.005);
    return buildByteAxis(
      isStackedMulti ? 0 : minV,
      maxV,
      1000,
      DECIMAL_UNITS,
      !isStackedMulti,
      minSpan,
      diskTotalBytes || undefined,
    );
  }, [chartRows, orderedDiskKeys, diskTotalBytes]);

  // Net disk space delta over the displayed time window
  const diskSpaceDelta = useMemo(() => {
    let first: number | null = null;
    let last: number | null = null;
    for (const r of chartRows) {
      const v = r.diskUsedBytes;
      if (typeof v === 'number' && Number.isFinite(v)) {
        if (first === null) first = v;
        last = v;
      }
    }
    if (first === null || last === null) return null;
    return last - first;
  }, [chartRows]);

  // Disk I/O speed axis (0-based, KB/s / MB/s)
  const diskIOAxis = useMemo(() => {
    let maxV = 0;
    for (const r of chartRows) {
      const rd = typeof r.diskReadBps === 'number' ? r.diskReadBps : 0;
      const wr = typeof r.diskWriteBps === 'number' ? r.diskWriteBps : 0;
      if (rd > maxV) maxV = rd;
      if (wr > maxV) maxV = wr;
    }
    return buildByteAxis(0, maxV, 1024, BPS_UNITS, false, 1024);
  }, [chartRows]);

  // Network speed axis (0-based, KB/s / MB/s)
  const speedAxis = useMemo(() => {
    let maxV = 0;
    for (const r of chartRows) {
      const rx = typeof r.rxBps === 'number' ? r.rxBps : 0;
      const tx = typeof r.txBps === 'number' ? r.txBps : 0;
      if (rx > maxV) maxV = rx;
      if (tx > maxV) maxV = tx;
    }
    return buildByteAxis(0, maxV, 1024, BPS_UNITS, false, 1024);
  }, [chartRows]);

  // Combined Temperature & Power tight axes
  const tempAxis = useMemo(
    () =>
      buildTightSensorAxis(
        chartRows,
        tempKeys.map((k) => `t_${k}`),
        'tempAvg',
        true,
        2,
        60,
      ),
    [chartRows, tempKeys],
  );

  const powerAxis = useMemo(
    () =>
      buildTightSensorAxis(
        chartRows,
        powerKeys.map((k) => `p_${k}`),
        'powerAvg',
        false,
        1,
        50,
      ),
    [chartRows, powerKeys],
  );

  const showSensorChart = showTempChart || showPowerChart;
  const bothTempAndPower = showTempChart && showPowerChart;
  const tempDimmed = bothTempAndPower && sensorFocus === 'power';
  const powerDimmed = bothTempAndPower && sensorFocus === 'temp';
  const tempFocused = bothTempAndPower && sensorFocus === 'temp';
  const powerFocused = bothTempAndPower && sensorFocus === 'power';

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      {/* 1. CPU & Load */}
      <div className="yd-card p-4">
        <div className="mb-3 flex items-center justify-between">
          <span className="text-sm font-semibold text-zinc-800">CPU 使用率与系统负载</span>
          <span className="text-xs text-zinc-400">均值 % / Load 1·5</span>
        </div>
        <div className="h-56">
          <ResponsiveContainer width="100%" height="100%">
            <ComposedChart data={chartRows} margin={CHART_MARGIN}>
              <CartesianGrid strokeDasharray="3 3" stroke="#e4e4e7" vertical={false} />
              <XAxis
                dataKey="label"
                tick={{ fontSize: 11, fill: '#71717a' }}
                tickLine={false}
                axisLine={false}
                minTickGap={24}
              />
              <YAxis
                yAxisId="pct"
                domain={[0, 100]}
                padding={{ top: 6, bottom: 4 }}
                tick={{ fontSize: 11, fill: '#71717a' }}
                tickLine={false}
                axisLine={false}
                tickFormatter={(v) => `${v}%`}
                width={42}
              />
              <YAxis
                yAxisId="load"
                orientation="right"
                domain={LOAD_AXIS_DOMAIN}
                allowDecimals={false}
                padding={{ top: 6, bottom: 4 }}
                tick={{ fontSize: 11, fill: '#71717a' }}
                tickLine={false}
                axisLine={false}
                width={32}
              />
              <Tooltip labelFormatter={tooltipLabelFormatter} contentStyle={TOOLTIP_STYLE} />
              <Legend wrapperStyle={{ fontSize: 11 }} />
              <Area
                yAxisId="pct"
                type="monotone"
                dataKey="cpuAvg"
                name="CPU %"
                stroke="#0284c7"
                fill="#bae6fd"
                fillOpacity={0.35}
                strokeWidth={2}
                dot={false}
                isAnimationActive={false}
              />
              <Line
                yAxisId="load"
                type="monotone"
                dataKey="load1"
                name="Load 1m"
                stroke="#f59e0b"
                strokeWidth={1.75}
                dot={false}
                isAnimationActive={false}
              />
              <Line
                yAxisId="load"
                type="monotone"
                dataKey="load5"
                name="Load 5m"
                stroke="#8b5cf6"
                strokeWidth={1.3}
                strokeDasharray="4 2"
                dot={false}
                isAnimationActive={false}
              />
            </ComposedChart>
          </ResponsiveContainer>
        </div>
      </div>

      {/* 2. Physical RAM Usage (independent, actual capacity, no %) */}
      <div className="yd-card p-4">
        <div className="mb-3 flex items-center justify-between gap-2">
          <span className="text-sm font-semibold text-zinc-800">物理内存用量</span>
          {memTotalBytes > 0 && (
            <span className="font-mono text-xs text-zinc-400">
              总计 {formatBytes(memTotalBytes)}
            </span>
          )}
        </div>
        <div className="h-56">
          <ResponsiveContainer width="100%" height="100%">
            <AreaChart data={chartRows} margin={CHART_MARGIN}>
              <CartesianGrid strokeDasharray="3 3" stroke="#e4e4e7" vertical={false} />
              <XAxis
                dataKey="label"
                tick={{ fontSize: 11, fill: '#71717a' }}
                tickLine={false}
                axisLine={false}
                minTickGap={24}
              />
              <YAxis
                domain={memAxis.domain}
                ticks={memAxis.ticks}
                padding={{ top: 6, bottom: 4 }}
                tick={{ fontSize: 11, fill: '#71717a' }}
                tickLine={false}
                axisLine={false}
                tickFormatter={(v) => memAxis.formatTick(Number(v))}
                width={68}
              />
              <Tooltip
                labelFormatter={tooltipLabelFormatter}
                formatter={(val, name, item) => {
                  const used = Number(val ?? 0);
                  const total = Number((item?.payload as ChartRow | undefined)?.memTotalBytes ?? memTotalBytes);
                  return [
                    total > 0 ? `${formatBytes(used)} / ${formatBytes(total)}` : formatBytes(used),
                    name,
                  ];
                }}
                contentStyle={TOOLTIP_STYLE}
              />
              <Legend wrapperStyle={{ fontSize: 11 }} />
              <Area
                type="monotone"
                dataKey="memUsedBytes"
                name="已用内存"
                stroke="#10b981"
                fill="#d1fae5"
                fillOpacity={0.38}
                strokeWidth={2}
                dot={false}
                connectNulls
                isAnimationActive={false}
              />
            </AreaChart>
          </ResponsiveContainer>
        </div>
      </div>

      {/* 3. Disk Space History (stacked rainbow AreaChart: top edge = total usage, bands = per-disk share) */}
      <div className="yd-card p-4">
        <div className="mb-3 flex items-center justify-between gap-2">
          <span className="text-sm font-semibold text-zinc-800">磁盘空间历史</span>
          <div className="flex items-center gap-2 font-mono text-xs">
            {diskSpaceDelta !== null && (
              <span
                className={
                  diskSpaceDelta > 0
                    ? 'text-amber-600'
                    : diskSpaceDelta < 0
                      ? 'text-emerald-600'
                      : 'text-zinc-400'
                }
              >
                {formatSignedDiskBytes(diskSpaceDelta)}
              </span>
            )}
            {diskTotalBytes > 0 && (
              <span className="text-zinc-400">总计 {formatDiskBytes(diskTotalBytes)}</span>
            )}
          </div>
        </div>
        <div className="h-56">
          <ResponsiveContainer width="100%" height="100%">
            <AreaChart data={chartRows} margin={CHART_MARGIN}>
              <CartesianGrid strokeDasharray="3 3" stroke="#e4e4e7" vertical={false} />
              <XAxis
                dataKey="label"
                tick={{ fontSize: 11, fill: '#71717a' }}
                tickLine={false}
                axisLine={false}
                minTickGap={24}
              />
              <YAxis
                domain={diskSpaceAxis.domain}
                ticks={diskSpaceAxis.ticks}
                padding={{ top: 6, bottom: 4 }}
                tick={{ fontSize: 11, fill: '#71717a' }}
                tickLine={false}
                axisLine={false}
                tickFormatter={(v) => diskSpaceAxis.formatTick(Number(v))}
                width={74}
              />
              <Tooltip
                content={({ active, payload }) => {
                  if (!active || !payload || payload.length === 0) return null;
                  const row = payload[0]?.payload as ChartRow | undefined;
                  if (!row) return null;
                  const total =
                    typeof row.diskTotalBytes === 'number' && row.diskTotalBytes > 0
                      ? row.diskTotalBytes
                      : diskTotalBytes;
                  const perDisk = orderedDiskKeys
                    .map((k, idx) => {
                      const du = row[`d_${k}`];
                      if (typeof du !== 'number' || !Number.isFinite(du)) return null;
                      return {
                        device: k,
                        used: du,
                        color: DISK_COLORS[idx % DISK_COLORS.length],
                      };
                    })
                    .filter((x): x is { device: string; used: number; color: string } => x !== null);
                  const sumDiskUsed = perDisk.reduce((acc, it) => acc + Math.max(0, it.used), 0);
                  const used =
                    sumDiskUsed > 0
                      ? sumDiskUsed
                      : typeof row.diskUsedBytes === 'number'
                        ? row.diskUsedBytes
                        : 0;

                  return (
                    <div className="rounded-[10px] border border-zinc-200 bg-white px-3 py-2 text-xs shadow-[0_4px_12px_rgba(0,0,0,0.06)] space-y-1.5">
                      <div className="text-zinc-500">
                        {typeof row.ts === 'string' ? formatTooltipTime(row.ts, tz) : ''}
                      </div>
                      <div className="flex items-center justify-between gap-4 font-mono">
                        <span className="font-sans text-zinc-600">总已用</span>
                        <span className="font-medium text-zinc-900">
                          {total > 0
                            ? `${formatDiskBytes(used)} / ${formatDiskBytes(total)}`
                            : formatDiskBytes(used)}
                        </span>
                      </div>
                      {perDisk.length > 0 && (
                        <div className="border-t border-zinc-100 pt-1.5 space-y-1">
                          {perDisk.map((d) => {
                            const share = sumDiskUsed > 0 ? (d.used / sumDiskUsed) * 100 : 0;
                            return (
                              <div key={d.device} className="flex items-center justify-between gap-4 font-mono">
                                <span className="inline-flex items-center gap-1.5 text-zinc-600">
                                  <span
                                    className="h-2 w-2 shrink-0 rounded-full"
                                    style={{ backgroundColor: d.color }}
                                  />
                                  {d.device}
                                </span>
                                <span className="text-zinc-700">
                                  {formatDiskBytes(d.used)}{' '}
                                  <span className="text-zinc-400">({share.toFixed(1)}%)</span>
                                </span>
                              </div>
                            );
                          })}
                        </div>
                      )}
                    </div>
                  );
                }}
              />
              <Legend wrapperStyle={{ fontSize: 11 }} />
              {orderedDiskKeys.length > 0 ? (
                orderedDiskKeys.map((k, idx) => {
                  const color = DISK_COLORS[idx % DISK_COLORS.length];
                  return (
                    <Area
                      key={k}
                      type="monotone"
                      stackId="disk"
                      dataKey={`d_${k}`}
                      name={k}
                      stroke={color}
                      fill={color}
                      fillOpacity={0.34}
                      strokeWidth={1.75}
                      dot={false}
                      connectNulls
                      isAnimationActive={false}
                    />
                  );
                })
              ) : (
                <Area
                  type="monotone"
                  dataKey="diskUsedBytes"
                  name="总已用空间"
                  stroke="#6366f1"
                  fill="#e0e7ff"
                  fillOpacity={0.35}
                  strokeWidth={2}
                  dot={false}
                  connectNulls
                  isAnimationActive={false}
                />
              )}
            </AreaChart>
          </ResponsiveContainer>
        </div>
      </div>

      {/* 4. Disk Read/Write Speed (symmetric with Network Speed; auto-hidden when no disk I/O) */}
      {showDiskIOChart && (
        <div className="yd-card p-4">
          <div className="mb-3 flex items-center justify-between gap-2">
            <span className="text-sm font-semibold text-zinc-800">磁盘读写速率</span>
            {totals && (
              <span className="font-mono text-xs text-zinc-500">
                读 {formatDiskBytes(totals.disk_read_bytes_delta)} · 写{' '}
                {formatDiskBytes(totals.disk_write_bytes_delta)}
              </span>
            )}
          </div>
          <div className="h-56">
            <ResponsiveContainer width="100%" height="100%">
              <AreaChart data={chartRows} margin={CHART_MARGIN}>
                <CartesianGrid strokeDasharray="3 3" stroke="#e4e4e7" vertical={false} />
                <XAxis
                  dataKey="label"
                  tick={{ fontSize: 11, fill: '#71717a' }}
                  tickLine={false}
                  axisLine={false}
                  minTickGap={24}
                />
                <YAxis
                  domain={diskIOAxis.domain}
                  ticks={diskIOAxis.ticks}
                  padding={{ top: 6, bottom: 4 }}
                  tick={{ fontSize: 11, fill: '#71717a' }}
                  tickLine={false}
                  axisLine={false}
                  tickFormatter={(v) => diskIOAxis.formatTick(Number(v))}
                  width={76}
                />
                <Tooltip
                  labelFormatter={tooltipLabelFormatter}
                  formatter={(val, name) => [formatBps(Number(val)), name]}
                  contentStyle={TOOLTIP_STYLE}
                />
                <Legend wrapperStyle={{ fontSize: 11 }} />
                <Area
                  type="monotone"
                  dataKey="diskReadBps"
                  name="读速率"
                  stroke="#10b981"
                  fill="#a7f3d0"
                  fillOpacity={0.24}
                  strokeWidth={2}
                  dot={false}
                  connectNulls
                  isAnimationActive={false}
                />
                <Area
                  type="monotone"
                  dataKey="diskWriteBps"
                  name="写速率"
                  stroke="#0284c7"
                  fill="#bae6fd"
                  fillOpacity={0.24}
                  strokeWidth={2}
                  dot={false}
                  connectNulls
                  isAnimationActive={false}
                />
              </AreaChart>
            </ResponsiveContainer>
          </div>
        </div>
      )}

      {/* 5. Network Speed (area = visual volume integral + exact window total badge in header) */}
      <div className="yd-card p-4">
        <div className="mb-3 flex items-center justify-between gap-2">
          <span className="text-sm font-semibold text-zinc-800">网络上下行速率</span>
          {totals && (
            <span className="font-mono text-xs text-zinc-500">
              ↓ {formatBytes(totals.rx_bytes_delta)} · ↑ {formatBytes(totals.tx_bytes_delta)}
            </span>
          )}
        </div>
        <div className="h-56">
          <ResponsiveContainer width="100%" height="100%">
            <AreaChart data={chartRows} margin={CHART_MARGIN}>
              <CartesianGrid strokeDasharray="3 3" stroke="#e4e4e7" vertical={false} />
              <XAxis
                dataKey="label"
                tick={{ fontSize: 11, fill: '#71717a' }}
                tickLine={false}
                axisLine={false}
                minTickGap={24}
              />
              <YAxis
                domain={speedAxis.domain}
                ticks={speedAxis.ticks}
                padding={{ top: 6, bottom: 4 }}
                tick={{ fontSize: 11, fill: '#71717a' }}
                tickLine={false}
                axisLine={false}
                tickFormatter={(v) => speedAxis.formatTick(Number(v))}
                width={76}
              />
              <Tooltip
                labelFormatter={tooltipLabelFormatter}
                formatter={(val, name) => [formatBps(Number(val)), name]}
                contentStyle={TOOLTIP_STYLE}
              />
              <Legend wrapperStyle={{ fontSize: 11 }} />
              <Area
                type="monotone"
                dataKey="rxBps"
                name="下行速率"
                stroke="#10b981"
                fill="#a7f3d0"
                fillOpacity={0.24}
                strokeWidth={2}
                dot={false}
                connectNulls
                isAnimationActive={false}
              />
              <Area
                type="monotone"
                dataKey="txBps"
                name="上行速率"
                stroke="#0284c7"
                fill="#bae6fd"
                fillOpacity={0.24}
                strokeWidth={2}
                dot={false}
                connectNulls
                isAnimationActive={false}
              />
            </AreaChart>
          </ResponsiveContainer>
        </div>
      </div>

      {/* 6. Merged Hardware Temperature & Power (dual Y-axis, CPU & GPU only) */}
      {showSensorChart && (
        <div className="yd-card p-4">
          <div className="mb-3 flex items-center justify-between gap-2">
            <span className="text-sm font-semibold text-zinc-800">
              {bothTempAndPower
                ? '硬件温度与功率'
                : showTempChart
                  ? '硬件温度'
                  : '硬件功率'}
            </span>
          </div>
          <div className="h-56">
            <ResponsiveContainer width="100%" height="100%">
              <ComposedChart data={chartRows} margin={CHART_MARGIN}>
                <CartesianGrid strokeDasharray="3 3" stroke="#e4e4e7" vertical={false} />
                <XAxis
                  dataKey="label"
                  tick={{ fontSize: 11, fill: '#71717a' }}
                  tickLine={false}
                  axisLine={false}
                  minTickGap={24}
                />
                {showTempChart && (
                  <YAxis
                    yAxisId="temp"
                    domain={tempAxis.domain}
                    ticks={tempAxis.ticks}
                    padding={{ top: 6, bottom: 4 }}
                    tick={{
                      fontSize: 11,
                      fill: tempDimmed ? '#d4d4d8' : tempFocused ? '#d97706' : '#71717a',
                    }}
                    tickLine={false}
                    axisLine={false}
                    tickFormatter={(v) => `${v} ℃`}
                    width={50}
                  />
                )}
                {showPowerChart && (
                  <YAxis
                    yAxisId="power"
                    orientation={showTempChart ? 'right' : 'left'}
                    domain={powerAxis.domain}
                    ticks={powerAxis.ticks}
                    padding={{ top: 6, bottom: 4 }}
                    tick={{
                      fontSize: 11,
                      fill: powerDimmed ? '#d4d4d8' : powerFocused ? '#0284c7' : '#71717a',
                    }}
                    tickLine={false}
                    axisLine={false}
                    tickFormatter={(v) => `${v} W`}
                    width={52}
                  />
                )}
                <Tooltip
                  labelFormatter={tooltipLabelFormatter}
                  formatter={(val, name, item) => {
                    const dk = String(item?.dataKey ?? '');
                    const isPower = dk === 'powerAvg' || dk.startsWith('p_');
                    return [isPower ? `${val} W` : `${val} ℃`, name];
                  }}
                  contentStyle={TOOLTIP_STYLE}
                />
                <Legend wrapperStyle={{ fontSize: 11 }} />
                {showTempChart &&
                  (tempKeys.length > 0 ? (
                    tempKeys.map((k, idx) => (
                      <Line
                        key={`t_${k}`}
                        yAxisId="temp"
                        type="monotone"
                        dataKey={`t_${k}`}
                        name={formatSensorDisplayName(k, 'temp')}
                        stroke={
                          bothTempAndPower
                            ? TEMP_COLORS[idx % TEMP_COLORS.length]
                            : SENSOR_COLORS[idx % SENSOR_COLORS.length]
                        }
                        strokeWidth={tempFocused ? 2.4 : tempDimmed ? 1.1 : 1.85}
                        strokeOpacity={tempDimmed ? 0.18 : 1}
                        dot={false}
                        connectNulls
                        isAnimationActive={false}
                      />
                    ))
                  ) : (
                    <Line
                      yAxisId="temp"
                      type="monotone"
                      dataKey="tempAvg"
                      name="主温度"
                      stroke="#f59e0b"
                      strokeWidth={tempFocused ? 2.4 : tempDimmed ? 1.1 : 2}
                      strokeOpacity={tempDimmed ? 0.18 : 1}
                      dot={false}
                      connectNulls
                      isAnimationActive={false}
                    />
                  ))}
                {showPowerChart &&
                  (powerKeys.length > 0 ? (
                    powerKeys.map((k, idx) => (
                      <Line
                        key={`p_${k}`}
                        yAxisId="power"
                        type="monotone"
                        dataKey={`p_${k}`}
                        name={formatSensorDisplayName(k, 'power')}
                        stroke={
                          bothTempAndPower
                            ? POWER_COLORS[idx % POWER_COLORS.length]
                            : SENSOR_COLORS[idx % SENSOR_COLORS.length]
                        }
                        strokeWidth={powerFocused ? 2.4 : powerDimmed ? 1.1 : 1.85}
                        strokeOpacity={powerDimmed ? 0.18 : 1}
                        strokeDasharray={bothTempAndPower ? '4 2' : undefined}
                        dot={false}
                        connectNulls
                        isAnimationActive={false}
                      />
                    ))
                  ) : (
                    <Line
                      yAxisId="power"
                      type="monotone"
                      dataKey="powerAvg"
                      name="总功率"
                      stroke="#0284c7"
                      strokeWidth={powerFocused ? 2.4 : powerDimmed ? 1.1 : 2}
                      strokeOpacity={powerDimmed ? 0.18 : 1}
                      strokeDasharray={bothTempAndPower ? '4 2' : undefined}
                      dot={false}
                      connectNulls
                      isAnimationActive={false}
                    />
                  ))}
              </ComposedChart>
            </ResponsiveContainer>
          </div>

          {bothTempAndPower && (
            <div className="mt-2.5 flex flex-wrap items-center justify-center gap-2">
              <button
                type="button"
                onClick={() => setSensorFocus((cur) => (cur === 'temp' ? null : 'temp'))}
                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] transition-all cursor-pointer ${
                  tempFocused
                    ? 'border-amber-300 bg-amber-50 text-amber-700 font-medium'
                    : tempDimmed
                      ? 'border-zinc-200 bg-white text-zinc-400 opacity-50 hover:opacity-85'
                      : 'border-zinc-200 bg-white text-zinc-600 hover:border-zinc-300'
                }`}
              >
                <span className="h-2 w-2 rounded-full bg-amber-500" />
                仅看温度 (℃)
              </button>
              <button
                type="button"
                onClick={() => setSensorFocus((cur) => (cur === 'power' ? null : 'power'))}
                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] transition-all cursor-pointer ${
                  powerFocused
                    ? 'border-sky-300 bg-sky-50 text-sky-700 font-medium'
                    : powerDimmed
                      ? 'border-zinc-200 bg-white text-zinc-400 opacity-50 hover:opacity-85'
                      : 'border-zinc-200 bg-white text-zinc-600 hover:border-zinc-300'
                }`}
              >
                <span className="h-2 w-2 rounded-full bg-sky-600" />
                仅看功率 (W)
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
});

export default function ProbeDetailPage() {
  const { nodeId = '' } = useParams<{ nodeId: string }>();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const tz = useUserTimezone();
  const todayISO = getDateOffsetISOInTimezone(0, tz);

  const [preset, setPreset] = useState<HistoryRange | null>('1h');
  const [startDate, setStartDate] = useState<string>(() => getDateOffsetISOInTimezone(0, tz));
  const [endDate, setEndDate] = useState<string>(() => getDateOffsetISOInTimezone(0, tz));
  const [revealV4, setRevealV4] = useState(false);
  const [revealV6, setRevealV6] = useState(false);
  const [copiedIp, setCopiedIp] = useState<string | null>(null);
  const [editOpen, setEditOpen] = useState(false);
  const [trafficOpen, setTrafficOpen] = useState(false);
  const [installOpen, setInstallOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [formError, setFormError] = useState('');

  const applyPreset = (next: HistoryRange) => {
    setPreset(next);
    const { start, end } = computePresetDates(next, tz);
    setStartDate(start);
    setEndDate(end);
  };

  const revealIp = revealV4 || revealV6;

  useEffect(() => {
    setRevealV4(false);
    setRevealV6(false);
  }, [nodeId]);

  const {
    data: detailData,
    isLoading: detailLoading,
    error: detailError,
  } = useQuery({
    queryKey: ['probe', 'detail', nodeId, revealIp],
    queryFn: () => probeApi.getNodeDetail(nodeId, revealIp),
    enabled: Boolean(nodeId),
    refetchInterval: 5_000,
    refetchIntervalInBackground: false,
  });

  const { data: historyData, isLoading: historyLoading } = useQuery({
    queryKey: ['probe', 'history', nodeId, preset, startDate, endDate, tz],
    queryFn: () =>
      preset !== null
        ? probeApi.getHistory(nodeId, { range: preset, tz })
        : probeApi.getHistory(nodeId, { start: startDate, end: endDate, tz }),
    enabled: Boolean(nodeId) && (preset !== null || Boolean(startDate && endDate)),
    refetchInterval: preset === '1h' ? 10_000 : preset !== null || endDate === todayISO ? 60_000 : false,
    refetchIntervalInBackground: false,
  });

  // Live SSE updates merged seamlessly into detail view
  useEffect(() => {
    if (!nodeId) return;
    return subscribeProbeStream({
      onEvent: (ev: ProbeStreamEvent) => {
        if ((ev.type === 'tick' || ev.type === 'snapshot') && ev.nodes) {
          const hit = ev.nodes.find((n) => n.node_id === nodeId);
          if (!hit) return;
          qc.setQueryData<NodeDetailResponse>(['probe', 'detail', nodeId, revealIp], (prev) => {
            if (!prev) return prev;
            return {
              node: {
                ...prev.node,
                ...hit,
              },
            };
          });
        } else if (ev.type === 'node_deleted' && ev.node_id === nodeId) {
          navigate('/probe');
        }
      },
    });
  }, [nodeId, revealIp, qc, navigate]);

  const updateMut = useMutation({
    mutationFn: (v: { name: string; custom_region: string }) =>
      probeApi.updateNode(nodeId, {
        name: v.name,
        custom_region: v.custom_region,
      }),
    onSuccess: () => {
      setFormError('');
      setEditOpen(false);
      void qc.invalidateQueries({ queryKey: ['probe', 'detail', nodeId] });
      void qc.invalidateQueries({ queryKey: ['probe', 'nodes'] });
      void qc.invalidateQueries({ queryKey: ['auth', 'api-keys', 'schema'] });
    },
    onError: (err: Error) => setFormError(err.message),
  });

  const trafficMut = useMutation({
    mutationFn: (v: { rx: number; tx: number }) =>
      probeApi.setTraffic(nodeId, { total_rx_bytes: v.rx, total_tx_bytes: v.tx }),
    onSuccess: () => {
      setFormError('');
      setTrafficOpen(false);
      qc.invalidateQueries({ queryKey: ['probe', 'detail', nodeId] });
      qc.invalidateQueries({ queryKey: ['probe', 'nodes'] });
    },
    onError: (err: Error) => setFormError(err.message),
  });

  const deleteMut = useMutation({
    mutationFn: async (revokeKeyIds: number[]) => {
      await probeApi.deleteNode(nodeId);
      for (const keyId of revokeKeyIds) {
        try {
          await coreApi.deleteAPIKey(keyId);
        } catch {
          // best-effort cleanup
        }
      }
    },
    onSuccess: () => {
      setFormError('');
      setDeleteOpen(false);
      void qc.invalidateQueries({ queryKey: ['probe', 'nodes'] });
      void qc.invalidateQueries({ queryKey: ['auth', 'api-keys'] });
      void qc.invalidateQueries({ queryKey: ['auth', 'api-keys', 'schema'] });
      navigate('/probe');
    },
    onError: (err: Error) => setFormError(err.message),
  });

  const copyPublicIP = async (kind: 'v4' | 'v6') => {
    try {
      let plain = kind === 'v4' ? detailData?.node.public_ipv4 : detailData?.node.public_ipv6;
      if (!plain) {
        const fresh = await probeApi.getNodeDetail(nodeId, true);
        plain = kind === 'v4' ? fresh.node.public_ipv4 : fresh.node.public_ipv6;
      }
      if (!plain) return;
      await navigator.clipboard.writeText(plain);
      setCopiedIp(kind);
      setTimeout(() => setCopiedIp((cur) => (cur === kind ? null : cur)), 1800);
    } catch {
      // ignore
    }
  };

  const chartRows = useMemo(() => {
    const pts = historyData?.points ?? [];
    const gran = historyData?.granularity ?? 'minute';
    const rxBpsSmoothed = smoothNumericSeries(
      pts.map((p) => (gran !== 'raw' && p.net_rx_bps_p95 > 0 ? p.net_rx_bps_p95 : p.net_rx_bps_avg)),
    );
    const txBpsSmoothed = smoothNumericSeries(
      pts.map((p) => (gran !== 'raw' && p.net_tx_bps_p95 > 0 ? p.net_tx_bps_p95 : p.net_tx_bps_avg)),
    );
    const diskReadSmoothed = smoothNumericSeries(
      pts.map((p) =>
        gran !== 'raw' && p.disk_read_bps_p95 > 0 ? p.disk_read_bps_p95 : p.disk_read_bps_avg,
      ),
    );
    const diskWriteSmoothed = smoothNumericSeries(
      pts.map((p) =>
        gran !== 'raw' && p.disk_write_bps_p95 > 0 ? p.disk_write_bps_p95 : p.disk_write_bps_avg,
      ),
    );

    return pts.map((p, idx) => {
      const row: Record<string, string | number | null | undefined> = {
        ts: p.ts,
        label: formatChartTick(p.ts, gran, tz),
        cpuAvg: p.cpu_pct_avg,
        cpuMax: p.cpu_pct_max,
        load1: p.load_1,
        load5: p.load_5,
        load15: p.load_15,
        memUsedBytes: p.mem_used_bytes,
        memTotalBytes: p.mem_total_bytes,
        diskUsedBytes: p.disk_used_bytes,
        diskTotalBytes: p.disk_total_bytes,
        diskReadBps: diskReadSmoothed[idx],
        diskWriteBps: diskWriteSmoothed[idx],
        rxBps: rxBpsSmoothed[idx],
        txBps: txBpsSmoothed[idx],
        tempAvg: p.temp_c_avg ?? null,
        powerAvg: p.power_w_avg ?? null,
      };
      if (p.temps) {
        const bestTempPrio: Record<string, number> = {};
        for (const [rawK, v] of Object.entries(p.temps)) {
          const norm = normalizeTempKey(rawK);
          if (!norm) continue;
          if ((bestTempPrio[norm.key] ?? -1) < norm.priority) {
            bestTempPrio[norm.key] = norm.priority;
            row[`t_${norm.key}`] = v;
          }
        }
      }
      if (p.powers) {
        const bestPowerPrio: Record<string, number> = {};
        for (const [rawK, v] of Object.entries(p.powers)) {
          const norm = normalizePowerKey(rawK);
          if (!norm) continue;
          if ((bestPowerPrio[norm.key] ?? -1) < norm.priority) {
            bestPowerPrio[norm.key] = norm.priority;
            row[`p_${norm.key}`] = v;
          }
        }
      }
      if (p.disks) {
        for (const [k, snap] of Object.entries(p.disks)) {
          row[`d_${k}`] = snap.used_bytes;
          row[`dt_${k}`] = snap.total_bytes;
        }
      } else if ((historyData?.disk_keys?.length ?? 0) === 1) {
        const onlyDisk = historyData!.disk_keys[0];
        row[`d_${onlyDisk}`] = p.disk_used_bytes;
        row[`dt_${onlyDisk}`] = p.disk_total_bytes;
      }
      return row;
    });
  }, [historyData, tz]);

  const tempKeys = useMemo(() => {
    const raw = historyData?.sensor_keys.temps ?? EMPTY_KEYS;
    const seen = new Set<string>();
    const out: string[] = [];
    for (const k of raw) {
      const norm = normalizeTempKey(k);
      if (!norm || seen.has(norm.key)) continue;
      seen.add(norm.key);
      out.push(norm.key);
    }
    return out.sort();
  }, [historyData?.sensor_keys.temps]);

  const powerKeys = useMemo(() => {
    const raw = historyData?.sensor_keys.powers ?? EMPTY_KEYS;
    const seen = new Set<string>();
    const out: string[] = [];
    for (const k of raw) {
      const norm = normalizePowerKey(k);
      if (!norm || seen.has(norm.key)) continue;
      seen.add(norm.key);
      out.push(norm.key);
    }
    return out.sort();
  }, [historyData?.sensor_keys.powers]);

  if (detailLoading) {
    return <div className="yd-card h-64 animate-pulse bg-zinc-50/70" />;
  }

  if (detailError || !detailData) {
    return (
      <div className="space-y-4">
        <Link to="/probe" className="yd-btn-ghost">
          <ArrowLeft className="h-4 w-4" />
          返回探针列表
        </Link>
        <div className="yd-notice-error">
          {(detailError as Error)?.message || '节点不存在或无权访问'}
        </div>
      </div>
    );
  }

  const node = detailData.node;
  const locFull = formatLocationLabel(node.location);
  const subRegion = formatRegionWithoutCountry(node.location);
  const diskKeys = historyData?.disk_keys ?? EMPTY_KEYS;
  const hasDiskIOData =
    (historyData?.totals.disk_read_bytes_delta ?? 0) > 0 ||
    (historyData?.totals.disk_write_bytes_delta ?? 0) > 0 ||
    (historyData?.points ?? []).some((p) => p.disk_read_bps_max > 0 || p.disk_write_bps_max > 0);
  const showDiskIOChart = node.capabilities.has_disk_io || hasDiskIOData;
  const showTempChart = node.capabilities.has_temp_sensor || tempKeys.length > 0;
  const showPowerChart = node.capabilities.has_power_sensor || powerKeys.length > 0;

  // Match hardware-specific temperature & power readings directly to CPU / GPU cards
  const cpuTemp = node.online
    ? (node.sensors?.cpu_temp_c ??
      node.sensors?.temps?.find((t) =>
        /k10temp|zenpower|coretemp|cpu|pkg|tctl|tdie/i.test(`${t.key} ${t.label}`),
      )?.value_c ??
      node.stats.cpu_temp_c)
    : undefined;
  const cpuPower = node.online
    ? node.sensors?.powers?.find((p) => /rapl|cpu|pkg|zenpower/i.test(`${p.key} ${p.label}`))?.value_w
    : undefined;
  const gpuTemp = node.online
    ? node.sensors?.temps?.find((t) => /amdgpu|nvidia|gpu|nouveau|edge/i.test(`${t.key} ${t.label}`))
        ?.value_c
    : undefined;
  const gpuPower = node.online
    ? node.sensors?.powers?.find((p) => /amdgpu|nvidia|gpu|ppt/i.test(`${p.key} ${p.label}`))?.value_w
    : undefined;

  const cpuFullText = [
    node.system.cpu_model || '',
    node.system.cpu_cores > 0 ? `(${node.system.cpu_cores} 核)` : '',
  ]
    .filter(Boolean)
    .join(' ');
  const osFullText = [
    node.system.os_distro || 'Linux',
    node.system.kernel_version ? `· ${node.system.kernel_version}` : '',
    node.system.arch ? `(${node.system.arch})` : '',
    node.system.virtualization ? `· ${node.system.virtualization}` : '',
  ]
    .filter(Boolean)
    .join(' ');
  const memFullText = `${node.online ? `${formatBytes(node.stats.mem_used_bytes)} / ` : ''}${formatBytes(node.stats.mem_total_bytes)}`;

  return (
    <div className="space-y-5">
      {/* Header */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-3 min-w-0">
          <Link to="/probe" className="yd-btn-secondary shrink-0 px-2.5">
            <ArrowLeft className="h-4 w-4" />
          </Link>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <span
                className={`h-2.5 w-2.5 shrink-0 rounded-full ${
                  node.online ? 'bg-emerald-500' : 'bg-zinc-300'
                }`}
              />
              <HoverTooltip content={locFull} disabled={!locFull}>
                <span className="inline-flex shrink-0 items-center">
                  <FlagIcon location={node.location} />
                </span>
              </HoverTooltip>
              <HoverTooltip content={node.name} onlyWhenTruncated>
                <h1 className="truncate text-lg sm:text-xl font-semibold text-zinc-800">{node.name}</h1>
              </HoverTooltip>
              <span className="font-mono text-xs text-zinc-400">({node.node_id})</span>
            </div>
            <p className="mt-0.5 text-xs text-zinc-500">
              {node.online
                ? `在线 · 已连续运行 ${formatUptime(node.uptime_seconds)}`
                : `离线 · 最近上报于 ${formatRelativeSeen(node.last_seen_at)}`}
              {node.agent_version
                ? ` · Agent ${/^[0-9]/.test(node.agent_version) ? `v${node.agent_version}` : node.agent_version}`
                : ''}
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            onClick={() => {
              setFormError('');
              setEditOpen(true);
            }}
            className="yd-btn-secondary"
          >
            <Pencil className="h-3.5 w-3.5" />
            编辑
          </button>
          <button
            type="button"
            onClick={() => {
              setFormError('');
              setTrafficOpen(true);
            }}
            className="yd-btn-secondary"
          >
            <RotateCcw className="h-3.5 w-3.5" />
            校准流量
          </button>
          <button
            type="button"
            onClick={() => setInstallOpen(true)}
            className="yd-btn-primary border border-transparent px-3 py-1.5"
          >
            <Download className="h-3.5 w-3.5" />
            安装
          </button>
          <button
            type="button"
            onClick={() => {
              setFormError('');
              setDeleteOpen(true);
            }}
            className="yd-btn-secondary text-red-600 hover:border-red-200 hover:bg-red-50"
          >
            <Trash2 className="h-3.5 w-3.5" />
            删除
          </button>
        </div>
      </div>

      {/* Hardware Profile (with inline per-hardware Temp & Power) + Network & Location */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <div className="yd-card p-4 lg:col-span-2 space-y-3">
          <div className="flex items-center gap-2 text-sm font-semibold text-zinc-800">
            <Cpu className="h-4 w-4 text-sky-500" />
            硬件与系统规格
          </div>

          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 text-xs">
            {/* CPU Card with inline CPU temp & CPU power */}
            <div className="yd-panel-subtle px-3 py-2.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-zinc-400">处理器</span>
                {(cpuTemp !== undefined || cpuPower !== undefined) && (
                  <div className="flex items-center gap-1.5 font-mono text-[11px]">
                    {cpuTemp !== undefined && (
                      <span className="inline-flex items-center gap-0.5 text-amber-600">
                        <Thermometer className="h-3 w-3" />
                        {cpuTemp.toFixed(1)}°C
                      </span>
                    )}
                    {cpuPower !== undefined && (
                      <span className="inline-flex items-center gap-0.5 text-sky-600">
                        <Zap className="h-3 w-3" />
                        {cpuPower.toFixed(1)}W
                      </span>
                    )}
                  </div>
                )}
              </div>
              <HoverTooltip
                content={cpuFullText}
                maxWidth={420}
                disabled={!cpuFullText}
                onlyWhenTruncated
              >
                <div className="mt-1 truncate font-mono font-medium text-zinc-800">
                  {node.system.cpu_model || '—'}
                  {node.system.cpu_cores > 0 && (
                    <>
                      {' '}
                      ({node.system.cpu_cores} <span className="font-sans">核</span>)
                    </>
                  )}
                </div>
              </HoverTooltip>
            </div>

            {/* GPU Card with inline GPU temp & GPU power */}
            <div className="yd-panel-subtle px-3 py-2.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-zinc-400">显卡（GPU）</span>
                {(gpuTemp !== undefined || gpuPower !== undefined) && (
                  <div className="flex items-center gap-1.5 font-mono text-[11px]">
                    {gpuTemp !== undefined && (
                      <span className="inline-flex items-center gap-0.5 text-amber-600">
                        <Thermometer className="h-3 w-3" />
                        {gpuTemp.toFixed(1)}°C
                      </span>
                    )}
                    {gpuPower !== undefined && (
                      <span className="inline-flex items-center gap-0.5 text-sky-600">
                        <Zap className="h-3 w-3" />
                        {gpuPower.toFixed(1)}W
                      </span>
                    )}
                  </div>
                )}
              </div>
              <HoverTooltip
                content={node.system.gpu_model}
                maxWidth={420}
                disabled={!node.system.gpu_model}
                onlyWhenTruncated
              >
                <div className="mt-1 truncate font-mono font-medium text-zinc-800">
                  {node.system.gpu_model || '—'}
                </div>
              </HoverTooltip>
            </div>

            {/* OS & Kernel with OS Logo (+ virtualization only on VMs/containers) */}
            <div className="yd-panel-subtle px-3 py-2.5">
              <div className="text-zinc-400">操作系统与内核</div>
              <div className="mt-1 flex min-w-0 items-center gap-1.5 font-mono font-medium text-zinc-800">
                <OsIcon distro={node.system.os_distro} />
                <HoverTooltip content={osFullText} maxWidth={420} onlyWhenTruncated>
                  <span className="truncate">{osFullText}</span>
                </HoverTooltip>
              </div>
            </div>

            {/* Physical RAM */}
            <div className="yd-panel-subtle px-3 py-2.5">
              <div className="text-zinc-400">物理内存</div>
              <HoverTooltip content={memFullText} maxWidth={360} onlyWhenTruncated>
                <div className="mt-1 truncate font-mono font-medium text-zinc-800">
                  {memFullText}
                </div>
              </HoverTooltip>
            </div>
          </div>
        </div>

        {/* Network Location, Realtime Speed, Traffic & Masked/Revealable IP Card */}
        <div className="yd-card p-4 space-y-3">
          <div className="flex items-center gap-2 text-sm font-semibold text-zinc-800">
            <Globe className="h-4 w-4 text-sky-500" />
            网络与归属地
          </div>

          <div className="space-y-2 text-xs">
            <div className="flex items-center justify-between gap-2">
              <span className="text-zinc-400">位置</span>
              <HoverTooltip content={locFull} disabled={!locFull}>
                <span className="inline-flex items-center gap-1.5 font-medium text-zinc-800">
                  <FlagIcon location={node.location} />
                  {subRegion && <span>{subRegion}</span>}
                  {node.location.is_custom && (
                    <span className="text-[10px] text-sky-600">(手动)</span>
                  )}
                </span>
              </HoverTooltip>
            </div>
            {node.location.asn && (
              <div className="flex items-center justify-between gap-3">
                <span className="shrink-0 text-zinc-400">运营商 / ASN</span>
                <HoverTooltip content={node.location.asn} maxWidth={360} onlyWhenTruncated>
                  <span className="truncate font-mono text-zinc-700">
                    {node.location.asn}
                  </span>
                </HoverTooltip>
              </div>
            )}

            <div className="border-t border-zinc-100 pt-2 space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-zinc-400">实时网速</span>
                <span className="font-mono font-medium">
                  <span className="text-emerald-600">
                    ↓ {node.online ? formatBps(node.stats.rx_bps) : '0 B/s'}
                  </span>
                  <span className="mx-1.5 text-zinc-300">·</span>
                  <span className="text-sky-600">
                    ↑ {node.online ? formatBps(node.stats.tx_bps) : '0 B/s'}
                  </span>
                </span>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-zinc-400">累计网络流量</span>
                <span className="font-mono font-medium text-zinc-800">
                  ↓ {formatBytes(node.stats.total_rx_bytes)} · ↑{' '}
                  {formatBytes(node.stats.total_tx_bytes)}
                </span>
              </div>
            </div>

            <div className="border-t border-zinc-100 pt-2 space-y-1.5">
              {node.location.has_ipv4 && (
                <div className="flex items-center justify-between gap-2">
                  <span className="shrink-0 text-zinc-400">IPv4</span>
                  <div className="flex items-center gap-1 min-w-0">
                    <span className="font-mono text-zinc-700 truncate">
                      {revealV4 && node.public_ipv4 ? node.public_ipv4 : node.location.ipv4_masked}
                    </span>
                    <HoverTooltip content="复制公网 IPv4">
                      <button
                        type="button"
                        onClick={() => copyPublicIP('v4')}
                        className="yd-btn-icon p-1 shrink-0"
                      >
                        {copiedIp === 'v4' ? (
                          <Check className="h-3 w-3 text-emerald-600" />
                        ) : (
                          <Copy className="h-3 w-3" />
                        )}
                      </button>
                    </HoverTooltip>
                    <HoverTooltip content={revealV4 ? '隐藏 IPv4 明文' : '显示 IPv4 明文'}>
                      <button
                        type="button"
                        onClick={() => setRevealV4((v) => !v)}
                        className="yd-btn-icon p-1 shrink-0"
                      >
                        {revealV4 ? <EyeOff className="h-3 w-3" /> : <Eye className="h-3 w-3" />}
                      </button>
                    </HoverTooltip>
                  </div>
                </div>
              )}

              {node.location.has_ipv6 && (
                <div className="flex items-start justify-between gap-2">
                  <span className="shrink-0 pt-0.5 text-zinc-400">IPv6</span>
                  <div className="flex items-center gap-1 min-w-0">
                    <span
                      className={`font-mono text-zinc-700 ${
                        revealV6 ? 'break-all text-right' : 'truncate max-w-[160px]'
                      }`}
                    >
                      {revealV6 && node.public_ipv6 ? node.public_ipv6 : node.location.ipv6_masked}
                    </span>
                    <HoverTooltip content="复制公网 IPv6">
                      <button
                        type="button"
                        onClick={() => copyPublicIP('v6')}
                        className="yd-btn-icon p-1 shrink-0"
                      >
                        {copiedIp === 'v6' ? (
                          <Check className="h-3 w-3 text-emerald-600" />
                        ) : (
                          <Copy className="h-3 w-3" />
                        )}
                      </button>
                    </HoverTooltip>
                    <HoverTooltip content={revealV6 ? '隐藏 IPv6 明文' : '显示 IPv6 明文'}>
                      <button
                        type="button"
                        onClick={() => setRevealV6((v) => !v)}
                        className="yd-btn-icon p-1 shrink-0"
                      >
                        {revealV6 ? <EyeOff className="h-3 w-3" /> : <Eye className="h-3 w-3" />}
                      </button>
                    </HoverTooltip>
                  </div>
                </div>
              )}

              {!node.location.has_ipv4 && !node.location.has_ipv6 && (
                <div className="text-zinc-400">
                  {node.location.is_lan ? '局域网节点（未探测到公网出口 IP）' : '尚未探测到公网 IP'}
                </div>
              )}
            </div>
          </div>
        </div>
      </div>

      {/* Physical Disks Table */}
      {node.physical_disks.length > 0 && (
        <div className="yd-card p-4">
          <div className="mb-3 flex items-center justify-between">
            <div className="flex items-center gap-2 text-sm font-semibold text-zinc-800">
              <HardDrive className="h-4 w-4 text-sky-500" />
              物理硬盘清单（{node.physical_disks.length} 块）
            </div>
            <span className="text-xs text-zinc-500">
              总已用{' '}
              <span className="font-mono">
                {formatDiskBytes(node.stats.disk_used_bytes)} /{' '}
                {formatDiskBytes(node.stats.disk_total_bytes)}
              </span>
            </span>
          </div>

          <div className="overflow-x-auto">
            <table className="yd-table text-xs">
              <thead className="yd-thead">
                <tr>
                  <th className="py-2 pr-3">设备</th>
                  <th className="py-2 pr-3">型号</th>
                  <th className="py-2 pr-3">类型</th>
                  <th className="py-2 pr-3 text-right">物理容量</th>
                  <th className="py-2 pr-3 text-right">已用 / 可用空间</th>
                  <th className="py-2 text-right">温度</th>
                </tr>
              </thead>
              <tbody className="yd-tbody">
                {node.physical_disks.map((d) => {
                  const pct = formatPercent(d.fs_used_bytes, d.fs_total_bytes);
                  return (
                    <tr key={d.device}>
                      <td className="py-2.5 pr-3 font-mono font-medium text-zinc-700">{d.device}</td>
                      <td className="py-2.5 pr-3 text-zinc-700">{d.model || '—'}</td>
                      <td className="py-2.5 pr-3">
                        <span className="yd-badge yd-badge-neutral font-mono text-[11px]">
                          {formatDiskKind(d.kind)}
                        </span>
                      </td>
                      <td className="py-2.5 pr-3 text-right font-mono text-zinc-700">
                        {formatDiskBytes(d.physical_bytes)}
                      </td>
                      <td className="py-2.5 pr-3 text-right">
                        {d.fs_total_bytes > 0 ? (
                          <span className="font-mono text-zinc-700">
                            {formatDiskBytes(d.fs_used_bytes)} / {formatDiskBytes(d.fs_total_bytes)}{' '}
                            <span className="text-zinc-400">({pct.toFixed(0)}%)</span>
                          </span>
                        ) : (
                          <span className="text-zinc-400">未挂载文件系统</span>
                        )}
                      </td>
                      <td className="py-2.5 text-right font-mono text-zinc-600">
                        {d.temp_c !== undefined ? `${d.temp_c.toFixed(1)}°C` : '—'}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* History Time-Series Section */}
      <div className="space-y-4">
        {/* Unified Time Range Filter Card (mirrors MijiaPage / ScreenTimePage / AIUsagePage) */}
        <div className="yd-card p-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="flex flex-wrap items-center gap-3 min-w-0">
              <div className="flex items-center gap-2 shrink-0">
                <h2 className="text-[15px] font-semibold text-zinc-800">历史监控曲线</h2>
                {historyData && (
                  <span className="yd-badge yd-badge-neutral text-[11px]">
                    {GRANULARITY_LABELS[historyData.granularity] ?? historyData.granularity}
                  </span>
                )}
              </div>

              <div className="yd-segment-scroll">
                {RANGE_OPTIONS.map((opt) => (
                  <button
                    key={opt.value}
                    type="button"
                    onClick={() => applyPreset(opt.value)}
                    className={`yd-segment-btn ${
                      preset === opt.value ? 'yd-segment-active' : 'yd-segment-idle'
                    }`}
                  >
                    {opt.label}
                  </button>
                ))}
              </div>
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
                  if (!endDate || v > endDate) setEndDate(v);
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
                  if (!startDate || v < startDate) setStartDate(v);
                }}
                className="w-full sm:w-[132px] min-w-0"
              />
            </div>
          </div>
        </div>

        {historyLoading && chartRows.length === 0 ? (
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            {[0, 1, 2, 3].map((i) => (
              <div key={i} className="yd-card h-64 animate-pulse bg-zinc-50/70" />
            ))}
          </div>
        ) : chartRows.length === 0 ? (
          <div className="yd-empty py-12 text-sm">当前时间窗口内暂无采样数据</div>
        ) : (
          <ProbeHistoryCharts
            chartRows={chartRows}
            tz={tz}
            totals={historyData?.totals}
            memTotalBytes={node.stats.mem_total_bytes || node.system.mem_total_bytes}
            diskTotalBytes={node.stats.disk_total_bytes || node.system.disk_total_bytes}
            diskKeys={diskKeys}
            tempKeys={tempKeys}
            powerKeys={powerKeys}
            showDiskIOChart={showDiskIOChart}
            showTempChart={showTempChart}
            showPowerChart={showPowerChart}
          />
        )}
      </div>

      {/* Modals */}
      <NodeFormModal
        open={editOpen}
        mode="edit"
        initial={node}
        submitting={updateMut.isPending}
        error={formError}
        onClose={() => setEditOpen(false)}
        onSubmit={(v) => updateMut.mutate(v)}
      />

      <TrafficCalibrationModal
        open={trafficOpen}
        node={node}
        submitting={trafficMut.isPending}
        error={formError}
        onClose={() => setTrafficOpen(false)}
        onSubmit={(rx, tx) => trafficMut.mutate({ rx, tx })}
      />

      <InstallProbeModal
        open={installOpen}
        nodeId={node.node_id}
        nodeName={node.name}
        onClose={() => setInstallOpen(false)}
      />

      <DeleteNodeModal
        open={deleteOpen}
        node={node}
        submitting={deleteMut.isPending}
        error={formError}
        onClose={() => setDeleteOpen(false)}
        onConfirm={(revokeKeyIds) => deleteMut.mutate(revokeKeyIds)}
      />
    </div>
  );
}

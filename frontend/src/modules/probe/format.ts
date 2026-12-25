import type { NodeLocation } from './api';

function adaptiveDecimals(unitIndex: number, val: number): number {
  if (unitIndex === 0) return 0;
  if (unitIndex === 1) return val < 10 ? 1 : 0;
  if (unitIndex >= 4) return val < 100 ? 2 : 1;
  return val < 10 ? 2 : 1;
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  const k = 1024;
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  const i = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(k)));
  const val = bytes / Math.pow(k, i);
  const d = adaptiveDecimals(i, val);
  return `${val.toFixed(d)} ${units[i]}`;
}

export function formatDiskBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  const k = 1000;
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  const i = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(k)));
  const val = bytes / Math.pow(k, i);
  const d = adaptiveDecimals(i, val);
  return `${val.toFixed(d)} ${units[i]}`;
}

export function formatSignedDiskBytes(deltaBytes: number): string {
  if (!Number.isFinite(deltaBytes) || Math.abs(deltaBytes) < 1) return '0 B';
  const sign = deltaBytes > 0 ? '+' : '-';
  return `${sign}${formatDiskBytes(Math.abs(deltaBytes))}`;
}

export function formatBps(bps: number): string {
  if (!Number.isFinite(bps) || bps <= 0) return '0 B/s';
  const k = 1024;
  const units = ['B/s', 'KB/s', 'MB/s', 'GB/s', 'TB/s'];
  const i = Math.min(units.length - 1, Math.floor(Math.log(bps) / Math.log(k)));
  const val = bps / Math.pow(k, i);
  const d = adaptiveDecimals(i, val);
  return `${val.toFixed(d)} ${units[i]}`;
}

export function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '—';
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const mins = Math.floor((seconds % 3600) / 60);
  if (days > 0) return `${days}天 ${hours}小时`;
  if (hours > 0) return `${hours}小时 ${mins}分`;
  return `${Math.max(1, mins)}分钟`;
}

export function formatPercent(used: number, total: number): number {
  if (!Number.isFinite(total) || total <= 0) return 0;
  return Math.min(100, Math.max(0, (used / total) * 100));
}

export function formatLocationLabel(loc: NodeLocation): string {
  if (loc.region) return loc.region;
  if (loc.is_lan) return '局域网';
  return '未知地区';
}

export function formatDiskKind(kind: string): string {
  switch (kind) {
    case 'nvme':
      return 'NVMe';
    case 'ssd':
      return 'SSD';
    case 'hdd':
      return 'HDD';
    case 'virtio':
      return 'VirtIO';
    case 'flash':
      return 'Flash';
    default:
      return 'Disk';
  }
}

export function formatRelativeSeen(iso?: string): string {
  if (!iso) return '从未上报';
  const ts = new Date(iso).getTime();
  if (Number.isNaN(ts)) return '从未上报';
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 15) return '刚刚';
  if (diffSec < 60) return `${diffSec} 秒前`;
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)} 分钟前`;
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)} 小时前`;
  return `${Math.floor(diffSec / 86400)} 天前`;
}

export const UNINSTALL_COMMAND = 'sudo /opt/yukideck-probe/uninstall.sh';

export interface InstallCommandOptions {
  serverUrl: string;
  nodeId: string;
  apiKey?: string;
  intervalSecs?: number;
  iface?: string;
  mirror?: string;
}

function shellQuote(val: string): string {
  return `'${val.replace(/'/g, "'\\''")}'`;
}

export function buildInstallCommand(opts: InstallCommandOptions): string {
  const cleanUrl = opts.serverUrl.replace(/\/+$/, '');
  const key = opts.apiKey?.trim() || '<请先生成或轮换专属密钥>';
  const args: string[] = [
    `-e ${shellQuote(cleanUrl)}`,
    `-n ${shellQuote(opts.nodeId)}`,
    `-k ${shellQuote(key)}`,
  ];
  if (opts.intervalSecs && opts.intervalSecs !== 3) {
    args.push(`-i ${opts.intervalSecs}`);
  }
  if (opts.iface?.trim()) {
    args.push(`--iface ${shellQuote(opts.iface.trim())}`);
  }
  if (opts.mirror?.trim()) {
    args.push(`-m ${shellQuote(opts.mirror.trim())}`);
  }
  return `curl -fsSL -H ${shellQuote(`Authorization: Bearer ${key}`)} ${shellQuote(
    `${cleanUrl}/api/v1/probe/install.sh`,
  )} | sudo bash -s -- ${args.join(' ')}`;
}

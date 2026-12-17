import type { MonitorWorker } from './types';

const fullFormatter = new Intl.DateTimeFormat('en-GB', {
  day: '2-digit',
  month: 'short',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hourCycle: 'h23',
  timeZoneName: 'short',
});

const compactFormatter = new Intl.DateTimeFormat('en-GB', {
  day: '2-digit',
  month: 'short',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hourCycle: 'h23',
  timeZoneName: 'short',
});

function parseDate(value: string | null | undefined): Date | null {
  if (!value) return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return null;
  return date;
}

export function formatAbsolute(
  value: string | null | undefined,
  style: 'full' | 'compact' = 'compact',
): string | null {
  const date = parseDate(value);
  if (!date) return null;
  return style === 'full'
    ? fullFormatter.format(date)
    : compactFormatter.format(date);
}

export function formatRelative(
  value: string | null | undefined,
  nowMs = Date.now(),
): string | null {
  const date = parseDate(value);
  if (!date) return null;
  const diffSeconds = Math.round((nowMs - date.getTime()) / 1000);
  const future = diffSeconds < 0;
  const seconds = Math.abs(diffSeconds);

  let text: string;
  if (seconds < 5) text = 'just now';
  else if (seconds < 60) text = `${seconds}s`;
  else if (seconds < 3600) text = `${Math.floor(seconds / 60)}m`;
  else if (seconds < 86400) text = `${Math.floor(seconds / 3600)}h`;
  else text = `${Math.floor(seconds / 86400)}d`;

  if (text === 'just now') return text;
  return future ? `in ${text}` : `${text} ago`;
}

export function formatCount(value: unknown): string {
  return typeof value === 'number' && Number.isFinite(value)
    ? new Intl.NumberFormat('en-US').format(value)
    : '0';
}

export function clampProgress(value: unknown): number {
  if (typeof value !== 'number' || !Number.isFinite(value)) return 0;
  return Math.max(0, Math.min(100, value));
}

export function formatProgress(value: unknown): string {
  if (typeof value !== 'number' || !Number.isFinite(value)) {
    return 'Unavailable';
  }
  return `${Math.round(clampProgress(value))}%`;
}

export function formatVram(bytes: unknown): string {
  if (typeof bytes !== 'number' || !Number.isFinite(bytes) || bytes < 0) {
    return 'Unavailable';
  }
  if (bytes === 0) return '0 GB';
  const gib = bytes / 1024 ** 3;
  if (gib >= 1) {
    const rounded = gib >= 10 ? Math.round(gib) : Math.round(gib * 10) / 10;
    return `${rounded} GB`;
  }
  const mib = bytes / 1024 ** 2;
  return `${Math.round(mib)} MB`;
}

export function primaryText(value: unknown): string | null {
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

export function workerAvailability(
  worker: MonitorWorker,
): {
  mode: string | null;
  revision: number | null;
  reportedAt: string | null;
  current: boolean;
} {
  const availability = worker.availability ?? {};
  const mode = primaryText(availability.applied_mode);
  const revision =
    typeof availability.applied_revision === 'number' &&
    Number.isFinite(availability.applied_revision)
      ? availability.applied_revision
      : null;
  const reportedAt = primaryText(availability.reported_at);
  const current = availability.current === true;
  return { mode, revision, reportedAt, current };
}

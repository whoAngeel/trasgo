import type {
  CoordinatorHealth,
  DependencyHealth,
  MonitorWorker,
} from './types';

export type Tone = 'ok' | 'info' | 'warn' | 'danger' | 'violet' | 'muted';

export interface StateMeta {
  key: string;
  label: string;
  tone: Tone;
}

const WORKER_STATES = new Set(['idle', 'busy', 'paused', 'offline']);

export function workerStateMeta(worker: MonitorWorker): StateMeta {
  if (worker.unavailable === true) {
    return { key: 'unavailable', label: 'Unavailable', tone: 'muted' };
  }
  const raw = (worker.state ?? '').trim().toLowerCase();
  if (WORKER_STATES.has(raw)) {
    if (raw === 'idle') return { key: raw, label: 'Idle', tone: 'ok' };
    if (raw === 'busy') return { key: raw, label: 'Busy', tone: 'info' };
    if (raw === 'paused') return { key: raw, label: 'Paused', tone: 'warn' };
    return { key: raw, label: 'Offline', tone: 'danger' };
  }
  if (raw === 'unavailable' || raw === 'unknown') {
    return { key: 'unavailable', label: 'Unavailable', tone: 'muted' };
  }
  return {
    key: raw || 'unavailable',
    label: raw ? raw.replace(/[_-]+/g, ' ') : 'Unavailable',
    tone: raw ? 'muted' : 'muted',
  };
}

export function workerIsStale(worker: MonitorWorker): boolean {
  return worker.stale === true || worker.data_stale === true;
}

const JOB_STATE_META: Record<string, StateMeta> = {
  pending: { key: 'pending', label: 'Pending', tone: 'muted' },
  assigned: { key: 'assigned', label: 'Assigned', tone: 'violet' },
  running: { key: 'running', label: 'Running', tone: 'info' },
  completed: { key: 'completed', label: 'Completed', tone: 'ok' },
  failed: { key: 'failed', label: 'Failed', tone: 'danger' },
  canceled: { key: 'canceled', label: 'Canceled', tone: 'muted' },
};

export const JOB_STATES = [
  'pending',
  'assigned',
  'running',
  'completed',
  'failed',
  'canceled',
] as const;

export function jobStateMeta(state: string | null | undefined): StateMeta {
  const raw = (state ?? '').trim().toLowerCase();
  const known = JOB_STATE_META[raw];
  if (known) return known;
  return {
    key: raw || 'unavailable',
    label: raw ? raw.replace(/[_-]+/g, ' ') : 'Unavailable',
    tone: 'muted',
  };
}

export function dependencyStatusMeta(status: string): StateMeta {
  const raw = status.trim().toLowerCase();
  if (raw === 'ok') {
    return { key: 'ok', label: 'Operational', tone: 'ok' };
  }
  if (raw === 'degraded') {
    return { key: 'degraded', label: 'Degraded', tone: 'warn' };
  }
  if (raw === 'unavailable') {
    return { key: 'unavailable', label: 'Unavailable', tone: 'danger' };
  }
  return { key: raw || 'unknown', label: 'Unknown', tone: 'muted' };
}

export function dependencyIssue(
  dependency: DependencyHealth,
): string | null {
  const meta = dependencyStatusMeta(dependency.status);
  if (meta.key === 'ok') return null;
  const reason = dependency.error?.trim();
  return reason ? `${meta.label}: ${reason}` : meta.label;
}

export const DEPENDENCY_LABELS: Record<string, string> = {
  nats: 'NATS',
  sqlite: 'SQLite',
  object_storage: 'Object storage',
};

export function coordinatorMeta(
  coordinator: CoordinatorHealth | null | undefined,
): StateMeta {
  if (!coordinator) {
    return { key: 'unavailable', label: 'Unavailable', tone: 'muted' };
  }
  return coordinator.available
    ? { key: 'available', label: 'Responding', tone: 'ok' }
    : { key: 'unavailable', label: 'Unavailable', tone: 'danger' };
}

export function availabilityModeLabel(mode: string | null): string {
  if (!mode) return 'Unavailable';
  if (mode === 'enabled') return 'Enabled';
  if (mode === 'paused') return 'Paused';
  return mode;
}

export function resyncReasonLabel(reason: string | null | undefined): string {
  if (reason === 'cursor_expired') return 'cursor expired';
  if (reason === 'stream_restarted') return 'event stream restarted';
  if (reason === 'gap') return 'missed events';
  return 'stream reset';
}

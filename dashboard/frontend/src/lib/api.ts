import { dashboardConfig } from './config';
import type {
  DependenciesHealth,
  DependencyHealth,
  HealthSnapshot,
  JobsListResponse,
  MonitorJob,
  MonitorWorker,
  OverviewJobs,
  OverviewSnapshot,
  OverviewWorkers,
  WorkersListResult,
} from './types';

export class ApiError extends Error {
  readonly status: number;
  readonly code?: string;

  constructor(message: string, status: number, code?: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
  }
}

export interface JobsParams {
  state?: string;
  type?: string;
  q?: string;
  cursor?: string;
  limit?: number;
}

export function isAbortError(error: unknown): boolean {
  return (
    error instanceof DOMException && error.name === 'AbortError'
  ) || (error instanceof Error && error.name === 'AbortError');
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asString(value: unknown): string | undefined {
  return typeof value === 'string' ? value : undefined;
}

function asNumber(value: unknown, fallback = 0): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : fallback;
}

function statusMessage(status: number): string {
  if (status === 400) {
    return 'The coordinator rejected the request parameters.';
  }
  if (status === 401 || status === 403) {
    return 'The dashboard service is not authorized to read coordinator data.';
  }
  if (status === 404) {
    return 'The requested resource was not found.';
  }
  if (status === 503) {
    return 'Coordinator data is temporarily unavailable.';
  }
  if (status >= 500) {
    return 'The coordinator returned a server error.';
  }
  return `The request failed with HTTP ${status}.`;
}

async function requestJson<T>(
  path: string,
  params: Record<string, string | number | undefined> = {},
  signal?: AbortSignal,
): Promise<T> {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined) continue;
    if (typeof value === 'string' && value.trim() === '') continue;
    search.set(key, String(value));
  }
  const query = search.toString();
  const url = `${dashboardConfig.apiBase}${path}${query ? `?${query}` : ''}`;

  let response: Response;
  try {
    response = await fetch(url, {
      method: 'GET',
      headers: { Accept: 'application/json' },
      cache: 'no-store',
      credentials: 'same-origin',
      signal,
    });
  } catch (error) {
    if (isAbortError(error)) throw error;
    throw new ApiError('The coordinator is unreachable.', 0, 'network');
  }

  if (!response.ok) {
    let code: string | undefined;
    try {
      const body: unknown = await response.json();
      if (isRecord(body)) code = asString(body.error);
    } catch {
      // Error bodies are optional and fixed by contract.
    }
    throw new ApiError(statusMessage(response.status), response.status, code);
  }

  try {
    return (await response.json()) as T;
  } catch {
    throw new ApiError(
      'The coordinator returned an unreadable response.',
      response.status,
      'invalid-response',
    );
  }
}

function normalizeDependency(value: unknown): DependencyHealth {
  if (!isRecord(value)) return { status: 'unavailable' };
  const error = asString(value.error);
  return {
    status: asString(value.status) ?? 'unavailable',
    checked_at: asString(value.checked_at),
    ...(error !== undefined ? { error } : {}),
  };
}

function normalizeDependencies(value: unknown): DependenciesHealth | null {
  if (!isRecord(value)) return null;
  return {
    nats: normalizeDependency(value.nats),
    sqlite: normalizeDependency(value.sqlite),
    object_storage: normalizeDependency(value.object_storage),
  };
}

function normalizeCoordinator(
  value: unknown,
): HealthSnapshot['coordinator'] | null {
  if (!isRecord(value) || typeof value.available !== 'boolean') return null;
  const version = asString(value.version);
  return {
    available: value.available,
    ...(version ? { version } : {}),
  };
}

function normalizeHealthSnapshot(payload: unknown): HealthSnapshot {
  if (!isRecord(payload)) {
    throw new ApiError(
      'The health response was not recognized.',
      0,
      'invalid-response',
    );
  }
  const coordinator = normalizeCoordinator(payload.coordinator);
  const dependencies = normalizeDependencies(payload.dependencies);
  if (!coordinator || !dependencies) {
    throw new ApiError(
      'The health response was incomplete.',
      0,
      'invalid-response',
    );
  }
  return {
    checked_at: asString(payload.checked_at) ?? '',
    cursor: asString(payload.cursor) ?? '',
    coordinator,
    dependencies,
  };
}

function normalizeWorkersCounts(value: unknown): OverviewWorkers {
  if (!isRecord(value)) {
    return { idle: 0, busy: 0, paused: 0, offline: 0, stale: 0 };
  }
  return {
    idle: asNumber(value.idle),
    busy: asNumber(value.busy),
    paused: asNumber(value.paused),
    offline: asNumber(value.offline),
    stale: asNumber(value.stale),
  };
}

function normalizeJobsCounts(value: unknown): OverviewJobs {
  if (!isRecord(value)) {
    return {
      pending: 0,
      assigned: 0,
      running: 0,
      completed: 0,
      failed: 0,
      canceled: 0,
    };
  }
  return {
    pending: asNumber(value.pending),
    assigned: asNumber(value.assigned),
    running: asNumber(value.running),
    completed: asNumber(value.completed),
    failed: asNumber(value.failed),
    canceled: asNumber(value.canceled),
  };
}

function normalizeOverviewSnapshot(payload: unknown): OverviewSnapshot {
  const health = normalizeHealthSnapshot(payload);
  if (!isRecord(payload)) {
    throw new ApiError(
      'The overview response was not recognized.',
      0,
      'invalid-response',
    );
  }
  return {
    ...health,
    workers: normalizeWorkersCounts(payload.workers),
    jobs: normalizeJobsCounts(payload.jobs),
  };
}

function isMonitorWorker(value: unknown): value is MonitorWorker {
  return (
    isRecord(value) &&
    typeof value.id === 'string' &&
    value.id.trim().length > 0
  );
}

function normalizeWorkerList(payload: unknown): WorkersListResult {
  let rawItems: unknown;
  let cursor: string | undefined;

  if (Array.isArray(payload)) {
    rawItems = payload;
  } else if (isRecord(payload)) {
    if (Array.isArray(payload.items)) {
      rawItems = payload.items;
    } else if (Array.isArray(payload.workers)) {
      rawItems = payload.workers;
    }
    cursor = asString(payload.cursor);
  }

  if (!Array.isArray(rawItems)) {
    throw new ApiError(
      'The worker list response was not recognized.',
      0,
      'invalid-response',
    );
  }

  return {
    items: rawItems.filter(isMonitorWorker),
    ...(cursor !== undefined ? { cursor } : {}),
  };
}

function isMonitorJob(value: unknown): value is MonitorJob {
  return (
    isRecord(value) &&
    typeof value.id === 'string' &&
    value.id.trim().length > 0
  );
}

function normalizeJob(payload: unknown): MonitorJob {
  if (!isMonitorJob(payload)) {
    throw new ApiError(
      'The job response was not recognized.',
      0,
      'invalid-response',
    );
  }
  return payload;
}

function normalizeJobsList(payload: unknown): JobsListResponse {
  if (!isRecord(payload) || !Array.isArray(payload.items)) {
    throw new ApiError(
      'The job list response was not recognized.',
      0,
      'invalid-response',
    );
  }
  const nextCursor = asString(payload.next_cursor);
  const cursor = asString(payload.cursor) ?? '';
  return {
    items: payload.items.filter(isMonitorJob),
    next_cursor: nextCursor && nextCursor.length > 0 ? nextCursor : null,
    cursor,
  };
}

export function fetchHealth(signal?: AbortSignal): Promise<HealthSnapshot> {
  return requestJson<unknown>('/health', {}, signal).then(
    normalizeHealthSnapshot,
  );
}

export function fetchOverview(signal?: AbortSignal): Promise<OverviewSnapshot> {
  return requestJson<unknown>('/overview', {}, signal).then(
    normalizeOverviewSnapshot,
  );
}

export function fetchWorkers(signal?: AbortSignal): Promise<WorkersListResult> {
  return requestJson<unknown>('/workers', {}, signal).then(
    normalizeWorkerList,
  );
}

export function fetchWorker(
  id: string,
  signal?: AbortSignal,
): Promise<MonitorWorker> {
  return requestJson<unknown>(
    `/workers/${encodeURIComponent(id)}`,
    {},
    signal,
  ).then((payload) => {
    if (!isMonitorWorker(payload)) {
      throw new ApiError(
        'The worker response was not recognized.',
        0,
        'invalid-response',
      );
    }
    return payload;
  });
}

export function fetchJobs(
  params: JobsParams,
  signal?: AbortSignal,
): Promise<JobsListResponse> {
  return requestJson<unknown>(
    '/jobs',
    {
      q: params.q,
      state: params.state,
      type: params.type,
      cursor: params.cursor,
      limit: params.limit,
    },
    signal,
  ).then(normalizeJobsList);
}

export function fetchJob(
  id: string,
  signal?: AbortSignal,
): Promise<MonitorJob> {
  return requestJson<unknown>(
    `/jobs/${encodeURIComponent(id)}`,
    {},
    signal,
  ).then(normalizeJob);
}

export function eventsUrl(after: string): string {
  return `${dashboardConfig.apiBase}/events?after=${encodeURIComponent(after)}`;
}

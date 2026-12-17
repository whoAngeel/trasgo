import { get, writable } from 'svelte/store';
import {
  ApiError,
  eventsUrl,
  fetchHealth,
  fetchJob,
  fetchJobs,
  fetchOverview,
  fetchWorker,
  fetchWorkers,
  isAbortError,
} from './api';
import { resyncReasonLabel } from './labels';
import { location, type ParsedRoute } from './router';
import type {
  AvailabilityUpdatedEvent,
  CoordinatorHealth,
  DependenciesHealth,
  DependencyHealth,
  HealthSnapshot,
  MonitorJob,
  MonitorWorker,
  OverviewSnapshot,
} from './types';

export interface ConnectionState {
  phase: 'connecting' | 'live' | 'stale';
  message: string;
  lastSyncedAt: string | null;
  lastEventAt: string | null;
  reconnectAt: number | null;
  attempt: number;
  syncing: boolean;
}

export interface OverviewState {
  data: OverviewSnapshot | null;
  loading: boolean;
  error: string | null;
  loadedAt: string | null;
}

export interface HealthState {
  data: HealthSnapshot | null;
  loading: boolean;
  error: string | null;
  loadedAt: string | null;
}

export interface WorkersState {
  items: MonitorWorker[] | null;
  snapshotCursor: string | null;
  loading: boolean;
  error: string | null;
  loadedAt: string | null;
}

export interface WorkerDetailState {
  id: string | null;
  worker: MonitorWorker | null;
  loading: boolean;
  error: string | null;
  notFound: boolean;
  loadedAt: string | null;
  policyEvent: AvailabilityUpdatedEvent | null;
}

export interface JobsQuery {
  q: string;
  state: string;
  type: string;
  cursor: string;
  limit: number;
}

export interface JobsState {
  queryKey: string | null;
  items: MonitorJob[] | null;
  nextCursor: string | null;
  snapshotCursor: string | null;
  loading: boolean;
  error: string | null;
  errorStatus: number | null;
  loadedAt: string | null;
  pageNotice: string | null;
}

export interface JobDetailState {
  id: string | null;
  job: MonitorJob | null;
  loading: boolean;
  error: string | null;
  errorStatus: number | null;
  notFound: boolean;
  loadedAt: string | null;
}

export const DEFAULT_JOBS_LIMIT = 25;
export const MAX_JOBS_LIMIT = 100;
export const PAGE_CHANGE_NOTICE =
  'Job changes may affect rows or order on this page. Reload the first page to refresh it with the current filters.';

export const connection = writable<ConnectionState>({
  phase: 'connecting',
  message: 'Connecting to the coordinator',
  lastSyncedAt: null,
  lastEventAt: null,
  reconnectAt: null,
  attempt: 0,
  syncing: false,
});

export const overview = writable<OverviewState>({
  data: null,
  loading: false,
  error: null,
  loadedAt: null,
});

export const health = writable<HealthState>({
  data: null,
  loading: false,
  error: null,
  loadedAt: null,
});

export const workers = writable<WorkersState>({
  items: null,
  snapshotCursor: null,
  loading: false,
  error: null,
  loadedAt: null,
});

export const workerDetail = writable<WorkerDetailState>({
  id: null,
  worker: null,
  loading: false,
  error: null,
  notFound: false,
  loadedAt: null,
  policyEvent: null,
});

export const jobs = writable<JobsState>({
  queryKey: null,
  items: null,
  nextCursor: null,
  snapshotCursor: null,
  loading: false,
  error: null,
  errorStatus: null,
  loadedAt: null,
  pageNotice: null,
});

export const jobDetail = writable<JobDetailState>({
  id: null,
  job: null,
  loading: false,
  error: null,
  errorStatus: null,
  notFound: false,
  loadedAt: null,
});

const RETRY_DELAYS_MS = [1000, 2000, 4000, 8000, 15000];
const STREAM_OPEN_TIMEOUT_MS = 10000;
const OVERVIEW_REFRESH_DEBOUNCE_MS = 350;

let initialized = false;
let eventSource: EventSource | null = null;
let activeController: AbortController | null = null;
let viewController: AbortController | null = null;
let backgroundController: AbortController | null = null;
let recoveryTimer: ReturnType<typeof setTimeout> | null = null;
let streamOpenTimer: ReturnType<typeof setTimeout> | null = null;
let overviewTimer: ReturnType<typeof setTimeout> | null = null;
let epoch = 0;
let retryAttempt = 0;
let routeEpoch = 0;
let lastLocationKey = '';
let syncingRecovery = false;

interface BufferedJobEvent {
  job: MonitorJob;
  sequence: string;
  order: number;
}

interface BufferedWorkerEvent {
  worker: MonitorWorker;
  sequence: string;
  order: number;
}

const MAX_BUFFERED_EVENTS = 256;
const bufferedJobEvents = new Map<string, BufferedJobEvent>();
const bufferedWorkerEvents = new Map<string, BufferedWorkerEvent>();
let eventOrder = 0;

export function parseJobsQuery(query: URLSearchParams): JobsQuery {
  const rawLimit = Number(query.get('limit'));
  const limit =
    Number.isInteger(rawLimit) &&
    rawLimit >= 1 &&
    rawLimit <= MAX_JOBS_LIMIT
      ? rawLimit
      : DEFAULT_JOBS_LIMIT;

  return {
    q: (query.get('q') ?? '').trim(),
    state: (query.get('state') ?? '').trim(),
    type: (query.get('type') ?? '').trim(),
    cursor: (query.get('cursor') ?? '').trim(),
    limit,
  };
}

function jobsQueryKey(query: JobsQuery): string {
  return JSON.stringify([
    query.q,
    query.state,
    query.type,
    query.cursor,
    query.limit,
  ]);
}

function locationKey(loc: { pathname: string; search: string }): string {
  return `${loc.pathname}${loc.search}`;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function toUserMessage(error: unknown): string {
  if (error instanceof ApiError) return error.message;
  return 'The request could not be completed.';
}

function isConnectivityFailure(error: unknown): boolean {
  return (
    error instanceof ApiError && (error.status === 0 || error.status >= 500)
  );
}

function recoveryFailureMessage(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.status === 0) return 'Coordinator unreachable';
    if (error.status === 401 || error.status === 403) {
      return 'Coordinator data access was refused';
    }
    return 'Coordinator snapshot unavailable';
  }
  return 'Coordinator snapshot unavailable';
}

interface ComparableSequence {
  instance: string;
  value: bigint;
}

function parseComparableSequence(raw: string): ComparableSequence | null {
  const text = raw.trim();
  if (!text) return null;
  if (/^\d+$/.test(text)) {
    return { instance: '', value: BigInt(text) };
  }
  const match = /^v1\.([^.]+)\.(\d+)$/.exec(text);
  if (!match) return null;
  return { instance: match[1], value: BigInt(match[2]) };
}

function compareSequence(a: string, b: string): number | null {
  const left = parseComparableSequence(a);
  const right = parseComparableSequence(b);
  if (!left || !right) return null;
  if (left.instance && right.instance && left.instance !== right.instance) {
    return null;
  }
  if (left.value < right.value) return -1;
  if (left.value > right.value) return 1;
  return 0;
}

function rememberBufferedEvent<T>(
  buffer: Map<string, T>,
  key: string,
  value: T,
): void {
  buffer.delete(key);
  buffer.set(key, value);
  while (buffer.size > MAX_BUFFERED_EVENTS) {
    const oldest = buffer.keys().next().value;
    if (oldest === undefined) break;
    buffer.delete(oldest);
  }
}

function applyJobToJobsState(
  state: JobsState,
  job: MonitorJob,
  sequence: string,
): JobsState {
  if (!state.items) return state;

  const snapshotOrder =
    sequence && state.snapshotCursor
      ? compareSequence(sequence, state.snapshotCursor)
      : null;
  if (snapshotOrder !== null && snapshotOrder <= 0) {
    return state;
  }

  const index = state.items.findIndex((item) => item.id === job.id);
  if (index === -1) {
    return { ...state, pageNotice: PAGE_CHANGE_NOTICE };
  }

  const previous = state.items[index];
  const affectsRows =
    (previous.state ?? '') !== (job.state ?? '') ||
    (previous.type ?? '') !== (job.type ?? '');
  const items = state.items.map((item, itemIndex) =>
    itemIndex === index ? job : item,
  );

  return {
    ...state,
    items,
    pageNotice: affectsRows ? PAGE_CHANGE_NOTICE : state.pageNotice,
  };
}

function applyWorkerToWorkersState(
  state: WorkersState,
  worker: MonitorWorker,
  sequence: string,
): WorkersState {
  if (!state.items) return state;

  const snapshotOrder =
    sequence && state.snapshotCursor
      ? compareSequence(sequence, state.snapshotCursor)
      : null;
  if (snapshotOrder !== null && snapshotOrder <= 0) {
    return state;
  }

  const index = state.items.findIndex((item) => item.id === worker.id);
  if (index === -1) {
    return {
      ...state,
      items: [...state.items, worker].sort((a, b) =>
        a.id < b.id ? -1 : a.id > b.id ? 1 : 0,
      ),
    };
  }
  const items = state.items.map((item, itemIndex) =>
    itemIndex === index ? worker : item,
  );
  return { ...state, items };
}

function closeEventSource(): void {
  if (streamOpenTimer) {
    clearTimeout(streamOpenTimer);
    streamOpenTimer = null;
  }
  if (eventSource) {
    const source = eventSource;
    eventSource = null;
    source.onopen = null;
    source.onerror = null;
    source.close();
  }
}

function abortBackground(): void {
  if (overviewTimer) {
    clearTimeout(overviewTimer);
    overviewTimer = null;
  }
  if (backgroundController) {
    backgroundController.abort();
    backgroundController = null;
  }
}

function applyOverviewSnapshot(snapshot: OverviewSnapshot): void {
  overview.set({
    data: snapshot,
    loading: false,
    error: null,
    loadedAt: new Date().toISOString(),
  });
}

function applyHealthSnapshot(snapshot: HealthSnapshot): void {
  health.set({
    data: snapshot,
    loading: false,
    error: null,
    loadedAt: new Date().toISOString(),
  });
}

async function loadWorkersSnapshot(signal: AbortSignal): Promise<void> {
  workers.update((state) => ({ ...state, loading: true, error: null }));
  try {
    const result = await fetchWorkers(signal);
    if (signal.aborted) {
      throw new DOMException('Aborted', 'AbortError');
    }
    workers.set({
      items: result.items,
      snapshotCursor: result.cursor ?? null,
      loading: false,
      error: null,
      loadedAt: new Date().toISOString(),
    });
    for (const buffered of bufferedWorkerEvents.values()) {
      workers.update((state) =>
        applyWorkerToWorkersState(
          state,
          buffered.worker,
          buffered.sequence,
        ),
      );
    }
  } catch (error) {
    if (isAbortError(error)) {
      workers.update((state) => ({ ...state, loading: false }));
      throw error;
    }
    workers.update((state) => ({
      ...state,
      loading: false,
      error: toUserMessage(error),
    }));
    throw error;
  }
}

async function loadWorkerSnapshot(
  id: string,
  signal: AbortSignal,
): Promise<void> {
  const orderAtStart = eventOrder;
  workerDetail.update((state) => {
    if (state.id === id) {
      return { ...state, loading: true, error: null, notFound: false };
    }
    return {
      id,
      worker: null,
      loading: true,
      error: null,
      notFound: false,
      loadedAt: null,
      policyEvent: null,
    };
  });

  try {
    const snapshot = await fetchWorker(id, signal);
    if (signal.aborted) {
      throw new DOMException('Aborted', 'AbortError');
    }
    // A live worker.updated event received while this snapshot was in flight
    // is newer than the response and must not be overwritten by it.
    const buffered = bufferedWorkerEvents.get(id);
    const worker =
      buffered && buffered.order > orderAtStart ? buffered.worker : snapshot;
    workerDetail.update((state) =>
      state.id === id
        ? {
            ...state,
            worker,
            loading: false,
            error: null,
            notFound: false,
            loadedAt: new Date().toISOString(),
          }
        : state,
    );
  } catch (error) {
    if (isAbortError(error)) {
      workerDetail.update((state) =>
        state.id === id ? { ...state, loading: false } : state,
      );
      throw error;
    }
    if (error instanceof ApiError && error.status === 404) {
      workerDetail.update((state) =>
        state.id === id
          ? {
              ...state,
              worker: null,
              loading: false,
              error: null,
              notFound: true,
              loadedAt: null,
            }
          : state,
      );
      return;
    }
    const message = toUserMessage(error);
    workerDetail.update((state) =>
      state.id === id
        ? { ...state, loading: false, error: message }
        : state,
    );
    throw error;
  }
}

async function loadJobsSnapshot(
  query: JobsQuery,
  signal: AbortSignal,
): Promise<void> {
  const key = jobsQueryKey(query);
  jobs.update((state) => {
    if (state.queryKey === key) {
      return { ...state, loading: true, error: null, errorStatus: null };
    }
    return {
      queryKey: key,
      items: null,
      nextCursor: null,
      snapshotCursor: null,
      loading: true,
      error: null,
      errorStatus: null,
      loadedAt: null,
      pageNotice: null,
    };
  });

  try {
    const result = await fetchJobs(
      {
        q: query.q || undefined,
        state: query.state || undefined,
        type: query.type || undefined,
        cursor: query.cursor || undefined,
        limit: query.limit,
      },
      signal,
    );
    if (signal.aborted) {
      throw new DOMException('Aborted', 'AbortError');
    }
    jobs.update((state) => {
      if (state.queryKey !== key) return state;
      let next: JobsState = {
        queryKey: key,
        items: result.items,
        nextCursor: result.next_cursor,
        snapshotCursor: result.cursor || null,
        loading: false,
        error: null,
        errorStatus: null,
        loadedAt: new Date().toISOString(),
        pageNotice: null,
      };
      for (const buffered of bufferedJobEvents.values()) {
        next = applyJobToJobsState(
          next,
          buffered.job,
          buffered.sequence,
        );
      }
      return next;
    });
  } catch (error) {
    if (isAbortError(error)) {
      jobs.update((state) =>
        state.queryKey === key ? { ...state, loading: false } : state,
      );
      throw error;
    }
    if (error instanceof ApiError && error.status === 400) {
      const message = query.cursor
        ? 'This cursor is no longer valid. Return to the first page to continue with the same filters.'
        : 'The coordinator rejected the job filters. Adjust the filters and try again.';
      jobs.update((state) =>
        state.queryKey === key
          ? {
              ...state,
              items: null,
              nextCursor: null,
              snapshotCursor: null,
              loading: false,
              error: message,
              errorStatus: 400,
              loadedAt: null,
              pageNotice: null,
            }
          : state,
      );
      return;
    }
    const message = toUserMessage(error);
    const status = error instanceof ApiError ? error.status : null;
    jobs.update((state) =>
      state.queryKey === key
        ? {
            ...state,
            loading: false,
            error: message,
            errorStatus: status,
          }
        : state,
    );
    throw error;
  }
}

async function loadJobSnapshot(
  id: string,
  signal: AbortSignal,
): Promise<void> {
  const orderAtStart = eventOrder;
  jobDetail.update((state) => {
    if (state.id === id) {
      return {
        ...state,
        loading: true,
        error: null,
        errorStatus: null,
        notFound: false,
      };
    }
    return {
      id,
      job: null,
      loading: true,
      error: null,
      errorStatus: null,
      notFound: false,
      loadedAt: null,
    };
  });

  try {
    const snapshot = await fetchJob(id, signal);
    if (signal.aborted) {
      throw new DOMException('Aborted', 'AbortError');
    }
    const buffered = bufferedJobEvents.get(id);
    const job =
      buffered && buffered.order > orderAtStart ? buffered.job : snapshot;
    jobDetail.update((state) =>
      state.id === id
        ? {
            ...state,
            job,
            loading: false,
            error: null,
            errorStatus: null,
            notFound: false,
            loadedAt: new Date().toISOString(),
          }
        : state,
    );
  } catch (error) {
    if (isAbortError(error)) {
      jobDetail.update((state) =>
        state.id === id ? { ...state, loading: false } : state,
      );
      throw error;
    }
    if (error instanceof ApiError && error.status === 404) {
      jobDetail.update((state) =>
        state.id === id
          ? {
              ...state,
              job: null,
              loading: false,
              error: null,
              errorStatus: 404,
              notFound: true,
              loadedAt: null,
            }
          : state,
      );
      return;
    }
    const message = toUserMessage(error);
    const status = error instanceof ApiError ? error.status : null;
    jobDetail.update((state) =>
      state.id === id
        ? {
            ...state,
            loading: false,
            error: message,
            errorStatus: status,
          }
        : state,
    );
    throw error;
  }
}

async function applyRouteSnapshot(
  route: ParsedRoute,
  query: URLSearchParams,
  signal: AbortSignal,
): Promise<void> {
  switch (route.name) {
    case 'workers':
      await loadWorkersSnapshot(signal);
      break;
    case 'worker':
      if (route.id) await loadWorkerSnapshot(route.id, signal);
      break;
    case 'jobs':
      await loadJobsSnapshot(parseJobsQuery(query), signal);
      break;
    case 'job':
      if (route.id) await loadJobSnapshot(route.id, signal);
      break;
    default:
      break;
  }
}

function settleLoadingAfterRecoveryFailure(): void {
  overview.update((state) => ({ ...state, loading: false }));
  health.update((state) => ({ ...state, loading: false }));
  workers.update((state) => ({ ...state, loading: false }));
  workerDetail.update((state) => ({ ...state, loading: false }));
  jobs.update((state) => ({ ...state, loading: false }));
  jobDetail.update((state) => ({ ...state, loading: false }));
}

function scheduleRetry(message: string, immediate: boolean): void {
  closeEventSource();
  if (recoveryTimer) {
    clearTimeout(recoveryTimer);
    recoveryTimer = null;
  }

  let delay = 0;
  if (!immediate) {
    const index = Math.min(retryAttempt, RETRY_DELAYS_MS.length - 1);
    delay = RETRY_DELAYS_MS[index];
    retryAttempt += 1;
  }

  syncingRecovery = false;
  connection.update((state) => ({
    ...state,
    phase: 'stale',
    message,
    reconnectAt: delay > 0 ? Date.now() + delay : null,
    syncing: false,
    attempt: retryAttempt,
  }));

  recoveryTimer = setTimeout(() => {
    recoveryTimer = null;
    startRecovery('Resynchronizing snapshot and event stream');
  }, delay);
}

function streamFailed(
  reason: string,
  options: { immediate?: boolean; recoveryMessage?: string } = {},
): void {
  epoch += 1;
  closeEventSource();
  abortBackground();
  syncingRecovery = false;
  if (recoveryTimer) {
    clearTimeout(recoveryTimer);
    recoveryTimer = null;
  }

  if (!options.immediate) {
    scheduleRetry(reason, false);
    return;
  }

  connection.update((state) => ({
    ...state,
    phase: 'stale',
    message: reason,
    reconnectAt: null,
    syncing: false,
    attempt: retryAttempt,
  }));

  recoveryTimer = setTimeout(() => {
    recoveryTimer = null;
    startRecovery(
      options.recoveryMessage ??
        'Resynchronizing snapshot and event stream after stream reset',
    );
  }, 0);
}

async function performRecovery(token: number): Promise<void> {
  const controller = new AbortController();
  activeController = controller;
  const loc = get(location);
  const startLocationKey = locationKey(loc);
  const startRouteEpoch = routeEpoch;

  try {
    const overviewSnapshot = await fetchOverview(controller.signal);
    if (token !== epoch) return;
    const healthSnapshot = await fetchHealth(controller.signal);
    if (token !== epoch) return;

    await applyRouteSnapshot(loc.route, loc.query, controller.signal);
    if (token !== epoch) return;

    if (
      startRouteEpoch !== routeEpoch ||
      startLocationKey !== locationKey(get(location))
    ) {
      startRecovery('Resynchronizing snapshot and event stream');
      return;
    }

    applyOverviewSnapshot(overviewSnapshot);
    applyHealthSnapshot(healthSnapshot);

    const cursor = overviewSnapshot.cursor || healthSnapshot.cursor;
    if (!cursor) {
      throw new ApiError(
        'The coordinator snapshot did not include an event cursor.',
        0,
        'invalid-response',
      );
    }

    if (activeController === controller) activeController = null;
    openEventStream(cursor, token);
  } catch (error) {
    if (token !== epoch || isAbortError(error)) return;
    if (activeController === controller) activeController = null;
    syncingRecovery = false;
    settleLoadingAfterRecoveryFailure();
    scheduleRetry(recoveryFailureMessage(error), false);
  }
}

function startRecovery(message: string, initial = false): void {
  if (recoveryTimer) {
    clearTimeout(recoveryTimer);
    recoveryTimer = null;
  }
  if (activeController) {
    activeController.abort();
    activeController = null;
  }
  if (viewController) {
    viewController.abort();
    viewController = null;
  }
  abortBackground();
  closeEventSource();

  bufferedJobEvents.clear();
  bufferedWorkerEvents.clear();

  const token = ++epoch;
  syncingRecovery = true;

  connection.update((state) => ({
    ...state,
    phase:
      initial || (!state.lastSyncedAt && retryAttempt === 0)
        ? 'connecting'
        : 'stale',
    message,
    reconnectAt: null,
    syncing: true,
    attempt: retryAttempt,
  }));

  void performRecovery(token);
}

function markEvent(): void {
  if (get(connection).phase !== 'live') return;
  connection.update((state) => ({
    ...state,
    lastEventAt: new Date().toISOString(),
  }));
}

function parseEventData(event: Event): unknown {
  try {
    return JSON.parse((event as MessageEvent).data);
  } catch {
    return null;
  }
}

function eventSequence(event: Event): string {
  return (event as MessageEvent).lastEventId || '';
}

function openEventStream(cursor: string, token: number): void {
  const source = new EventSource(eventsUrl(cursor));
  eventSource = source;

  if (streamOpenTimer) clearTimeout(streamOpenTimer);
  streamOpenTimer = setTimeout(() => {
    if (eventSource === source && token === epoch) {
      streamFailed('Event stream did not open in time', { immediate: false });
    }
  }, STREAM_OPEN_TIMEOUT_MS);

  source.onopen = () => {
    if (eventSource !== source || token !== epoch) return;
    if (streamOpenTimer) {
      clearTimeout(streamOpenTimer);
      streamOpenTimer = null;
    }
    retryAttempt = 0;
    syncingRecovery = false;
    connection.update((state) => ({
      ...state,
      phase: 'live',
      message: 'Live',
      lastSyncedAt: new Date().toISOString(),
      reconnectAt: null,
      attempt: 0,
      syncing: false,
    }));
  };

  source.onerror = () => {
    if (eventSource !== source || token !== epoch) return;
    streamFailed('Event stream interrupted', { immediate: false });
  };

  const isCurrent = (): boolean =>
    eventSource === source && token === epoch;

  source.addEventListener('job.updated', (event) => {
    if (!isCurrent()) return;
    markEvent();
    handleJobUpdated(parseEventData(event), eventSequence(event));
  });

  source.addEventListener('worker.updated', (event) => {
    if (!isCurrent()) return;
    markEvent();
    handleWorkerUpdated(parseEventData(event), eventSequence(event));
  });

  source.addEventListener('availability.updated', (event) => {
    if (!isCurrent()) return;
    markEvent();
    handleAvailabilityUpdated(parseEventData(event));
  });

  source.addEventListener('health.updated', (event) => {
    if (!isCurrent()) return;
    markEvent();
    handleHealthUpdated(parseEventData(event), eventSequence(event));
  });

  source.addEventListener('resync', (event) => {
    if (!isCurrent()) return;
    const payload = parseEventData(event);
    const reason =
      isRecord(payload) && typeof payload.reason === 'string'
        ? payload.reason
        : null;
    streamFailed(
      `Coordinator requested a full resync (${resyncReasonLabel(reason)}).`,
      {
        immediate: true,
        recoveryMessage:
          'Resynchronizing snapshot and event stream after coordinator resync',
      },
    );
  });
}

function normalizeEventDependency(value: unknown): DependencyHealth {
  if (!isRecord(value)) return { status: 'unavailable' };
  return {
    status:
      typeof value.status === 'string' ? value.status : 'unavailable',
    ...(typeof value.checked_at === 'string'
      ? { checked_at: value.checked_at }
      : {}),
    ...(typeof value.error === 'string' ? { error: value.error } : {}),
  };
}

function normalizeEventDependencies(value: unknown): DependenciesHealth | null {
  if (!isRecord(value)) return null;
  return {
    nats: normalizeEventDependency(value.nats),
    sqlite: normalizeEventDependency(value.sqlite),
    object_storage: normalizeEventDependency(value.object_storage),
  };
}

function normalizeEventCoordinator(value: unknown): CoordinatorHealth | null {
  if (!isRecord(value) || typeof value.available !== 'boolean') return null;
  return {
    available: value.available,
    ...(typeof value.version === 'string' && value.version
      ? { version: value.version }
      : {}),
  };
}

function handleHealthUpdated(payload: unknown, sequence: string): void {
  if (!isRecord(payload)) return;
  const coordinator = normalizeEventCoordinator(payload.coordinator);
  const dependencies = normalizeEventDependencies(payload.dependencies);
  if (!coordinator || !dependencies) return;

  const previous = get(health).data;
  if (
    sequence &&
    previous?.cursor &&
    sequenceAtOrBefore(sequence, previous.cursor)
  ) {
    // Replayed event already reflected by the current health snapshot.
    return;
  }

  const checkedAt =
    typeof payload.checked_at === 'string' && payload.checked_at
      ? payload.checked_at
      : new Date().toISOString();
  const previousCursor = previous?.cursor ?? '';
  const cursor = sequence || previousCursor;

  applyHealthSnapshot({
    checked_at: checkedAt,
    cursor,
    coordinator,
    dependencies,
  });
  overview.update((state) =>
    state.data
      ? {
          ...state,
          data: {
            ...state.data,
            checked_at: checkedAt,
            coordinator,
            dependencies,
          },
        }
      : state,
  );
}

function sequenceAtOrBefore(candidate: string, reference: string): boolean {
  const comparison = compareSequence(candidate, reference);
  return comparison !== null && comparison <= 0;
}

function sequenceBefore(candidate: string, reference: string): boolean {
  const comparison = compareSequence(candidate, reference);
  return comparison !== null && comparison < 0;
}

function handleWorkerUpdated(payload: unknown, sequence: string): void {
  if (!isRecord(payload) || typeof payload.id !== 'string') return;
  const worker = payload as unknown as MonitorWorker;
  const receivedAt = new Date().toISOString();
  const order = ++eventOrder;

  rememberBufferedEvent(bufferedWorkerEvents, worker.id, {
    worker,
    sequence,
    order,
  });
  workers.update((state) =>
    applyWorkerToWorkersState(state, worker, sequence),
  );

  workerDetail.update((state) =>
    state.id === worker.id
      ? {
          ...state,
          worker,
          loading: false,
          error: null,
          notFound: false,
          loadedAt: receivedAt,
        }
      : state,
  );

  scheduleOverviewRefresh();
}

function extractJob(payload: unknown): MonitorJob | null {
  if (!isRecord(payload) || !isRecord(payload.job)) return null;
  if (typeof payload.job.id !== 'string' || !payload.job.id) return null;
  return payload.job as unknown as MonitorJob;
}

function handleJobUpdated(payload: unknown, sequence: string): void {
  const job = extractJob(payload);
  if (!job) return;
  const receivedAt = new Date().toISOString();
  const order = ++eventOrder;

  rememberBufferedEvent(bufferedJobEvents, job.id, { job, sequence, order });

  jobDetail.update((state) =>
    state.id === job.id
      ? {
          ...state,
          job,
          loading: false,
          error: null,
          errorStatus: null,
          notFound: false,
          loadedAt: receivedAt,
        }
      : state,
  );

  jobs.update((state) => applyJobToJobsState(state, job, sequence));

  scheduleOverviewRefresh();
}

function handleAvailabilityUpdated(payload: unknown): void {
  if (!isRecord(payload)) return;
  if (typeof payload.worker_id !== 'string') return;
  if (typeof payload.desired_mode !== 'string') return;

  const event: AvailabilityUpdatedEvent = {
    worker_id: payload.worker_id,
    desired_mode: payload.desired_mode,
    revision:
      typeof payload.revision === 'number' && Number.isFinite(payload.revision)
        ? payload.revision
        : 0,
    updated_at:
      typeof payload.updated_at === 'string' && payload.updated_at
        ? payload.updated_at
        : new Date().toISOString(),
  };

  workerDetail.update((state) =>
    state.id === event.worker_id
      ? { ...state, policyEvent: event }
      : state,
  );
}

function scheduleOverviewRefresh(): void {
  if (get(connection).phase !== 'live' || syncingRecovery) return;
  if (overviewTimer) clearTimeout(overviewTimer);
  overviewTimer = setTimeout(() => {
    overviewTimer = null;
    void refreshOverviewSilently();
  }, OVERVIEW_REFRESH_DEBOUNCE_MS);
}

async function refreshOverviewSilently(): Promise<void> {
  if (get(connection).phase !== 'live' || syncingRecovery) return;

  if (backgroundController) {
    backgroundController.abort();
    backgroundController = null;
  }
  const controller = new AbortController();
  backgroundController = controller;
  const token = epoch;

  try {
    const snapshot = await fetchOverview(controller.signal);
    if (token !== epoch || get(connection).phase !== 'live') return;

    const currentHealth = get(health).data;
    const preserveHealth =
      currentHealth !== null &&
      Boolean(currentHealth.cursor) &&
      Boolean(snapshot.cursor) &&
      sequenceBefore(snapshot.cursor, currentHealth.cursor);

    if (preserveHealth && currentHealth) {
      applyOverviewSnapshot({
        ...snapshot,
        checked_at: currentHealth.checked_at,
        coordinator: currentHealth.coordinator,
        dependencies: currentHealth.dependencies,
      });
      return;
    }

    applyOverviewSnapshot(snapshot);
    const checkedAt = new Date().toISOString();
    health.update((state) => ({
      ...state,
      data: state.data
        ? {
            ...state.data,
            checked_at: snapshot.checked_at,
            cursor: snapshot.cursor,
            coordinator: snapshot.coordinator,
            dependencies: snapshot.dependencies,
          }
        : {
            checked_at: snapshot.checked_at,
            cursor: snapshot.cursor,
            coordinator: snapshot.coordinator,
            dependencies: snapshot.dependencies,
          },
      loading: false,
      error: null,
      loadedAt: checkedAt,
    }));
  } catch (error) {
    if (isAbortError(error)) return;
    if (
      token === epoch &&
      get(connection).phase === 'live' &&
      isConnectivityFailure(error)
    ) {
      streamFailed('Snapshot refresh failed', { immediate: false });
    }
  } finally {
    if (backgroundController === controller) backgroundController = null;
  }
}

async function runLiveRouteLoad(
  route: ParsedRoute,
  query: URLSearchParams,
): Promise<void> {
  if (viewController) {
    viewController.abort();
    viewController = null;
  }
  const controller = new AbortController();
  viewController = controller;

  try {
    await applyRouteSnapshot(route, query, controller.signal);
  } catch (error) {
    if (isAbortError(error)) return;
    if (
      isConnectivityFailure(error) &&
      get(connection).phase === 'live'
    ) {
      streamFailed('Snapshot request failed', { immediate: false });
    }
  } finally {
    if (viewController === controller) viewController = null;
  }
}

export function initMonitor(): () => void {
  if (initialized) return () => {};
  initialized = true;
  lastLocationKey = locationKey(get(location));

  const unsubscribe = location.subscribe((loc) => {
    const key = locationKey(loc);
    if (key === lastLocationKey) return;
    lastLocationKey = key;
    routeEpoch += 1;

    if (get(connection).phase === 'live') {
      void runLiveRouteLoad(loc.route, loc.query);
    } else {
      startRecovery('Resynchronizing snapshot and event stream for this view');
    }
  });

  const onOnline = () => {
    if (get(connection).phase !== 'live') {
      startRecovery('Network available — resynchronizing snapshot and stream');
    }
  };
  window.addEventListener('online', onOnline);

  startRecovery('Connecting to the coordinator', true);

  return () => {
    unsubscribe();
    window.removeEventListener('online', onOnline);
    initialized = false;
    epoch += 1;
    syncingRecovery = false;
    if (recoveryTimer) {
      clearTimeout(recoveryTimer);
      recoveryTimer = null;
    }
    if (activeController) {
      activeController.abort();
      activeController = null;
    }
    if (viewController) {
      viewController.abort();
      viewController = null;
    }
    abortBackground();
    closeEventSource();
  };
}

export function manualRefresh(): void {
  retryAttempt = 0;
  startRecovery('Refreshing snapshot and event stream');
}

export function retryNow(): void {
  if (recoveryTimer) {
    clearTimeout(recoveryTimer);
    recoveryTimer = null;
  }
  startRecovery('Retrying coordinator connection');
}

export function reloadCurrentView(): void {
  if (get(connection).phase === 'live') {
    const loc = get(location);
    void runLiveRouteLoad(loc.route, loc.query);
  } else {
    retryNow();
  }
}

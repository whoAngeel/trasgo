import { get, writable } from 'svelte/store';

export type RouteName =
  | 'overview'
  | 'workers'
  | 'worker'
  | 'jobs'
  | 'job'
  | 'not-found';

export interface ParsedRoute {
  name: RouteName;
  id?: string;
}

export interface LocationState {
  pathname: string;
  search: string;
  query: URLSearchParams;
  route: ParsedRoute;
  href: string;
}

function safeDecode(value: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

function parseRoute(pathname: string): ParsedRoute {
  const clean = pathname.replace(/\/+$/, '') || '/';
  const segments = clean.split('/').filter(Boolean).map(safeDecode);

  if (segments.length === 0) return { name: 'overview' };
  if (segments.length === 1 && segments[0] === 'workers') {
    return { name: 'workers' };
  }
  if (segments.length === 2 && segments[0] === 'workers') {
    return { name: 'worker', id: segments[1] };
  }
  if (segments.length === 1 && segments[0] === 'jobs') {
    return { name: 'jobs' };
  }
  if (segments.length === 2 && segments[0] === 'jobs') {
    return { name: 'job', id: segments[1] };
  }
  return { name: 'not-found' };
}

function parseLocation(pathname: string, search: string): LocationState {
  const query = new URLSearchParams(search);
  return {
    pathname,
    search,
    query,
    route: parseRoute(pathname),
    href: `${pathname}${search}`,
  };
}

function initialLocation(): LocationState {
  if (typeof window === 'undefined') {
    return parseLocation('/', '');
  }
  return parseLocation(window.location.pathname, window.location.search);
}

export const location = writable<LocationState>(initialLocation());

if (typeof window !== 'undefined') {
  window.addEventListener('popstate', () => {
    location.set(
      parseLocation(window.location.pathname, window.location.search),
    );
  });
}

export function navigate(href: string): void {
  if (typeof window === 'undefined') return;

  const current = get(location);
  if (current.href === href) {
    return;
  }

  window.history.pushState({}, '', href);
  location.set(parseLocation(window.location.pathname, window.location.search));
  window.scrollTo({ top: 0, left: 0, behavior: 'auto' });
}

export function buildUrl(
  pathname: string,
  params: Record<string, string | number | undefined | null> = {},
): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null) continue;
    const text = String(value).trim();
    if (text === '') continue;
    search.set(key, text);
  }
  const query = search.toString();
  return query ? `${pathname}?${query}` : pathname;
}

export function jobDetailHref(jobId: string, query: URLSearchParams): string {
  const base = `/jobs/${encodeURIComponent(jobId)}`;
  const search = query.toString();
  return search ? `${base}?${search}` : base;
}

export function workerDetailHref(workerId: string): string {
  return `/workers/${encodeURIComponent(workerId)}`;
}

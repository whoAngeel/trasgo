export interface DashboardConfig {
  environment: string;
  apiBase: string;
}

function trimTrailingSlashes(value: string): string {
  return value.replace(/\/+$/, '');
}

function runtimeConfig(): {
  environment?: string;
  monitorApiBase?: string;
  apiBase?: string;
} {
  if (typeof window === 'undefined') return {};
  return window.__TRASGO_DASHBOARD_CONFIG__ ?? {};
}

const runtime = runtimeConfig();
const buildEnvironment = import.meta.env.VITE_DASHBOARD_ENVIRONMENT?.trim();
const buildApiBase = import.meta.env.VITE_MONITOR_API_BASE?.trim();

export const dashboardConfig: DashboardConfig = {
  environment:
    runtime.environment?.trim() || buildEnvironment || 'Unconfigured',
  apiBase: trimTrailingSlashes(
    runtime.monitorApiBase?.trim() ||
      runtime.apiBase?.trim() ||
      buildApiBase ||
      '/api/v1/monitor',
  ),
};

/// <reference types="svelte" />
/// <reference types="vite/client" />

interface ImportMetaEnv {
  readonly VITE_DASHBOARD_ENVIRONMENT?: string;
  readonly VITE_MONITOR_API_BASE?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}

interface Window {
  __TRASGO_DASHBOARD_CONFIG__?: {
    environment?: string;
    monitorApiBase?: string;
    /** Optional alias for monitorApiBase. */
    apiBase?: string;
  };
}

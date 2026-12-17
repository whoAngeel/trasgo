import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

// In development, /api is proxied to a locally running dashboard service.
// Production builds are served by the dashboard service itself on the same
// origin, so no proxy is involved there.
const devProxyTarget =
  process.env.DASHBOARD_DEV_PROXY_TARGET ?? 'http://127.0.0.1:8080';

export default defineConfig({
  plugins: [svelte()],
  server: {
    host: '127.0.0.1',
    port: 5173,
    proxy: {
      '/api': {
        target: devProxyTarget,
        // Preserve the browser's loopback Host (127.0.0.1:5173) so the
        // dashboard host/origin validation matches the browser Origin.
        // Changing Host here would make Origin and Host disagree.
        changeOrigin: false,
      },
    },
  },
  build: {
    target: 'es2022',
    sourcemap: false,
  },
});

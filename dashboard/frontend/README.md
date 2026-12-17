# Trasgo Operations Dashboard — Frontend

Read-only Svelte dashboard for monitoring the Trasgo coordinator, its dependencies, workers, and jobs. It implements `docs/monitoring-dashboard-prd.md` and consumes the contract in `docs/monitoring-dashboard-api.md`.

The interface is English-only, dark, desktop-first, and read-only. The browser never receives the coordinator credential and the frontend performs no mutating requests.

## Run and build

```sh
npm install
npm run dev
npm run build
npm run preview
npm run check
```

`npm run dev` serves the SPA on `127.0.0.1:5173` and proxies `/api` to the dashboard service. The proxy target defaults to `http://127.0.0.1:8080` and can be changed with `DASHBOARD_DEV_PROXY_TARGET`.

Production builds emit static files in `dist/`. The dashboard service is expected to serve them on the same origin as the read-only API, with SPA history fallback so `/workers`, `/workers/:id`, `/jobs`, and `/jobs/:id` return `index.html`.

## Configuration

| Setting | Default | Purpose |
| --- | --- | --- |
| `window.__TRASGO_DASHBOARD_CONFIG__.environment` | — | Runtime environment label shown in the sidebar. Injected by the dashboard service before the app bundle. |
| `window.__TRASGO_DASHBOARD_CONFIG__.monitorApiBase` | — | Runtime base path for the dashboard service API. The compatibility alias `apiBase` is also accepted. |
| `VITE_DASHBOARD_ENVIRONMENT` | `Unconfigured` | Build-time fallback for the environment label. |
| `VITE_MONITOR_API_BASE` | `/api/v1/monitor` | Build-time fallback for the API base path. |
| `DASHBOARD_DEV_PROXY_TARGET` | `http://127.0.0.1:8080` | Vite development proxy target only. |

The dashboard service injects this runtime configuration into `<head>` before the module script:

```html
<script>
  window.__TRASGO_DASHBOARD_CONFIG__ = {
    environment: 'production',
    monitorApiBase: '/api/v1/monitor'
  };
</script>
```

If the service has a different configuration mechanism, adapt `src/lib/config.ts`; no additional config endpoint is assumed.

## Views and behavior

- **Overview (`/`)**: coordinator availability and version, worker/job counters as a signal matrix, active issues, and separate coordinator and dependency health checks. Dependency cards show status, `checked_at`, and the fixed error text supplied by the API.
- **Workers (`/workers`)**: effective worker state (`idle`, `busy`, `paused`, `offline`, or unavailable), last communication, and applied availability with revision and currentness. Missing, stale, and unavailable values are labeled explicitly.
- **Worker detail (`/workers/:id`)**: effective state, last communication, registration time, applied availability, hardware/capabilities, and the latest observed desired-availability policy event when one arrives over SSE.
- **Jobs (`/jobs`)**: URL-backed filters for job ID (`q`), state, and type, with cursor pagination. Filters and cursor survive navigation, refresh, and opening a detail. The default page size is 25; a valid `limit` of 1–100 in the URL is preserved.
- **Job detail (`/jobs/:id`)**: state, progress, attempts, worker/document references, timestamps, and the coordinator-sanitized `last_error`. Job input, result, per-attempt history, document content, and raw errors are never requested or rendered.
- **Screens**: page titles update on route changes. Skip link, landmarks, semantic headings, table markup for jobs, real labels for filters, visible focus rings, and reduced-motion handling are included.

## SSE and connection states

The browser uses `EventSource` against the same-origin dashboard service. It never sets an `Authorization` header.

1. **Bootstrap or recovery snapshot**: fetch `/overview`, `/health`, and the active view snapshot. The event cursor is taken from the overview snapshot (falling back to health). Job/worker views are fetched for the current URL so filters and cursor are preserved.
2. **Stream attach**: open `/events?after=<cursor>`. Data remains marked **Stale data** and the connection is not **Live** until the stream's `open` event fires. Replayed events are handled idempotently.
3. **Live updates**:
   - `job.updated`: updates an open job detail immediately. On the job list, rows are updated in place; if a state/type change or an unseen job could alter membership or order, a notice asks the operator to reload the first page without moving rows unexpectedly. Active filters are preserved.
   - `worker.updated`: updates matching rows and open worker detail in place; newly seen workers are appended if the list is loaded.
   - `availability.updated`: treated as a desired-availability policy change, not as proof of applied availability. It is recorded on the open worker detail; applied availability continues to come from the worker projection (`worker.updated`).
   - `health.updated`: updates coordinator and dependency health immediately.
   - Overview counters are refreshed from `/overview` with a short debounce (350 ms) after job/worker events rather than being recomputed locally.
4. **Failure and resync**: on stream error, failed handshake, network failure of a snapshot refresh, or a `resync` event, the client closes its `EventSource` (disabling implicit automatic reconnect), marks all data stale, and enters a bounded backoff retry (`1s, 2s, 4s, 8s, 15s`). Each retry repeats the full snapshot-plus-stream recovery. Manual **Refresh now** and **Retry now** run the same coherent recovery immediately.
5. **Resync cursor**: the stream is reopened with `?after=<snapshot cursor>`. The client does not rely on `Last-Event-ID`; the service may still honor it, but `after` is the contract used here.

When the connection is lost, stale data stays visible with stale badges/banners, and the last confirmed snapshot time is shown. When no snapshot has ever loaded, pages show an explicit unavailable state with a retry action.

## Contract assumptions

These assumptions are deliberate where `docs/monitoring-dashboard-api.md` leaves room for implementation detail:

- **Same-origin service API**: the browser calls the dashboard service at `/api/v1/monitor/*`, assuming that service proxies the read-only coordinator monitor API and SSE stream without requiring browser-side credentials. The frontend only issues `GET` requests and `EventSource` connections.
- **SPA history fallback**: the service serving `dist/` must return `index.html` for client-side routes. URLs use the root base path; if served under a subpath, the Vite base and router paths need adjustment.
- **Worker list envelope**: `GET /monitor/workers` is normally `{items: [...], cursor}`; a bare array or `{workers: [...]}` is also tolerated for compatibility. Worker detail is the `MonitorWorker` object directly, with `null` timestamps when in-memory state is absent.
- **Worker unavailable/stale markers**: the UI consumes the documented `stale` and `unavailable` booleans (and tolerates `data_stale`) on worker projections. It also infers unavailable/stale presentation from missing state, missing `last_seen`, missing `applied_mode`, `availability.current === false`, `offline`, and the global connection state.
- **Job list response**: `{items, next_cursor?, cursor}` is treated literally. `cursor` is stored as the snapshot sequence for the current page; `next_cursor` drives the next-page link. Invalid/expired cursors (`400`) show a recovery action that returns to the first page with the same filters.
- **Replayed event suppression**: event ids are compared to a job page's snapshot `cursor` when both use the same comparable sequence form (the coordinator's `v1.<instance>.<seq>` form for the same instance, or plain decimal sequences), to avoid false page-change notices for replayed events already included in the snapshot. Other opaque ids are applied idempotently.
- **Live snapshot race handling**: while a job or worker list request is in flight, live events are buffered by id and reconciled against the returned snapshot cursor, so events that arrive before the list response are not lost when the snapshot is applied.
- **SSE cursor validation**: the stream is opened with `?after=<snapshot cursor>`. If the cursor is rejected or expired, the coordinator emits `resync`; the client discards trust in displayed data, refetches, and reconnects. The client also tolerates the legacy `0` cursor.
- **Cursor reuse after changes**: when a job page is marked as changed, **Reload first page** clears `cursor` while preserving `q`, `state`, `type`, and any valid `limit`; it does not reuse the old cursor to move rows. The API contract states cursors are not reused to skip rows after changes.
- **Type filter suggestions**: because configured job types are dynamic, `simulation` and `matmul` are offered as initial suggestions alongside types observed on the current page and the active URL filter. The type input remains free text so any configured type can be filtered.
- **Job states**: state filter choices are the six documented states (`pending`, `assigned`, `running`, `completed`, `failed`, `canceled`); an unrecognized state already present in the URL is preserved as a selectable option.
- **Health response**: coordinator and dependencies are normalized defensively; a missing/malformed dependency is shown as unavailable rather than crashing the dashboard. `/health` is never used for this panel; only `/monitor/health` (or its fields in `/overview` and `health.updated`) is used.
- **Health updates**: `health.updated` updates the health panel and the coordinator/dependency portion of the overview; overview counters refresh separately from `/overview`.
- **Desired vs applied availability**: `availability.updated` is assumed to describe desired availability changes from external control operations. The UI surfaces the observation only as a policy event and does not claim the worker applied it until `worker.updated` reports it.
- **Error display**: `last_error` and dependency errors are rendered as plain text with Svelte escaping (never `{@html}`), preserving the coordinator's sanitized, length-limited contract. No job input, result, document body, lease token, or credential is rendered.
- **Timestamps**: API timestamps are parsed as ISO-8601 instants and displayed in the browser's local timezone with a short zone label. Missing or invalid timestamps appear as `Unavailable`.
- **Environment label**: no environment endpoint is assumed. The service injects the runtime config or the environment comes from build-time configuration; otherwise the sidebar shows `Unconfigured`.

## Project layout

```text
src/
  App.svelte               route shell, monitor initialization, page titles
  app.css                  design tokens, layout, components, states
  lib/
    api.ts                 read-only GET client and response normalization
    config.ts              build/runtime configuration
    format.ts              timestamps, progress, VRAM, availability helpers
    labels.ts              state/label/tone mappings
    monitor.ts             stores, SSE lifecycle, coherent snapshot recovery
    router.ts              History API routing and query helpers
    components/            sidebar, topbar, banners, badges, timestamps, states
    pages/                 overview, workers, worker detail, jobs, job detail
```

No tests were executed for this frontend task, per project instruction. `npm run check` and `npm run build` are available for static verification when desired.

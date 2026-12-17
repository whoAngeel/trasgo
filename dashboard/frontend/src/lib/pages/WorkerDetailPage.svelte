<script lang="ts">
  import {
    connection,
    reloadCurrentView,
    workerDetail,
  } from '../monitor';
  import { location } from '../router';
  import {
    availabilityModeLabel,
    workerIsStale,
    workerStateMeta,
  } from '../labels';
  import { formatVram, primaryText, workerAvailability } from '../format';
  import Link from '../components/Link.svelte';
  import LoadingPanel from '../components/LoadingPanel.svelte';
  import ErrorPanel from '../components/ErrorPanel.svelte';
  import EmptyState from '../components/EmptyState.svelte';
  import StatusBadge from '../components/StatusBadge.svelte';
  import StaleTag from '../components/StaleTag.svelte';
  import Timestamp from '../components/Timestamp.svelte';

  $: routeId = $location.route.id ?? '';
  $: detail = $workerDetail.id === routeId ? $workerDetail : null;
  $: worker = detail?.worker ?? null;
  $: stale = $connection.phase !== 'live';
  $: stateMeta = worker ? workerStateMeta(worker) : null;
  $: av = worker ? workerAvailability(worker) : null;
  $: capabilities = Array.isArray(worker?.capabilities)
    ? worker.capabilities
        .map((item) => primaryText(item))
        .filter((item): item is string => item !== null)
    : [];
  $: policyEvent = detail?.policyEvent ?? null;
</script>

<div class="page">
  <div class="page-heading">
    <div>
      <Link href="/workers" variant="back">← Back to workers</Link>
      <p class="eyebrow">Worker detail</p>
      <h1 class="mono detail-id">{routeId || 'Worker'}</h1>
      {#if worker}
        <p class="page-lede">
          {primaryText(worker.hostname) ?? 'Hostname unavailable'} · {primaryText(worker.gpu_model) ?? 'GPU unavailable'}
        </p>
      {/if}
    </div>
    <div class="heading-meta">
      <StaleTag />
      {#if stateMeta}
        <StatusBadge
          label={stateMeta.label}
          tone={stateMeta.tone}
          stale={stale || workerIsStale(worker!)}
        />
      {/if}
    </div>
  </div>

  {#if detail?.error && !worker}
    <ErrorPanel
      title="Unable to load worker"
      message={detail.error}
      onRetry={reloadCurrentView}
    />
  {:else if detail?.notFound}
    <EmptyState
      title="Worker not found"
      message="No registered worker matches this identifier. It may not have reported since the coordinator restarted."
    />
  {:else if !worker}
    <LoadingPanel label="Loading worker detail" />
  {:else}
    {#if detail?.error}
      <div class="inline-error" role="alert">
        <span>{detail.error}</span>
        <button type="button" class="button button-secondary" onclick={reloadCurrentView}>
          Reload worker
        </button>
      </div>
    {/if}

    {#if stateMeta && stateMeta.key === 'unavailable'}
      <div class="callout callout-warn">
        <span class="callout-mark" aria-hidden="true">!</span>
        <p>
          Effective state is unavailable. In-memory worker state can disappear after a coordinator
          restart; it remains unavailable until the worker reports again.
        </p>
      </div>
    {/if}

    {#if workerIsStale(worker)}
      <div class="callout callout-warn">
        <span class="callout-mark" aria-hidden="true">!</span>
        <p>Worker telemetry is marked stale by the coordinator. Values may be outdated.</p>
      </div>
    {/if}

    <div class="detail-grid">
      <section class="panel detail-panel" aria-labelledby="effective-title">
        <div class="panel-header">
          <div>
            <p class="panel-kicker">Runtime</p>
            <h2 id="effective-title" class="panel-title">Effective state</h2>
          </div>
          <StatusBadge
            label={stateMeta!.label}
            tone={stateMeta!.tone}
            stale={stale || workerIsStale(worker)}
          />
        </div>

        <dl class="detail-list">
          <div class="detail-row">
            <dt>Worker ID</dt>
            <dd class="mono">{worker.id}</dd>
          </div>
          <div class="detail-row">
            <dt>Effective state</dt>
            <dd>{stateMeta!.label}</dd>
          </div>
          <div class="detail-row">
            <dt>Last communication</dt>
            <dd><Timestamp value={worker.last_seen} mode="both" /></dd>
          </div>
          <div class="detail-row">
            <dt>Registered at</dt>
            <dd><Timestamp value={worker.registered_at} mode="both" /></dd>
          </div>
        </dl>
        <p class="panel-footnote">
          Effective state is derived by the coordinator from worker reports and heartbeat freshness.
        </p>
      </section>

      <section class="panel detail-panel" aria-labelledby="availability-title">
        <div class="panel-header">
          <div>
            <p class="panel-kicker">Control</p>
            <h2 id="availability-title" class="panel-title">Applied availability</h2>
          </div>
          {#if av?.mode}
            <span class="flag" class:flag-warn={!av.current}>
              {av.current ? 'Current report' : 'Not current'}
            </span>
          {/if}
        </div>

        <dl class="detail-list">
          <div class="detail-row">
            <dt>Applied mode</dt>
            <dd>
              {#if av?.mode}
                <span class="mono">{availabilityModeLabel(av.mode)}</span>
              {:else}
                <span class="unavailable-text">Unavailable</span>
              {/if}
            </dd>
          </div>
          <div class="detail-row">
            <dt>Applied revision</dt>
            <dd class="mono">{av?.revision ?? 'Unavailable'}</dd>
          </div>
          <div class="detail-row">
            <dt>Reported at</dt>
            <dd><Timestamp value={av?.reportedAt} mode="both" /></dd>
          </div>
          <div class="detail-row">
            <dt>Report status</dt>
            <dd>
              {#if !av?.mode}
                Unavailable
              {:else if av.current}
                Current
              {:else}
                Not current — waiting for a fresh worker report
              {/if}
            </dd>
          </div>
        </dl>
        <p class="panel-footnote">
          Applied availability is the mode the worker last reported. It is distinct from the worker's
          effective state.
        </p>

        {#if policyEvent}
          <div class="policy-event">
            <p class="field-label">Latest observed availability policy event</p>
            <p class="policy-event-main">
              Desired mode <span class="mono">{availabilityModeLabel(policyEvent.desired_mode)}</span>
              · revision <span class="mono">{policyEvent.revision}</span>
            </p>
            <p class="mini-note">
              Updated <Timestamp value={policyEvent.updated_at} mode="both" />. Desired availability is
              separate from applied availability and takes effect when the worker reports it.
            </p>
          </div>
        {/if}
      </section>

      <section class="panel detail-panel detail-wide" aria-labelledby="hardware-title">
        <div class="panel-header">
          <div>
            <p class="panel-kicker">Capacity</p>
            <h2 id="hardware-title" class="panel-title">Hardware and capabilities</h2>
          </div>
        </div>

        <dl class="detail-list detail-list-columns">
          <div class="detail-row">
            <dt>Hostname</dt>
            <dd>{primaryText(worker.hostname) ?? 'Unavailable'}</dd>
          </div>
          <div class="detail-row">
            <dt>GPU model</dt>
            <dd>{primaryText(worker.gpu_model) ?? 'Unavailable'}</dd>
          </div>
          <div class="detail-row">
            <dt>VRAM</dt>
            <dd class="mono">{formatVram(worker.vram_bytes)}</dd>
          </div>
          <div class="detail-row">
            <dt>Applied availability revision</dt>
            <dd class="mono">{av?.revision ?? 'Unavailable'}</dd>
          </div>
        </dl>

        <div class="capabilities-block">
          <p class="field-label">Capabilities</p>
          {#if capabilities.length === 0}
            <p class="unavailable-text">No capabilities reported</p>
          {:else}
            <ul class="chip-list">
              {#each capabilities as capability (capability)}
                <li class="chip mono">{capability}</li>
              {/each}
            </ul>
          {/if}
        </div>
      </section>
    </div>
  {/if}
</div>

<script lang="ts">
  import {
    connection,
    reloadCurrentView,
    retryNow,
    workers,
  } from '../monitor';
  import { workerDetailHref } from '../router';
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

  $: stale = $connection.phase !== 'live';
  $: items = $workers.items;
</script>

<div class="page">
  <div class="page-heading">
    <div>
      <p class="eyebrow">Fleet</p>
      <h1>Workers</h1>
      <p class="page-lede">
        Effective state, last contact, and applied availability for registered workers.
      </p>
    </div>
    <div class="heading-meta">
      <StaleTag />
      {#if items}
        <span class="as-of">
          {items.length} registered · loaded
          <Timestamp value={$workers.loadedAt} mode="relative" />
        </span>
      {/if}
    </div>
  </div>

  {#if $workers.error && !items}
    <ErrorPanel
      title="Unable to load workers"
      message={$workers.error}
      onRetry={reloadCurrentView}
    />
  {:else if !items}
    {#if $connection.phase === 'stale' && !$connection.syncing}
      <ErrorPanel
        title="No worker snapshot available"
        message="The dashboard could not load the worker list. It will retry automatically."
        onRetry={retryNow}
      />
    {:else}
      <LoadingPanel label="Loading workers" />
    {/if}
  {:else}
    {#if $workers.error}
      <div class="inline-error" role="alert">
        <span>{$workers.error}</span>
        <button type="button" class="button button-secondary" onclick={reloadCurrentView}>
          Reload workers
        </button>
      </div>
    {/if}

    {#if items.length === 0}
      <EmptyState
        title="No workers registered"
        message="Workers appear here after they register with the coordinator. The list updates automatically when workers report."
      />
    {:else}
      <section class="panel list-panel" aria-labelledby="workers-list-title" aria-busy={$workers.loading}>
        <div class="list-header">
          <h2 id="workers-list-title" class="list-heading">Registered workers</h2>
          <span class="list-count">{items.length} total</span>
        </div>
        <ul class="record-list">
          {#each items as worker (worker.id)}
            {@const stateMeta = workerStateMeta(worker)}
            {@const av = workerAvailability(worker)}
            {@const hostname = primaryText(worker.hostname) ?? 'Hostname unavailable'}
            {@const gpu = primaryText(worker.gpu_model) ?? 'GPU unavailable'}
            {@const staleForWorker = stale || workerIsStale(worker)}
            <li class="record-row">
              <Link href={workerDetailHref(worker.id)} variant="row">
                <div class="worker-grid worker-row-grid">
                  <div class="worker-identity">
                    <span class="state-rail tone-{stateMeta.tone}" aria-hidden="true"></span>
                    <div class="identity-copy">
                      <span class="record-id mono">{worker.id}</span>
                      <span class="record-sub">
                        {hostname} · {gpu} · {formatVram(worker.vram_bytes)}
                      </span>
                    </div>
                  </div>

                  <div class="cell-stack">
                    <span class="cell-label">Effective state</span>
                    <StatusBadge
                      label={stateMeta.label}
                      tone={stateMeta.tone}
                      stale={staleForWorker}
                    />
                    {#if workerIsStale(worker) && !stale}
                      <span class="mini-note">Telemetry stale</span>
                    {/if}
                  </div>

                  <div class="cell-stack">
                    <span class="cell-label">Last seen</span>
                    <Timestamp value={worker.last_seen} mode="both" />
                    {#if !primaryText(worker.last_seen)}
                      <span class="mini-note">Unavailable</span>
                    {/if}
                  </div>

                  <div class="cell-stack">
                    <span class="cell-label">Applied availability</span>
                    {#if av.mode}
                      <span class="availability-line">
                        <span class="mono availability-mode">{availabilityModeLabel(av.mode)}</span>
                        <span class="availability-revision">
                          rev {av.revision ?? '—'}
                        </span>
                        {#if !av.current}
                          <span class="mini-flag">not current</span>
                        {/if}
                      </span>
                    {:else}
                      <span class="unavailable-text">Unavailable</span>
                    {/if}
                  </div>

                  <span class="row-chevron" aria-hidden="true">→</span>
                  <span class="visually-hidden">Open worker detail</span>
                </div>
              </Link>
            </li>
          {/each}
        </ul>
      </section>
    {/if}
  {/if}
</div>

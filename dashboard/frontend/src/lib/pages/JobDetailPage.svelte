<script lang="ts">
  import {
    connection,
    jobDetail,
    reloadCurrentView,
  } from '../monitor';
  import { location, workerDetailHref } from '../router';
  import { jobStateMeta } from '../labels';
  import { formatCount, formatProgress, primaryText } from '../format';
  import Link from '../components/Link.svelte';
  import LoadingPanel from '../components/LoadingPanel.svelte';
  import ErrorPanel from '../components/ErrorPanel.svelte';
  import EmptyState from '../components/EmptyState.svelte';
  import StatusBadge from '../components/StatusBadge.svelte';
  import StaleTag from '../components/StaleTag.svelte';
  import Timestamp from '../components/Timestamp.svelte';
  import ProgressBar from '../components/ProgressBar.svelte';

  $: routeId = $location.route.id ?? '';
  $: detail = $jobDetail.id === routeId ? $jobDetail : null;
  $: job = detail?.job ?? null;
  $: stale = $connection.phase !== 'live';
  $: stateMeta = job ? jobStateMeta(job.state) : null;
  $: backHref = $location.query.toString() ? `/jobs?${$location.query.toString()}` : '/jobs';
  $: workerId = job ? primaryText(job.worker_id) : null;
  $: documentId = job ? primaryText(job.document_id) : null;
  $: lastError = job ? primaryText(job.last_error) : null;
</script>

<div class="page">
  <div class="page-heading">
    <div>
      <Link href={backHref} variant="back">← Back to jobs</Link>
      <p class="eyebrow">Job detail</p>
      <h1 class="mono detail-id">{routeId || 'Job'}</h1>
      {#if job}
        <p class="page-lede">
          {primaryText(job.type) ?? 'Unavailable type'} · {job.id}
        </p>
      {/if}
    </div>
    <div class="heading-meta">
      <StaleTag />
      {#if stateMeta}
        <StatusBadge label={stateMeta.label} tone={stateMeta.tone} {stale} />
      {/if}
    </div>
  </div>

  {#if detail?.error && !job}
    <ErrorPanel
      title="Unable to load job"
      message={detail.error}
      onRetry={reloadCurrentView}
    />
  {:else if detail?.notFound}
    <EmptyState
      title="Job not found"
      message="No job matches this identifier in the coordinator history. Check the job ID or return to the filtered list."
    />
  {:else if !job}
    <LoadingPanel label="Loading job detail" />
  {:else}
    {#if detail?.error}
      <div class="inline-error" role="alert">
        <span>{detail.error}</span>
        <button type="button" class="button button-secondary" onclick={reloadCurrentView}>
          Reload job
        </button>
      </div>
    {/if}

    <section class="panel progress-panel" aria-labelledby="progress-title">
      <div class="panel-header">
        <div>
          <p class="panel-kicker">Diagnosis</p>
          <h2 id="progress-title" class="panel-title">Progress and attempts</h2>
        </div>
        <StatusBadge
          label={stateMeta!.label}
          tone={stateMeta!.tone}
          {stale}
        />
      </div>
      <div class="progress-hero">
        <span class="progress-figure mono">{formatProgress(job.progress)}</span>
        <div class="progress-hero-track">
          <ProgressBar value={job.progress} label={`Job ${job.id} progress`} />
        </div>
      </div>
      <dl class="summary-stats">
        <div>
          <dt>Attempts</dt>
          <dd class="mono">{formatCount(job.attempts)}</dd>
        </div>
        <div>
          <dt>Worker</dt>
          <dd>
            {#if workerId}
              <Link href={workerDetailHref(workerId)} variant="inline" extraClass="mono">
                {workerId}
              </Link>
            {:else}
              <span class="unavailable-text">Not assigned</span>
            {/if}
          </dd>
        </div>
        <div>
          <dt>Last updated</dt>
          <dd><Timestamp value={job.updated_at} mode="both" /></dd>
        </div>
      </dl>
    </section>

    <div class="detail-grid">
      <section class="panel detail-panel" aria-labelledby="job-fields-title">
        <div class="panel-header">
          <div>
            <p class="panel-kicker">Record</p>
            <h2 id="job-fields-title" class="panel-title">Job fields</h2>
          </div>
        </div>
        <dl class="detail-list">
          <div class="detail-row">
            <dt>Job ID</dt>
            <dd class="mono wrap-anywhere">{job.id}</dd>
          </div>
          <div class="detail-row">
            <dt>Type</dt>
            <dd class="mono">{primaryText(job.type) ?? 'Unavailable'}</dd>
          </div>
          <div class="detail-row">
            <dt>State</dt>
            <dd>{stateMeta!.label}</dd>
          </div>
          <div class="detail-row">
            <dt>Worker ID</dt>
            <dd>
              {#if workerId}
                <Link href={workerDetailHref(workerId)} variant="inline" extraClass="mono">
                  {workerId}
                </Link>
              {:else}
                <span class="unavailable-text">Not assigned</span>
              {/if}
            </dd>
          </div>
          <div class="detail-row">
            <dt>Document ID</dt>
            <dd class="mono wrap-anywhere">
              {documentId ?? 'Not linked'}
            </dd>
          </div>
          <div class="detail-row">
            <dt>Attempts</dt>
            <dd class="mono">{formatCount(job.attempts)}</dd>
          </div>
        </dl>
      </section>

      <section class="panel detail-panel" aria-labelledby="timestamps-title">
        <div class="panel-header">
          <div>
            <p class="panel-kicker">Timeline</p>
            <h2 id="timestamps-title" class="panel-title">Timestamps</h2>
          </div>
        </div>
        <dl class="detail-list">
          <div class="detail-row">
            <dt>Created</dt>
            <dd><Timestamp value={job.created_at} mode="both" /></dd>
          </div>
          <div class="detail-row">
            <dt>Started</dt>
            <dd><Timestamp value={job.started_at} mode="both" /></dd>
          </div>
          <div class="detail-row">
            <dt>Updated</dt>
            <dd><Timestamp value={job.updated_at} mode="both" /></dd>
          </div>
          <div class="detail-row">
            <dt>Finished</dt>
            <dd><Timestamp value={job.finished_at} mode="both" /></dd>
          </div>
        </dl>
        <p class="panel-footnote">
          Timestamps are displayed in your local timezone. Missing marks appear as unavailable.
        </p>
      </section>

      <section class="panel detail-panel detail-wide" aria-labelledby="last-error-title">
        <div class="panel-header">
          <div>
            <p class="panel-kicker">Sanitized</p>
            <h2 id="last-error-title" class="panel-title">Last error</h2>
          </div>
        </div>
        {#if lastError}
          <p class="error-message">{lastError}</p>
        {:else}
          <p class="no-error">No error reported for this job.</p>
        {/if}
        <p class="panel-footnote">
          Only the coordinator's sanitized, length-limited error message is shown. Job inputs, results,
          per-attempt history, and document contents are not exposed by this read-only dashboard.
        </p>
      </section>
    </div>
  {/if}
</div>

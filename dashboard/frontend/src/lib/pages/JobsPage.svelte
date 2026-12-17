<script lang="ts">
  import {
    DEFAULT_JOBS_LIMIT,
    connection,
    jobs,
    parseJobsQuery,
    reloadCurrentView,
    retryNow,
  } from '../monitor';
  import type { JobsQuery } from '../monitor';
  import {
    buildUrl,
    jobDetailHref,
    location,
    navigate,
    workerDetailHref,
  } from '../router';
  import { JOB_STATES, jobStateMeta } from '../labels';
  import { formatCount, formatProgress, primaryText } from '../format';
  import Link from '../components/Link.svelte';
  import LoadingPanel from '../components/LoadingPanel.svelte';
  import ErrorPanel from '../components/ErrorPanel.svelte';
  import EmptyState from '../components/EmptyState.svelte';
  import StatusBadge from '../components/StatusBadge.svelte';
  import StaleTag from '../components/StaleTag.svelte';
  import Timestamp from '../components/Timestamp.svelte';
  import ProgressBar from '../components/ProgressBar.svelte';
  import Icon from '../components/Icon.svelte';

  let lastHref = '';
  let qInput = '';
  let stateInput = '';
  let typeInput = '';

  $: query = $location.query;
  $: params = parseJobsQuery(query);
  $: stale = $connection.phase !== 'live';
  $: currentKey = JSON.stringify([
    params.q,
    params.state,
    params.type,
    params.cursor,
    params.limit,
  ]);
  $: matching = $jobs.queryKey === currentKey;
  $: items = matching ? $jobs.items : null;
  $: error = matching ? $jobs.error : null;
  $: errorStatus = matching ? $jobs.errorStatus : null;
  $: loading = $jobs.loading || !matching;
  $: pageNotice = matching ? $jobs.pageNotice : null;
  $: hasFilters = Boolean(params.q || params.state || params.type);
  $: hasPagination = Boolean(params.cursor);
  $: backHref = query.toString() ? `/jobs?${query.toString()}` : '/jobs';
  $: firstPageHref = buildUrl('/jobs', {
    q: params.q || undefined,
    state: params.state || undefined,
    type: params.type || undefined,
    limit: query.has('limit') ? params.limit : undefined,
  });
  $: nextPageHref = $jobs.nextCursor
    ? buildUrl('/jobs', {
        q: params.q || undefined,
        state: params.state || undefined,
        type: params.type || undefined,
        cursor: $jobs.nextCursor,
        limit:
          params.limit !== DEFAULT_JOBS_LIMIT || query.has('limit')
            ? params.limit
            : undefined,
      })
    : null;
  $: stateOptions =
    params.state && !(JOB_STATES as readonly string[]).includes(params.state)
      ? [...JOB_STATES, params.state]
      : [...JOB_STATES];
  $: typeOptions = Array.from(
    new Set(
      [
        'simulation',
        'ocr',
        'object_detection',
        'matmul',
        params.type,
        ...(items?.map((job) => primaryText(job.type)).filter(Boolean) ?? []),
      ].filter((value): value is string => Boolean(value)),
    ),
  ).sort((a, b) => a.localeCompare(b));

  $: syncFormFromLocation($location.href, params);

  function syncFormFromLocation(href: string, current: JobsQuery): void {
    if (href === lastHref) return;
    lastHref = href;
    qInput = current.q;
    stateInput = current.state;
    typeInput = current.type;
  }

  function applyFilters(event: SubmitEvent): void {
    event.preventDefault();
    const next = buildUrl('/jobs', {
      q: qInput.trim() || undefined,
      state: stateInput || undefined,
      type: typeInput.trim() || undefined,
      limit: query.has('limit') ? params.limit : undefined,
    });
    if (next === $location.href) {
      reloadCurrentView();
    } else {
      navigate(next);
    }
  }

  function clearFilters(): void {
    const next = buildUrl('/jobs', {
      limit: query.has('limit') ? params.limit : undefined,
    });
    if (next === $location.href) {
      reloadCurrentView();
    } else {
      navigate(next);
    }
  }

  function goToFirstPage(): void {
    if (firstPageHref === $location.href) {
      reloadCurrentView();
    } else {
      navigate(firstPageHref);
    }
  }

  function reloadFirstPage(): void {
    goToFirstPage();
  }

  function jobCountLabel(count: number): string {
    return `${formatCount(count)} ${count === 1 ? 'job' : 'jobs'}`;
  }
</script>

<div class="page">
  <div class="page-heading">
    <div>
      <h1>Jobs</h1>
      <p class="page-lede">
        Search and filter jobs by identifier, state, and type using cursor pagination.
      </p>
    </div>
    <div class="heading-meta">
      <StaleTag />
      {#if items}
        <span class="as-of">
          {jobCountLabel(items.length)} on this page · loaded
          <Timestamp value={$jobs.loadedAt} mode="relative" />
        </span>
      {/if}
    </div>
  </div>

  <form class="panel filter-panel" aria-label="Filter jobs" onsubmit={applyFilters}>
    <div class="filter-heading">
      <h2 class="panel-title">Find jobs</h2>
      {#if hasFilters}
        <span class="filter-summary">
          Filters are stored in the URL and kept while opening a job detail.
        </span>
      {/if}
    </div>
    <div class="filter-fields">
      <div class="field field-search">
        <label for="jobs-q">Job ID</label>
        <input
          id="jobs-q"
          name="q"
          type="search"
          bind:value={qInput}
          placeholder="Search by job identifier"
          autocomplete="off"
          spellcheck="false"
          aria-describedby="jobs-q-hint"
        />
        <span id="jobs-q-hint" class="field-hint">Matches job identifiers.</span>
      </div>

      <div class="field">
        <label for="jobs-state">State</label>
        <select id="jobs-state" name="state" bind:value={stateInput}>
          <option value="">All states</option>
          {#each stateOptions as stateOption (stateOption)}
            <option value={stateOption}>{jobStateMeta(stateOption).label}</option>
          {/each}
        </select>
      </div>

      <div class="field">
        <label for="jobs-type">Type</label>
        <input
          id="jobs-type"
          name="type"
          type="text"
          list="job-type-options"
          bind:value={typeInput}
          placeholder="e.g. simulation"
          autocomplete="off"
          spellcheck="false"
          aria-describedby="jobs-type-hint"
        />
        <datalist id="job-type-options">
          {#each typeOptions as typeOption (typeOption)}
            <option value={typeOption}></option>
          {/each}
        </datalist>
        <span id="jobs-type-hint" class="field-hint">Enter any configured job type.</span>
      </div>

      <div class="filter-actions">
        <button type="submit" class="button button-primary">Apply filters</button>
        {#if hasFilters}
          <button type="button" class="button button-ghost" onclick={clearFilters}>
            Clear filters
          </button>
        {/if}
      </div>
    </div>
  </form>

  {#if error && !items}
    {#if errorStatus === 400 && hasPagination}
      <div class="error-panel" role="alert">
        <span class="error-mark" aria-hidden="true"><Icon name="alert" /></span>
        <div class="error-copy">
          <h2 class="panel-title">This cursor page is no longer valid</h2>
          <p>{error}</p>
        </div>
        <button type="button" class="button button-secondary" onclick={goToFirstPage}>
          Return to first page
        </button>
      </div>
    {:else}
      <ErrorPanel
        title="Unable to load jobs"
        message={error}
        onRetry={errorStatus === 400 ? null : reloadCurrentView}
      />
    {/if}
  {:else if !items}
    {#if $connection.phase === 'stale' && !$connection.syncing}
      <ErrorPanel
        title="No job snapshot available"
        message="The dashboard could not load the job list. It will retry automatically."
        onRetry={retryNow}
      />
    {:else}
      <LoadingPanel label="Loading jobs" />
    {/if}
  {:else}
    {#if error}
      <div class="inline-error" role="alert">
        <span>{error}</span>
        <button type="button" class="button button-secondary" onclick={reloadCurrentView}>
          Reload jobs
        </button>
      </div>
    {/if}

    {#if pageNotice}
      <div class="page-notice" role="status" aria-live="polite">
        <span class="notice-mark" aria-hidden="true"><Icon name="refresh" /></span>
        <p>{pageNotice}</p>
        <button type="button" class="button button-secondary" onclick={reloadFirstPage}>
          Reload first page
        </button>
      </div>
    {/if}

    {#if items.length === 0}
      <EmptyState
        title={hasFilters ? 'No jobs match these filters' : 'No jobs recorded'}
        message={hasFilters
          ? 'Adjust or clear the active filters. Pagination filters stay in the URL when you open a detail.'
          : 'Jobs appear here once they are created in the coordinator history. The list updates through the event stream.'}
      />
    {:else}
      <section class="panel table-panel" aria-labelledby="jobs-table-title" aria-busy={loading}>
        <div class="table-panel-header">
          <h2 id="jobs-table-title" class="list-heading">Cursor page</h2>
          {#if loading}
            <span class="loading-inline">Updating rows…</span>
          {/if}
        </div>

        <div class="table-scroll">
          <table class="data-table">
            <caption class="visually-hidden">
              Jobs matching the current filters. Times are shown in your local timezone.
            </caption>
            <thead>
              <tr>
                <th scope="col">Job ID</th>
                <th scope="col">Type</th>
                <th scope="col">State</th>
                <th scope="col">Progress</th>
                <th scope="col">Attempts</th>
                <th scope="col">Worker</th>
                <th scope="col">Updated</th>
              </tr>
            </thead>
            <tbody>
              {#each items as job (job.id)}
                {@const meta = jobStateMeta(job.state)}
                <tr>
                  <th scope="row" class="job-id-cell">
                    <Link
                      href={jobDetailHref(job.id, query)}
                      variant="inline"
                      extraClass="job-link mono"
                    >
                      {job.id}
                    </Link>
                  </th>
                  <td>
                    <span>{primaryText(job.type) ?? 'Unavailable'}</span>
                  </td>
                  <td>
                    <StatusBadge label={meta.label} tone={meta.tone} {stale} />
                  </td>
                  <td>
                    <div class="progress-cell">
                      <ProgressBar
                        value={job.progress}
                        label={`Job ${job.id} progress`}
                      />
                      <span class="progress-value">{formatProgress(job.progress)}</span>
                    </div>
                  </td>
                  <td>{formatCount(job.attempts)}</td>
                  <td>
                    {#if primaryText(job.worker_id)}
                      <Link
                        href={workerDetailHref(job.worker_id!)}
                        variant="inline"
                        extraClass="mono"
                      >
                        {job.worker_id}
                      </Link>
                    {:else}
                      <span class="unavailable-text">Not assigned</span>
                    {/if}
                  </td>
                  <td class="time-cell">
                    <Timestamp value={job.updated_at} mode="compact" />
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>

        <div class="list-footer">
          <p class="pagination-info">
            {jobCountLabel(items.length)} on this page.
            {#if hasPagination}
              Cursor pagination keeps row order stable between requests.
            {:else}
              Use next page to continue with the same filters.
            {/if}
          </p>
          <div class="pagination-actions">
            {#if hasPagination}
              <Link href={firstPageHref} variant="inline" extraClass="button button-secondary">
                First page
              </Link>
            {/if}
            {#if $jobs.nextCursor && nextPageHref}
              {#if loading}
                <span class="button button-secondary is-disabled" aria-disabled="true">
                  Next page <Icon name="arrow-right" size={14} />
                </span>
              {:else}
                <Link href={nextPageHref} variant="inline" extraClass="button button-primary">
                  Next page <Icon name="arrow-right" size={14} />
                </Link>
              {/if}
            {:else}
              <span class="pagination-end">No more results</span>
            {/if}
          </div>
        </div>
      </section>
    {/if}
  {/if}
</div>

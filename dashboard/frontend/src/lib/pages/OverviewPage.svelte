<script lang="ts">
  import { buildUrl } from '../router';
  import {
    connection,
    health,
    overview,
    reloadCurrentView,
    retryNow,
  } from '../monitor';
  import {
    DEPENDENCY_LABELS,
    coordinatorMeta,
    dependencyIssue,
    dependencyStatusMeta,
    type Tone,
  } from '../labels';
  import { formatCount } from '../format';
  import type { DependenciesHealth, OverviewSnapshot } from '../types';
  import Link from '../components/Link.svelte';
  import LoadingPanel from '../components/LoadingPanel.svelte';
  import ErrorPanel from '../components/ErrorPanel.svelte';
  import StatusBadge from '../components/StatusBadge.svelte';
  import StaleTag from '../components/StaleTag.svelte';
  import Timestamp from '../components/Timestamp.svelte';

  interface Issue {
    id: string;
    tone: 'danger' | 'warn';
    title: string;
    detail: string;
    href?: string;
    linkLabel?: string;
  }

  interface SignalCell {
    key: string;
    label: string;
    count: number;
    tone: Tone;
    href: string;
  }

  $: data = $overview.data as OverviewSnapshot | null;
  $: healthData = $health.data;
  $: stale = $connection.phase !== 'live';
  $: coordinator = healthData?.coordinator ?? data?.coordinator ?? null;

  $: coordinatorInfo = coordinatorMeta(coordinator);
  $: version = coordinator?.version ?? null;

  $: workerCells = data
    ? ([
        { key: 'idle', label: 'Idle', count: data.workers.idle, tone: 'ok', href: '/workers' },
        { key: 'busy', label: 'Busy', count: data.workers.busy, tone: 'info', href: '/workers' },
        { key: 'paused', label: 'Paused', count: data.workers.paused, tone: 'warn', href: '/workers' },
        { key: 'offline', label: 'Offline', count: data.workers.offline, tone: 'danger', href: '/workers' },
        { key: 'stale', label: 'Stale', count: data.workers.stale, tone: 'violet', href: '/workers' },
      ] satisfies SignalCell[])
    : [];

  $: jobCells = data
    ? ([
        { key: 'pending', label: 'Pending', count: data.jobs.pending, tone: 'muted', href: buildUrl('/jobs', { state: 'pending' }) },
        { key: 'assigned', label: 'Assigned', count: data.jobs.assigned, tone: 'violet', href: buildUrl('/jobs', { state: 'assigned' }) },
        { key: 'running', label: 'Running', count: data.jobs.running, tone: 'info', href: buildUrl('/jobs', { state: 'running' }) },
        { key: 'completed', label: 'Completed', count: data.jobs.completed, tone: 'ok', href: buildUrl('/jobs', { state: 'completed' }) },
        { key: 'failed', label: 'Failed', count: data.jobs.failed, tone: 'danger', href: buildUrl('/jobs', { state: 'failed' }) },
        { key: 'canceled', label: 'Canceled', count: data.jobs.canceled, tone: 'muted', href: buildUrl('/jobs', { state: 'canceled' }) },
      ] satisfies SignalCell[])
    : [];

  function dependencyEntries(deps: DependenciesHealth | null | undefined) {
    if (!deps) return [];
    return [
      { key: 'nats', name: DEPENDENCY_LABELS.nats, dep: deps.nats },
      { key: 'sqlite', name: DEPENDENCY_LABELS.sqlite, dep: deps.sqlite },
      {
        key: 'object_storage',
        name: DEPENDENCY_LABELS.object_storage,
        dep: deps.object_storage,
      },
    ];
  }

  $: dependencies = dependencyEntries(healthData?.dependencies ?? data?.dependencies);
  $: issues = buildIssues(
    data,
    healthData?.coordinator ?? data?.coordinator ?? null,
    healthData?.dependencies ?? data?.dependencies ?? null,
  );

  function plural(count: number, singular: string, pluralWord = `${singular}s`): string {
    return count === 1 ? singular : pluralWord;
  }

  function buildIssues(
    snapshot: OverviewSnapshot | null,
    coordinator: OverviewSnapshot['coordinator'] | null,
    dependencies: DependenciesHealth | null,
  ): Issue[] {
    if (!snapshot) return [];
    const list: Issue[] = [];

    const coordinatorState = coordinatorMeta(coordinator);
    if (coordinatorState.key !== 'available') {
      list.push({
        id: 'coordinator',
        tone: 'danger',
        title: 'Coordinator is not responding',
        detail: 'The latest health snapshot does not report the coordinator as available.',
      });
    }

    if (dependencies) {
      for (const entry of [
        { key: 'nats', name: DEPENDENCY_LABELS.nats, dep: dependencies.nats },
        { key: 'sqlite', name: DEPENDENCY_LABELS.sqlite, dep: dependencies.sqlite },
        {
          key: 'object_storage',
          name: DEPENDENCY_LABELS.object_storage,
          dep: dependencies.object_storage,
        },
      ]) {
        const detail = dependencyIssue(entry.dep);
        if (detail) {
          const meta = dependencyStatusMeta(entry.dep.status);
          list.push({
            id: `dependency-${entry.key}`,
            tone: meta.key === 'degraded' ? 'warn' : 'danger',
            title: `${entry.name} — ${meta.label}`,
            detail,
          });
        }
      }
    }

    if (snapshot.workers.offline > 0) {
      list.push({
        id: 'workers-offline',
        tone: 'danger',
        title: `${formatCount(snapshot.workers.offline)} ${plural(snapshot.workers.offline, 'worker')} offline`,
        detail: 'Effective state is offline for these workers in the current snapshot.',
        href: '/workers',
        linkLabel: 'Review workers',
      });
    }

    if (snapshot.workers.stale > 0) {
      list.push({
        id: 'workers-stale',
        tone: 'warn',
        title: `${formatCount(snapshot.workers.stale)} stale ${plural(snapshot.workers.stale, 'worker')}`,
        detail: 'Worker telemetry is stale or unavailable until the worker reports again.',
        href: '/workers',
        linkLabel: 'Review workers',
      });
    }

    if (snapshot.jobs.failed > 0) {
      list.push({
        id: 'jobs-failed',
        tone: 'danger',
        title: `${formatCount(snapshot.jobs.failed)} failed ${plural(snapshot.jobs.failed, 'job')}`,
        detail: 'Failed jobs remain recorded in the job history.',
        href: buildUrl('/jobs', { state: 'failed' }),
        linkLabel: 'Review failed jobs',
      });
    }

    return list;
  }
</script>

<div class="page">
  <div class="page-heading">
    <div>
      <p class="eyebrow">System overview</p>
      <h1>Operations overview</h1>
      <p class="page-lede">
        Coordinator, dependencies, workers, and jobs from the latest snapshot.
      </p>
    </div>
    <div class="heading-meta">
      <StaleTag />
      {#if data}
        <span class="as-of">
          Snapshot checked
          <Timestamp value={data.checked_at} mode="both" />
        </span>
      {/if}
    </div>
  </div>

  {#if $overview.error && !data}
    <ErrorPanel
      title="Unable to load overview"
      message={$overview.error}
      onRetry={reloadCurrentView}
    />
  {:else if !data}
    {#if $connection.phase === 'stale' && !$connection.syncing}
      <ErrorPanel
        title="No operational snapshot available"
        message="The dashboard could not load the system summary. It will retry automatically."
        onRetry={retryNow}
      />
    {:else}
      <LoadingPanel label="Loading operational overview" />
    {/if}
  {:else}
    <section class="panel pulse-panel" aria-labelledby="pulse-title">
      <div class="pulse-lead">
        <div class="pulse-kicker">
          <span class="pulse-bars" aria-hidden="true">
            <span></span><span></span><span></span><span></span>
          </span>
          <span>Coordinator pulse</span>
        </div>
        <h2 id="pulse-title" class="pulse-heading">
          <StatusBadge
            label={coordinatorInfo.label}
            tone={coordinatorInfo.tone}
            {stale}
          />
        </h2>
        <dl class="pulse-facts">
          <div>
            <dt>Version</dt>
            <dd class="mono">{version ?? 'Unavailable'}</dd>
          </div>
          <div>
            <dt>Checked</dt>
            <dd><Timestamp value={healthData?.checked_at ?? data.checked_at} mode="compact" /></dd>
          </div>
        </dl>
      </div>

      <div class="signal-groups">
        <div class="signal-group">
          <div class="signal-group-head">
            <h3>Workers</h3>
            <Link href="/workers" variant="inline">View workers</Link>
          </div>
          <ul class="signal-cells worker-cells">
            {#each workerCells as cell (cell.key)}
              <li>
                <Link
                  href={cell.href}
                  variant="plain"
                  extraClass="signal-cell tone-{cell.tone}"
                  ariaLabel={`${cell.label} workers: ${formatCount(cell.count)}`}
                >
                  <span class="signal-cell-label">{cell.label}</span>
                  <span class="signal-cell-count mono">{formatCount(cell.count)}</span>
                </Link>
              </li>
            {/each}
          </ul>
        </div>

        <div class="signal-group">
          <div class="signal-group-head">
            <h3>Jobs</h3>
            <Link href="/jobs" variant="inline">View jobs</Link>
          </div>
          <ul class="signal-cells job-cells">
            {#each jobCells as cell (cell.key)}
              <li>
                <Link
                  href={cell.href}
                  variant="plain"
                  extraClass="signal-cell tone-{cell.tone}"
                  ariaLabel={`${cell.label} jobs: ${formatCount(cell.count)}`}
                >
                  <span class="signal-cell-label">{cell.label}</span>
                  <span class="signal-cell-count mono">{formatCount(cell.count)}</span>
                </Link>
              </li>
            {/each}
          </ul>
        </div>
      </div>
    </section>

    <div class="overview-grid">
      <section class="panel issues-panel" aria-labelledby="issues-title">
        <div class="panel-header">
          <div>
            <p class="panel-kicker">Attention</p>
            <h2 id="issues-title" class="panel-title">Active issues</h2>
          </div>
          <span class="panel-count mono">{issues.length}</span>
        </div>

        {#if issues.length === 0}
          <div class="all-clear">
            <span class="all-clear-mark" aria-hidden="true">✓</span>
            <div>
              <p class="all-clear-title">No active issues detected</p>
              <p class="muted">
                Coordinator, dependencies, workers, and jobs report no active problems in this snapshot.
              </p>
            </div>
          </div>
        {:else}
          <ul class="issues-list">
            {#each issues as issue (issue.id)}
              <li class="issue-row issue-{issue.tone}">
                <span class="issue-mark" aria-hidden="true">!</span>
                <div class="issue-copy">
                  <p class="issue-title">{issue.title}</p>
                  <p class="issue-detail">{issue.detail}</p>
                </div>
                {#if issue.href && issue.linkLabel}
                  <Link href={issue.href} variant="inline" extraClass="issue-link">
                    {issue.linkLabel}
                  </Link>
                {/if}
              </li>
            {/each}
          </ul>
        {/if}
      </section>

      <section class="panel health-panel" aria-labelledby="health-title">
        <div class="panel-header">
          <div>
            <p class="panel-kicker">Checks</p>
            <h2 id="health-title" class="panel-title">Health</h2>
          </div>
          <StaleTag />
        </div>

        <div class="health-coordinator">
          <div>
            <p class="health-label">Coordinator</p>
            <p class="muted health-note">
              Reachability is checked separately from dependency health.
            </p>
          </div>
          <div class="health-coordinator-status">
            <StatusBadge
              label={coordinatorInfo.label}
              tone={coordinatorInfo.tone}
              {stale}
            />
            <Timestamp value={healthData?.checked_at ?? data.checked_at} mode="compact" />
          </div>
        </div>

        <ul class="dependency-list">
          {#each dependencies as entry (entry.key)}
            {@const meta = dependencyStatusMeta(entry.dep.status)}
            <li class="dependency-card">
              <div class="dependency-head">
                <h3>{entry.name}</h3>
                <StatusBadge label={meta.label} tone={meta.tone} {stale} />
              </div>
              <p class="dependency-time">
                Checked <Timestamp value={entry.dep.checked_at ?? healthData?.checked_at} mode="compact" />
              </p>
              {#if entry.dep.error}
                <p class="dependency-error">{entry.dep.error}</p>
              {:else}
                <p class="dependency-ok">No error reported</p>
              {/if}
            </li>
          {/each}
        </ul>
      </section>
    </div>
  {/if}
</div>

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
  import Icon from '../components/Icon.svelte';

  interface Issue {
    id: string;
    tone: 'danger' | 'warn';
    title: string;
    detail?: string;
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

  interface BreakdownGroup {
    key: string;
    title: string;
    href: string;
    linkLabel: string;
    cells: SignalCell[];
    total: number;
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

  $: totalWorkers = workerCells.reduce((sum, cell) => sum + cell.count, 0);
  $: totalJobs = jobCells.reduce((sum, cell) => sum + cell.count, 0);

  $: workerFacts =
    workerCells
      .filter((cell) => cell.count > 0)
      .map((cell) => `${formatCount(cell.count)} ${cell.label.toLowerCase()}`)
      .join(' · ') || 'No workers registered';

  $: jobFacts =
    jobCells
      .filter((cell) => cell.count > 0)
      .map((cell) => `${formatCount(cell.count)} ${cell.label.toLowerCase()}`)
      .join(' · ') || 'No jobs recorded';

  $: breakdownGroups = data
    ? ([
        {
          key: 'workers',
          title: 'Worker states',
          href: '/workers',
          linkLabel: 'All workers',
          cells: workerCells,
          total: totalWorkers,
        },
        {
          key: 'jobs',
          title: 'Job states',
          href: '/jobs',
          linkLabel: 'All jobs',
          cells: jobCells,
          total: totalJobs,
        },
      ] satisfies BreakdownGroup[])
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
  $: healthyDependencies = dependencies.filter(
    (entry) => dependencyStatusMeta(entry.dep.status).key === 'ok',
  ).length;
  $: unhealthyDependencies = dependencies.filter(
    (entry) => dependencyStatusMeta(entry.dep.status).key !== 'ok',
  );
  let dependencyTone: Tone;
  $: dependencyTone = unhealthyDependencies.some(
    (entry) => dependencyStatusMeta(entry.dep.status).tone === 'danger',
  )
    ? 'danger'
    : unhealthyDependencies.length > 0
      ? 'warn'
      : 'ok';
  $: dependencyBase = unhealthyDependencies.length > 0
    ? `${formatCount(unhealthyDependencies.length)} not healthy`
    : 'All healthy';

  $: issues = buildIssues(
    data,
    healthData?.coordinator ?? data?.coordinator ?? null,
    healthData?.dependencies ?? data?.dependencies ?? null,
  );
  $: overallTone = issues.some((issue) => issue.tone === 'danger')
    ? 'danger'
    : issues.length > 0
      ? 'warn'
      : totalWorkers === 0
        ? 'neutral'
        : 'ok';
  $: overallLabel =
    issues.length > 0
      ? `${formatCount(issues.length)} active ${plural(issues.length, 'issue')}`
      : totalWorkers === 0
        ? 'No workers registered'
        : 'All systems operational';
  let overallIcon: 'check-circle' | 'alert' | 'diamond-alert' | 'ring';
  $: overallIcon =
    overallTone === 'ok'
      ? 'check-circle'
      : overallTone === 'neutral'
        ? 'ring'
        : overallTone === 'danger'
          ? 'diamond-alert'
          : 'alert';

  function plural(count: number, singular: string, pluralWord = `${singular}s`): string {
    return count === 1 ? singular : pluralWord;
  }

  function share(count: number, total: number): number {
    if (total <= 0 || count <= 0) return 0;
    return Math.min(100, (count / total) * 100);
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
        title: 'Coordinator unavailable',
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
            detail: entry.dep.error,
          });
        }
      }
    }

    if (snapshot.workers.offline > 0) {
      list.push({
        id: 'workers-offline',
        tone: 'danger',
        title: `${formatCount(snapshot.workers.offline)} ${plural(snapshot.workers.offline, 'worker')} offline`,
        href: '/workers',
        linkLabel: 'Review workers',
      });
    }

    if (snapshot.workers.stale > 0) {
      list.push({
        id: 'workers-stale',
        tone: 'warn',
        title: `${formatCount(snapshot.workers.stale)} stale ${plural(snapshot.workers.stale, 'worker')}`,
        href: '/workers',
        linkLabel: 'Review workers',
      });
    }

    if (snapshot.jobs.failed > 0) {
      list.push({
        id: 'jobs-failed',
        tone: 'danger',
        title: `${formatCount(snapshot.jobs.failed)} failed ${plural(snapshot.jobs.failed, 'job')}`,
        href: buildUrl('/jobs', { state: 'failed' }),
        linkLabel: 'Review failed jobs',
      });
    }

    return list;
  }
</script>

<div class="page">
  <div class="page-heading">
    <h1>Overview</h1>
    <div class="page-meta">
      <StaleTag />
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
    <section class="status-banner status-{overallTone}" aria-live="polite">
      <span class="status-banner-icon" aria-hidden="true">
        <Icon name={overallIcon} size={18} strokeWidth={1.5} />
      </span>
      <span class="status-banner-title">{overallLabel}</span>
      <span class="status-banner-time">
        Snapshot checked
        <Timestamp value={data.checked_at} mode="compact" />
      </span>
    </section>

    <section class="kpi-grid" aria-label="System summary">
      <article class="card kpi-card">
        <div class="kpi-head">
          <span class="kpi-label">Coordinator</span>
          <span class="kpi-icon" aria-hidden="true">
            <Icon name="coordinator" />
          </span>
        </div>
        <div class="kpi-value kpi-value-status">
          <StatusBadge
            label={coordinatorInfo.label}
            tone={coordinatorInfo.tone}
            {stale}
          />
        </div>
        <p class="kpi-base">{version ?? 'Version unavailable'}</p>
      </article>

      <article class="card kpi-card">
        <div class="kpi-head">
          <span class="kpi-label">Dependencies</span>
          <span class="kpi-icon" aria-hidden="true">
            <Icon name="dependencies" />
          </span>
        </div>
        <div class="kpi-value">
          {healthyDependencies}<span class="kpi-unit">/{dependencies.length}</span>
        </div>
        <p class="kpi-base tone-{dependencyTone}">{dependencyBase}</p>
      </article>

      <article class="card kpi-card">
        <div class="kpi-head">
          <span class="kpi-label">Workers</span>
          <span class="kpi-icon" aria-hidden="true">
            <Icon name="workers" />
          </span>
        </div>
        <div class="kpi-value">{formatCount(totalWorkers)}</div>
        <p class="kpi-base">{workerFacts}</p>
      </article>

      <article class="card kpi-card">
        <div class="kpi-head">
          <span class="kpi-label">Jobs</span>
          <span class="kpi-icon" aria-hidden="true">
            <Icon name="jobs" />
          </span>
        </div>
        <div class="kpi-value">{formatCount(totalJobs)}</div>
        <p class="kpi-base">{jobFacts}</p>
      </article>
    </section>

    <div class="board-grid">
      <section class="card board-card" aria-labelledby="issues-title">
        <div class="card-heading">
          <h2 id="issues-title" class="card-title">Active issues</h2>
          {#if issues.length > 0}
            <span class="count-badge">{issues.length}</span>
          {/if}
        </div>

        {#if issues.length === 0}
          <div class="clear-row">
            <span class="tone-ok" aria-hidden="true">
              <Icon name="check-circle" size={16} strokeWidth={1.4} />
            </span>
            <span>No active issues</span>
          </div>
        {:else}
          <ul class="issue-list">
            {#each issues as issue (issue.id)}
              <li class="issue-row tone-{issue.tone}">
                <span class="issue-icon" aria-hidden="true">
                  <Icon
                    name={issue.tone === 'danger' ? 'diamond-alert' : 'alert'}
                    size={16}
                    strokeWidth={1.4}
                  />
                </span>
                <div class="issue-copy">
                  <p class="issue-title">{issue.title}</p>
                  {#if issue.detail}
                    <p class="issue-detail">{issue.detail}</p>
                  {/if}
                </div>
                {#if issue.href && issue.linkLabel}
                  <Link href={issue.href} variant="inline" extraClass="action-link">
                    {issue.linkLabel}
                  </Link>
                {/if}
              </li>
            {/each}
          </ul>
        {/if}
      </section>

      <section class="card board-card" aria-labelledby="health-title">
        <div class="card-heading">
          <h2 id="health-title" class="card-title">Dependencies</h2>
          <span class="card-sub">{healthyDependencies}/{dependencies.length} healthy</span>
        </div>

        <ul class="service-list">
          {#each dependencies as entry (entry.key)}
            {@const meta = dependencyStatusMeta(entry.dep.status)}
            <li class="service-row tone-{meta.tone}">
              <div class="service-main">
                <span class="service-name">{entry.name}</span>
                <StatusBadge label={meta.label} tone={meta.tone} {stale} />
              </div>
              <p class="service-meta">
                Checked
                <Timestamp value={entry.dep.checked_at ?? healthData?.checked_at} mode="compact" />
              </p>
              {#if entry.dep.error}
                <p class="service-error">{entry.dep.error}</p>
              {/if}
            </li>
          {/each}
        </ul>
      </section>
    </div>

    <div class="breakdown-grid">
      {#each breakdownGroups as group (group.key)}
        <section class="card board-card" aria-labelledby="{group.key}-states-title">
          <div class="card-heading">
            <h2 id="{group.key}-states-title" class="card-title">{group.title}</h2>
            <Link href={group.href} variant="inline" extraClass="card-link">
              {group.linkLabel}
              <Icon name="arrow-right" size={13} />
            </Link>
          </div>
          <ul class="state-list">
            {#each group.cells as cell (cell.key)}
              <li>
                <Link href={cell.href} variant="plain" extraClass="state-row tone-{cell.tone}">
                  <span class="state-label">{cell.label}</span>
                  <span class="state-value">{formatCount(cell.count)}</span>
                  <span class="share-track" aria-hidden="true">
                    <span
                      class="share-fill"
                      style={`width: ${share(cell.count, group.total)}%`}
                    ></span>
                  </span>
                </Link>
              </li>
            {/each}
          </ul>
        </section>
      {/each}
    </div>
  {/if}
</div>

<script lang="ts">
  import { dashboardConfig } from '../config';
  import { health, overview } from '../monitor';
  import { location } from '../router';
  import Icon from './Icon.svelte';
  import Link from './Link.svelte';

  $: routeName = $location.route.name;
  $: version =
    $health.data?.coordinator.version ??
    $overview.data?.coordinator.version ??
    null;
  $: workersActive = routeName === 'workers' || routeName === 'worker';
  $: jobsActive = routeName === 'jobs' || routeName === 'job';
</script>

<aside class="sidebar">
  <Link href="/" variant="brand" ariaLabel="Trasgo Operations overview">
    <span class="brand-text">
      <span class="brand-name">Trasgo</span>
      <span class="brand-subtitle">Operations</span>
    </span>
  </Link>

  <nav class="primary-nav" aria-label="Primary">
    <ul class="nav-list">
      <li>
        <Link
          href="/"
          variant="nav"
          current={routeName === 'overview' ? 'page' : undefined}
        >
          <Icon name="overview" />
          <span>Overview</span>
        </Link>
      </li>
      <li>
        <Link
          href="/workers"
          variant="nav"
          current={workersActive ? 'page' : undefined}
        >
          <Icon name="workers" />
          <span>Workers</span>
        </Link>
      </li>
      <li>
        <Link
          href="/jobs"
          variant="nav"
          current={jobsActive ? 'page' : undefined}
        >
          <Icon name="jobs" />
          <span>Jobs</span>
        </Link>
      </li>
    </ul>
  </nav>

  <div class="sidebar-meta">
    <div class="meta-row">
      <span class="meta-key">Environment</span>
      <span class="meta-value" title={dashboardConfig.environment}>
        {dashboardConfig.environment}
      </span>
    </div>
    <div class="meta-row">
      <span class="meta-key">Coordinator</span>
      <span class="meta-value meta-mono" title={version ?? 'Version unavailable'}>
        {version ?? 'Unavailable'}
      </span>
    </div>
    <div class="meta-row">
      <span class="meta-key">Access</span>
      <span class="meta-value">Read-only</span>
    </div>
  </div>
</aside>

<script lang="ts">
  import { dashboardConfig } from '../config';
  import { connection, health, manualRefresh, overview } from '../monitor';
  import { location } from '../router';
  import Icon from './Icon.svelte';
  import Link from './Link.svelte';
  import Timestamp from './Timestamp.svelte';

  let menuOpen = false;
  let lastHref = '';

  $: routeName = $location.route.name;
  $: href = $location.href;
  $: if (href !== lastHref) {
    lastHref = href;
    menuOpen = false;
  }
  $: workersActive = routeName === 'workers' || routeName === 'worker';
  $: jobsActive = routeName === 'jobs' || routeName === 'job';
  $: version =
    $health.data?.coordinator.version ??
    $overview.data?.coordinator.version ??
    null;
  $: phaseLabel =
    $connection.phase === 'live'
      ? 'Live'
      : $connection.syncing
        ? 'Resyncing'
        : $connection.phase === 'connecting'
          ? 'Connecting'
          : 'Offline';

  function toggleMenu(event: MouseEvent): void {
    event.stopPropagation();
    menuOpen = !menuOpen;
  }

  function closeMenu(): void {
    menuOpen = false;
  }

  function onWindowClick(event: MouseEvent): void {
    const target = event.target as Element | null;
    if (target?.closest('.app-header')) return;
    closeMenu();
  }

  function onWindowKeydown(event: KeyboardEvent): void {
    if (event.key === 'Escape') closeMenu();
  }
</script>

<svelte:window onclick={onWindowClick} onkeydown={onWindowKeydown} />

<header class="app-header">
  <div class="header-inner">
    <Link href="/" variant="brand" ariaLabel="Trasgo Operations overview">
      <span class="brand-name">Trasgo</span>
      <span class="brand-subtitle">Operations</span>
    </Link>

    <nav class="app-nav" aria-label="Primary">
      <Link
        href="/"
        variant="nav"
        current={routeName === 'overview' ? 'page' : undefined}
      >
        <Icon name="overview" />
        <span>Overview</span>
      </Link>
      <Link
        href="/workers"
        variant="nav"
        current={workersActive ? 'page' : undefined}
      >
        <Icon name="workers" />
        <span>Workers</span>
      </Link>
      <Link
        href="/jobs"
        variant="nav"
        current={jobsActive ? 'page' : undefined}
      >
        <Icon name="jobs" />
        <span>Jobs</span>
      </Link>
    </nav>

    <div class="header-meta">
      <span class="header-fact" title="Configured environment">
        {dashboardConfig.environment}
      </span>
      <span class="header-fact mono" title="Coordinator version">
        {version ?? 'Unavailable'}
      </span>
    </div>

    <div class="header-actions">
      <div class="status-bar">
        <span
          class="live-state phase-{$connection.phase}"
          class:is-syncing={$connection.syncing}
          title="Event stream status"
        >
          <span class="live-dot" aria-hidden="true"></span>
          {phaseLabel}
        </span>
        <span class="updated-pill" title="Time since the last confirmed snapshot">
          Updated <Timestamp value={$connection.lastSyncedAt} mode="relative" />
        </span>
        <button
          type="button"
          class="refresh-button"
          onclick={manualRefresh}
          disabled={$connection.syncing}
          title={$connection.syncing ? 'Refreshing snapshot' : 'Refresh snapshot now'}
          aria-label={$connection.syncing ? 'Refreshing snapshot' : 'Refresh snapshot now'}
        >
          <svg
            class:spinning={$connection.syncing}
            aria-hidden="true"
            viewBox="0 0 16 16"
            width="15"
            height="15"
            fill="none"
            stroke="currentColor"
            stroke-width="1.4"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <path d="M13 8a5 5 0 1 1-1.5-3.6" />
            <path d="M13 2.5v3.2H9.8" />
          </svg>
        </button>
      </div>

      <button
        type="button"
        class="menu-toggle"
        aria-expanded={menuOpen}
        aria-controls="mobile-menu"
        aria-label={menuOpen ? 'Close navigation' : 'Open navigation'}
        onclick={toggleMenu}
      >
        <Icon name={menuOpen ? 'close' : 'menu'} size={18} />
      </button>
    </div>
  </div>

  {#if menuOpen}
    <nav id="mobile-menu" class="mobile-menu" aria-label="Primary">
      <Link
        href="/"
        variant="menu-tile"
        current={routeName === 'overview' ? 'page' : undefined}
      >
        <Icon name="overview" size={20} />
        <span>Overview</span>
      </Link>
      <Link
        href="/workers"
        variant="menu-tile"
        current={workersActive ? 'page' : undefined}
      >
        <Icon name="workers" size={20} />
        <span>Workers</span>
      </Link>
      <Link
        href="/jobs"
        variant="menu-tile"
        current={jobsActive ? 'page' : undefined}
      >
        <Icon name="jobs" size={20} />
        <span>Jobs</span>
      </Link>
      <div class="mobile-menu-meta">
        <span>{dashboardConfig.environment}</span>
        <span class="mono">{version ?? 'Unavailable'}</span>
        <span>Read-only</span>
      </div>
    </nav>
  {/if}
</header>

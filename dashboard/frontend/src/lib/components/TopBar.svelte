<script lang="ts">
  import { connection, manualRefresh } from '../monitor';
  import { location } from '../router';
  import Timestamp from './Timestamp.svelte';

  $: routeName = $location.route.name;
  $: section =
    routeName === 'overview'
      ? 'Overview'
      : routeName === 'workers' || routeName === 'worker'
        ? 'Workers'
        : routeName === 'jobs' || routeName === 'job'
          ? 'Jobs'
          : 'Not found';
  $: phaseLabel =
    $connection.phase === 'live'
      ? 'Live'
      : $connection.syncing
        ? 'Resyncing'
        : $connection.phase === 'connecting'
          ? 'Connecting'
          : 'Disconnected';
</script>

<header class="topbar">
  <div class="topbar-context">
    <span class="topbar-kicker">Trasgo</span>
    <span class="topbar-separator" aria-hidden="true">/</span>
    <span class="topbar-section">{section}</span>
  </div>

  <div class="topbar-actions">
    <span
      class="connection-pill phase-{$connection.phase}"
      class:is-syncing={$connection.syncing}
    >
      <span class="connection-dot" aria-hidden="true"></span>
      {phaseLabel}
    </span>
    <span class="topbar-sync">
      Snapshot <Timestamp value={$connection.lastSyncedAt} mode="relative" />
    </span>
    <button
      type="button"
      class="button button-secondary refresh-button"
      onclick={manualRefresh}
      disabled={$connection.syncing}
    >
      <svg
        class:spinning={$connection.syncing}
        aria-hidden="true"
        viewBox="0 0 16 16"
        width="14"
        height="14"
        fill="none"
      >
        <path
          d="M13.2 6.2A5.5 5.5 0 1 0 13.5 9"
          stroke="currentColor"
          stroke-width="1.6"
          stroke-linecap="square"
        />
        <path
          d="M10 2.5h3.5V6"
          stroke="currentColor"
          stroke-width="1.6"
          stroke-linecap="square"
        />
      </svg>
      {$connection.syncing ? 'Refreshing…' : 'Refresh now'}
    </button>
  </div>
</header>

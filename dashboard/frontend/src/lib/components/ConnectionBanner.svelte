<script lang="ts">
  import { onDestroy } from 'svelte';
  import { connection, retryNow } from '../monitor';
  import Icon from './Icon.svelte';
  import Timestamp from './Timestamp.svelte';

  let now = Date.now();
  const timer = setInterval(() => {
    now = Date.now();
  }, 500);

  onDestroy(() => clearInterval(timer));

  $: remainingSeconds =
    $connection.reconnectAt !== null
      ? Math.max(0, Math.ceil(($connection.reconnectAt - now) / 1000))
      : null;
  $: hasSnapshot = $connection.lastSyncedAt !== null;
  $: title = $connection.syncing
    ? 'Resynchronizing with the coordinator'
    : hasSnapshot
      ? 'Connection lost — displayed data is stale'
      : 'Coordinator unavailable';
</script>

{#if $connection.phase !== 'live'}
  <div class="connection-banner" class:is-syncing={$connection.syncing}>
    <div class="connection-banner-mark" aria-hidden="true">
      {#if $connection.syncing}
        <span class="sync-spinner"></span>
      {:else}
        <Icon name="alert" />
      {/if}
    </div>
    <div class="connection-banner-copy">
      <div role="status" aria-live="polite" aria-atomic="true">
        <p class="connection-banner-title">{title}</p>
        <p class="connection-banner-message">
          {$connection.message}
          {#if $connection.syncing}
            {' '}A fresh snapshot is loaded and the event stream is reopened before data is considered current.
          {:else if hasSnapshot}
            {' '}Showing the last confirmed snapshot from
            <Timestamp value={$connection.lastSyncedAt} mode="relative" />.
          {:else}
            {' '}No snapshot is available yet.
          {/if}
        </p>
      </div>
      {#if !$connection.syncing}
        <p class="connection-banner-countdown" aria-hidden="true">
          {#if remainingSeconds !== null}
            Retrying in {remainingSeconds}s (attempt {$connection.attempt}).
          {:else}
            Waiting to retry.
          {/if}
        </p>
      {/if}
    </div>
    {#if !$connection.syncing}
      <button type="button" class="button button-banner" onclick={retryNow}>
        Retry now
      </button>
    {/if}
  </div>
{/if}

<script lang="ts">
  import Icon from './Icon.svelte';

  export let title = 'Unable to load data';
  export let message = 'The request could not be completed.';
  export let retryLabel = 'Try again';
  export let onRetry: (() => void) | null = null;
</script>

<div class="error-panel" role="alert">
  <span class="error-mark" aria-hidden="true"><Icon name="alert" /></span>
  <div class="error-copy">
    <h2 class="panel-title">{title}</h2>
    <p>{message}</p>
  </div>
  {#if onRetry}
    <button type="button" class="button button-secondary" onclick={onRetry}>
      {retryLabel}
    </button>
  {/if}
</div>

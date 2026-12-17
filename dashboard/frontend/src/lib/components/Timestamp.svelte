<script lang="ts">
  import { onDestroy } from 'svelte';
  import { formatAbsolute, formatRelative } from '../format';

  export let value: string | null | undefined = null;
  export let mode: 'compact' | 'full' | 'relative' | 'both' = 'compact';

  let now = Date.now();
  let timer: ReturnType<typeof setInterval> | null = null;

  $: iso = typeof value === 'string' && value.length > 0 ? value : undefined;
  $: absolute = formatAbsolute(iso, mode === 'full' || mode === 'both' ? 'full' : 'compact');
  $: relative = formatRelative(iso, now);
  $: needsTicker = mode === 'relative' || mode === 'both';

  function startTicker(enabled: boolean): void {
    if (enabled && timer === null) {
      timer = setInterval(() => {
        now = Date.now();
      }, 1000);
    } else if (!enabled && timer !== null) {
      clearInterval(timer);
      timer = null;
    }
  }

  $: startTicker(needsTicker);

  onDestroy(() => {
    if (timer !== null) clearInterval(timer);
  });
</script>

{#if !absolute || !iso}
  <span class="time-unavailable">Unavailable</span>
{:else if mode === 'relative'}
  <time datetime={iso} title={absolute}>{relative ?? 'Unavailable'}</time>
{:else if mode === 'both'}
  <span class="time-both">
    <time datetime={iso} title={absolute}>{absolute}</time>
    <span class="time-relative">{relative ?? ''}</span>
  </span>
{:else}
  <time datetime={iso} title={absolute}>{absolute}</time>
{/if}

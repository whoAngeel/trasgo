<script lang="ts">
  import type { Tone } from '../labels';

  export let label: string;
  export let tone: Tone = 'muted';
  export let stale = false;
</script>

<span class="status-badge tone-{tone}" class:is-stale={stale}>
  <span class="status-shape" aria-hidden="true"></span>
  <span>{label}</span>
  {#if stale}
    <span class="status-stale-note">stale</span>
  {/if}
</span>

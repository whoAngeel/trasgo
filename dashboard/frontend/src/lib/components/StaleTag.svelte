<script lang="ts">
  import { connection } from '../monitor';
</script>

{#if $connection.phase !== 'live'}
  <span class="stale-tag" title="Displayed data may be outdated while the dashboard reconnects">
    Stale data
  </span>
{/if}

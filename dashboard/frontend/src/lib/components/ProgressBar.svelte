<script lang="ts">
  import { clampProgress } from '../format';

  export let value: unknown;
  export let label: string;

  $: percent = Math.round(clampProgress(value));
</script>

<div
  class="progress-track"
  role="progressbar"
  aria-label={label}
  aria-valuemin="0"
  aria-valuemax="100"
  aria-valuenow={percent}
>
  <span class="progress-fill" style={`width: ${percent}%`}></span>
</div>

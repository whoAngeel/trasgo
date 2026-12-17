<script lang="ts">
  export let label = 'Loading operational data';
</script>

<div class="loading-panel" aria-busy="true">
  <progress class="visually-hidden" aria-label={label}></progress>
  <div class="skeleton-line skeleton-title" aria-hidden="true"></div>
  <div class="skeleton-rows" aria-hidden="true">
    <div class="skeleton-line"></div>
    <div class="skeleton-line"></div>
    <div class="skeleton-line skeleton-short"></div>
  </div>
  <p class="loading-caption" aria-hidden="true">Waiting for snapshot</p>
</div>

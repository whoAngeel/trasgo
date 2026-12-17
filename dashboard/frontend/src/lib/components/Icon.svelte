<script lang="ts">
  export let name:
    | 'alert'
    | 'check'
    | 'refresh'
    | 'arrow-left'
    | 'arrow-right'
    | 'overview'
    | 'workers'
    | 'jobs'
    | 'dependencies'
    | 'coordinator'
    | 'menu'
    | 'close'
    | 'check-circle'
    | 'dot-circle'
    | 'diamond-alert'
    | 'diamond'
    | 'ring';
  export let size = 16;
  export let strokeWidth = 1.2;
</script>

<svg
  class="icon icon-{name}"
  width={size}
  height={size}
  viewBox="0 0 16 16"
  fill="none"
  stroke="currentColor"
  stroke-width={strokeWidth}
  stroke-linecap="round"
  stroke-linejoin="round"
  aria-hidden="true"
>
  {#if name === 'alert'}
    <path d="M8 2.2 14.2 13H1.8L8 2.2Z" />
    <path d="M8 6v3.5" />
    <circle cx="8" cy="11.4" r=".6" fill="currentColor" stroke="none" />
  {:else if name === 'check'}
    <path d="m2.8 8.4 3.2 3.2 7.2-7.2" />
  {:else if name === 'refresh'}
    <path d="M13 8a5 5 0 1 1-1.5-3.6" />
    <path d="M13 2.5v3.2H9.8" />
  {:else if name === 'arrow-left'}
    <path d="M7 3.5 2.5 8 7 12.5" />
    <path d="M2.8 8H13" />
  {:else if name === 'arrow-right'}
    <path d="m9 3.5 4.5 4.5L9 12.5" />
    <path d="M13.2 8H3" />
  {:else if name === 'overview'}
    <rect x="2" y="2" width="5" height="5" rx="1" />
    <rect x="9" y="2" width="5" height="5" rx="1" />
    <rect x="2" y="9" width="5" height="5" rx="1" />
    <rect x="9" y="9" width="5" height="5" rx="1" />
  {:else if name === 'workers'}
    <rect x="2" y="2.5" width="12" height="4.5" rx="1" />
    <rect x="2" y="9" width="12" height="4.5" rx="1" />
    <path d="M4.5 4.75h.01M4.5 11.25h.01" />
  {:else if name === 'jobs'}
    <path d="M5.5 4h8M5.5 8h8M5.5 12h8" />
    <path d="M2.4 4h.01M2.4 8h.01M2.4 12h.01" />
  {:else if name === 'dependencies'}
    <path d="M8 2 14 5 8 8 2 5 8 2Z" />
    <path d="m2 8 6 3 6-3" />
    <path d="m2 11 6 3 6-3" />
  {:else if name === 'coordinator'}
    <path d="M2 8h2.2l1.4-4.2L8 12.2 9.4 8H14" />
  {:else if name === 'menu'}
    <path d="M2.5 4h11M2.5 8h11M2.5 12h11" />
  {:else if name === 'close'}
    <path d="m3.5 3.5 9 9M12.5 3.5l-9 9" />
  {:else if name === 'check-circle'}
    <circle cx="8" cy="8" r="5.8" />
    <path d="m5.4 8.2 1.8 1.8 3.5-3.8" />
  {:else if name === 'dot-circle'}
    <circle cx="8" cy="8" r="5.6" />
    <circle cx="8" cy="8" r="2.2" fill="currentColor" stroke="none" />
  {:else if name === 'diamond-alert'}
    <path d="M8 1.8 14.2 8 8 14.2 1.8 8 8 1.8Z" />
    <path d="M8 5.2v3.4" />
    <circle cx="8" cy="10.8" r=".6" fill="currentColor" stroke="none" />
  {:else if name === 'diamond'}
    <path d="M8 2.2 13.8 8 8 13.8 2.2 8 8 2.2Z" />
    <circle cx="8" cy="8" r="1.4" fill="currentColor" stroke="none" />
  {:else if name === 'ring'}
    <circle cx="8" cy="8" r="5.2" />
  {/if}
</svg>

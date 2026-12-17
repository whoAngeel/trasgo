<script lang="ts">
  export let name:
    | 'alert'
    | 'check'
    | 'refresh'
    | 'arrow-left'
    | 'arrow-right'
    | 'overview'
    | 'workers'
    | 'jobs';
  export let size = 16;
</script>

<svg
  class="icon icon-{name}"
  width={size}
  height={size}
  viewBox="0 0 16 16"
  fill="none"
  stroke="currentColor"
  stroke-width="1.5"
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
  {/if}
</svg>

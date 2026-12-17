<script lang="ts">
  import type { Tone } from '../labels';
  import Icon from './Icon.svelte';

  export let label: string;
  export let tone: Tone = 'muted';
  export let stale = false;

  const TONE_ICONS = {
    ok: 'check-circle',
    info: 'dot-circle',
    warn: 'alert',
    danger: 'diamond-alert',
    violet: 'diamond',
    muted: 'ring',
  } as const;

  $: iconName = TONE_ICONS[tone] ?? TONE_ICONS.muted;
</script>

<span class="status-badge tone-{tone}" class:is-stale={stale}>
  <Icon name={iconName} size={14} strokeWidth={1.5} />
  <span>{label}</span>
  {#if stale}
    <span class="status-stale-note">stale</span>
  {/if}
</span>

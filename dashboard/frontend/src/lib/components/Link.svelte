<script lang="ts">
  import { navigate } from '../router';

  export let href: string;
  export let variant:
    | 'nav'
    | 'brand'
    | 'inline'
    | 'back'
    | 'row'
    | 'plain'
    | 'menu-tile' = 'inline';
  export let ariaLabel: string | undefined = undefined;
  export let current: 'page' | undefined = undefined;
  export let extraClass = '';

  function handleClick(event: MouseEvent): void {
    if (event.defaultPrevented) return;
    if (
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return;
    }
    event.preventDefault();
    navigate(href);
  }
</script>

<a
  {href}
  class="link link-{variant} {extraClass}"
  aria-label={ariaLabel}
  aria-current={current}
  onclick={handleClick}
>
  <slot />
</a>

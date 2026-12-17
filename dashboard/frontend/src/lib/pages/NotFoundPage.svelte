<script lang="ts">
  import Link from '../components/Link.svelte';
  import EmptyState from '../components/EmptyState.svelte';
</script>

<div class="page">
  <div class="page-heading">
    <div>
      <p class="eyebrow">Navigation</p>
      <h1>View not found</h1>
      <p class="page-lede">The requested dashboard view does not exist.</p>
    </div>
  </div>

  <EmptyState
    title="Nothing to display here"
    message="This dashboard only exposes the overview, workers, and jobs views. Use the navigation to return to an operational view."
  />
  <p class="not-found-action">
    <Link href="/" variant="inline" extraClass="button button-primary">
      Return to overview
    </Link>
  </p>
</div>

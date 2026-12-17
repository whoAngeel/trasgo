<script lang="ts">
  import { onMount } from 'svelte';
  import { initMonitor } from './lib/monitor';
  import { location } from './lib/router';
  import Sidebar from './lib/components/Sidebar.svelte';
  import TopBar from './lib/components/TopBar.svelte';
  import ConnectionBanner from './lib/components/ConnectionBanner.svelte';
  import OverviewPage from './lib/pages/OverviewPage.svelte';
  import WorkersPage from './lib/pages/WorkersPage.svelte';
  import WorkerDetailPage from './lib/pages/WorkerDetailPage.svelte';
  import JobsPage from './lib/pages/JobsPage.svelte';
  import JobDetailPage from './lib/pages/JobDetailPage.svelte';
  import NotFoundPage from './lib/pages/NotFoundPage.svelte';

  $: routeName = $location.route.name;

  function pageTitle(name: typeof routeName): string {
    if (name === 'overview') return 'Overview';
    if (name === 'workers') return 'Workers';
    if (name === 'worker') return 'Worker detail';
    if (name === 'jobs') return 'Jobs';
    if (name === 'job') return 'Job detail';
    return 'Not found';
  }

  $: if (typeof document !== 'undefined') {
    document.title = `${pageTitle(routeName)} · Trasgo Operations`;
  }

  onMount(() => initMonitor());

  function focusMain(event: MouseEvent): void {
    event.preventDefault();
    const main = document.getElementById('main-content');
    if (main) main.focus();
  }
</script>

<a class="skip-link" href="#main-content" onclick={focusMain}>Skip to main content</a>

<div class="app-shell">
  <Sidebar />
  <div class="app-main">
    <TopBar />
    <ConnectionBanner />
    <main id="main-content" tabindex="-1" class="workspace">
      {#if routeName === 'overview'}
        <OverviewPage />
      {:else if routeName === 'workers'}
        <WorkersPage />
      {:else if routeName === 'worker'}
        <WorkerDetailPage />
      {:else if routeName === 'jobs'}
        <JobsPage />
      {:else if routeName === 'job'}
        <JobDetailPage />
      {:else}
        <NotFoundPage />
      {/if}
    </main>
  </div>
</div>

<script lang="ts">
  export let title: string;
  export let message: string;
</script>

<div class="empty-state">
  <div class="empty-glyph" aria-hidden="true">
    <span></span><span></span><span></span>
  </div>
  <h2 class="panel-title">{title}</h2>
  <p>{message}</p>
</div>

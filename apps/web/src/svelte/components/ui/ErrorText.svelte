<script lang="ts">
  let { error }: { error: unknown } = $props();
</script>

{#if error}<p class="field-error">{error instanceof Error ? error.message : "Something went wrong."}</p>
{/if}

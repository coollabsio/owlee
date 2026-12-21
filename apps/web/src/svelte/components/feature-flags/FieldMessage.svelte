<script lang="ts">
  let { message }: { message?: string } = $props();
</script>

{#if message}<p class="field-error">{message}</p>
{/if}

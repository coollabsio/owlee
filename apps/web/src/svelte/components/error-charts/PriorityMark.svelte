<script lang="ts">
  let { priority }: { priority: string } = $props();
  const rank = $derived(priority === "high" ? 3 : priority === "medium" ? 2 : 1);
</script>

<span class="inline-flex items-end gap-0.5 text-[var(--ui-fg-dim)]" title={priority}>
  {#each [1, 2, 3] as bar}<span
      class={`w-[0.1875rem] rounded-sm ${bar <= rank ? "bg-current" : "bg-[var(--ui-hover)]"}`}
      style:height={4 + bar * 4 + "px"}
    ></span>{/each}
</span>

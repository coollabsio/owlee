<script lang="ts">
  import type { Snippet } from "svelte";
  import type { Content } from "@/svelte/lib/shared.svelte";
  import ContentView from "@/svelte/ContentView.svelte";
  let {
    label,
    hint,
    error,
    children,
  }: {
    label: Content;
    hint?: string;
    error?: string;
    children: Snippet;
  } = $props();
</script>

<label class="block" data-invalid={error ? true : undefined}>
  <span class="field-label">
    <span><ContentView value={label} /></span>{#if hint}<span class="ml-auto text-[0.6875rem] font-normal">
        {hint}
      </span>{/if}
  </span>{@render children?.()}{#if error}<p class="field-error">{error}</p>
  {/if}
</label>

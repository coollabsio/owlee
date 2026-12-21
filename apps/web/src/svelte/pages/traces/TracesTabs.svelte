<script lang="ts">
  import { cn } from "@/lib/utils";
  import { route } from "@/svelte/lib/router.svelte";

  const services = $derived(route.pathname.startsWith("/traces/services"));
  const tab = (isActive: boolean) =>
    cn(
      "flex h-9 shrink-0 items-center border-b-2 px-2.5 text-[0.8125rem] font-medium transition-colors",
      isActive
        ? "border-[var(--ui-accent)] text-[var(--ui-fg)]"
        : "border-transparent text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]",
    );
</script>

<div class="-mt-2 min-w-0 border-b border-[var(--ui-divider)]">
  <nav class="-mb-px flex gap-1 overflow-x-auto overflow-y-hidden" aria-label="Traces sections">
    <a data-route href="/traces" class={tab(!services)} aria-current={!services ? "page" : undefined}>Traces</a>
    <a data-route href="/traces/services" class={tab(services)} aria-current={services ? "page" : undefined}>Services</a>
  </nav>
</div>

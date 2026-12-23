<script lang="ts">
  import type { NormalizedEvent } from "@/lib/api";
  import { stringField } from "./helpers.svelte";
  let { event }: { event: NormalizedEvent } = $props();
  const rows: [string, string][] = $derived(
    [
      [
        "Handled",
        event.exceptions.length === 0 ? "" : event.exceptions.some((item) => item.handled === false) ? "no" : "yes",
      ],
      ["Level", event.level],
      ["Transaction", event.transaction || ""],
      ["URL", stringField(event.request, "url")],
      ["Environment", event.environment || ""],
      ["Release", event.release || ""],
    ].filter((entry): entry is [string, string] => Boolean(entry[1])),
  );
</script>

<dl class="grid gap-3 sm:grid-cols-2">
  {#each rows as [key, value]}
    <div>
      <dt class="text-[0.75rem] text-[var(--ui-fg-faint)]">{key}</dt>
      <dd class="mt-0.5 break-all text-[0.8125rem] text-[var(--ui-fg)]">{value}</dd>
    </div>
  {/each}
</dl>

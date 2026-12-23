<script lang="ts">
  import type { NormalizedEvent } from "@/lib/api";
  import { fullTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import { record, stringField } from "./helpers.svelte";
  let { event }: { event: NormalizedEvent } = $props();
  const runtime = $derived(record(event.contexts.runtime));
  const os = $derived(record(event.contexts.os));
  const user = $derived(
    stringField(event.user, "email") || stringField(event.user, "username") || stringField(event.user, "id"),
  );
  const chips = $derived(
    [
      user,
      runtime.name ? `${runtime.name} ${runtime.version ?? ""}`.trim() : "",
      os.name ? `${os.name} ${os.version ?? ""}`.trim() : "",
      event.release || "",
      event.environment || "",
    ].filter(Boolean),
  );
</script>

<div class="flex flex-wrap items-center gap-2">
  <span class="text-[0.75rem] text-[var(--ui-fg-dim)]" title={fullTime(event.timestamp)}>
    {timeAgo(event.timestamp)}
  </span>{#each chips as chip}<span
      class="inline-flex h-6 items-center rounded-full border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] px-2 text-[0.75rem] text-[var(--ui-fg-dim)]"
    >
      {chip}
    </span>{/each}
</div>

<script lang="ts">
  import type { TelemetrySource } from "@/lib/logs";
  import { DROP_REASONS, fullTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  let { source }: { source: TelemetrySource } = $props();
  const signals = $derived([
    ["Logs", source.intake.logs],
    ["Traces", source.intake.traces],
    ["Metrics", source.intake.metrics],
  ] as const);
</script>

<div class="flex flex-col gap-2">
  <table class="w-full text-[0.8125rem]">
    <thead class="text-left text-[0.75rem] text-[var(--ui-fg-faint)]">
      <tr>
        <th class="py-1 font-medium">Signal</th><th class="py-1 text-right font-medium">Stored</th><th
          class="py-1 text-right font-medium"
        >
          Dropped
        </th><th class="py-1 pl-6 font-medium">Last drop</th>
      </tr>
    </thead><tbody>
      {#each signals as [label, intake]}<tr class="border-t border-[var(--ui-divider)]">
          <td class="py-1.5 text-[var(--ui-fg)]">{label}</td><td class="py-1.5 text-right tabular-nums">
            {intake.stored.toLocaleString()}
          </td><td class="py-1.5 text-right tabular-nums">{intake.dropped.toLocaleString()}</td><td
            class="py-1.5 pl-6 text-[var(--ui-fg-dim)]"
            title={intake.last_drop ? fullTime(intake.last_drop.at) : undefined}
          >
            {intake.last_drop ? `${timeAgo(intake.last_drop.at)}: ${DROP_REASONS[intake.last_drop.reason]}` : "-"}
          </td>
        </tr>{/each}
    </tbody>
  </table>
  <p class="text-[0.75rem] text-[var(--ui-fg-faint)]">Counts since the server started.</p>
</div>

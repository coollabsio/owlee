<script lang="ts">
  import type { Frame } from "@/lib/api";
  import { minifiedLocation } from "./helpers.svelte";
  import Badge from "@/svelte/components/issue-badge/Badge.svelte";
  import Context from "./Context.svelte";
  let { frames, inAppOnly }: { frames: Frame[]; inAppOnly: boolean } = $props();
  const visible = $derived([...frames].reverse().filter((frame) => (inAppOnly ? frame.inApp : true)));
</script>

{#if visible.length === 0}<p
    class="border-t border-[var(--ui-divider)] px-4 py-4 text-[0.8125rem] text-[var(--ui-fg-faint)]"
  >
    No stack frames on this exception.
  </p>
{:else}<ol>
    {#each visible as frame}
      <li class="border-t border-[var(--ui-divider)]">
        <div class="flex items-start justify-between gap-3 px-4 py-2.5">
          <div class="min-w-0">
            <div
              class={frame.inApp
                ? "text-[0.8125rem] font-medium text-[var(--ui-fg)]"
                : "text-[0.8125rem] text-[var(--ui-fg-dim)]"}
            >
              {frame.function || "<anonymous>"}
            </div>
            <div class="break-all font-mono text-[0.75rem] text-[var(--ui-fg-faint)]">
              {frame.filename || frame.absPath || frame.module || "unknown"}{frame.lineno
                ? `:${frame.lineno}`
                : ""}{frame.colno ? `:${frame.colno}` : ""}
            </div>
          </div>
          <div class="flex shrink-0 items-center gap-1.5">
            {#if frame.minified}
              <Badge title={minifiedLocation(frame.minified)}>
                {frame.minified.kind === "proguard" ? "ProGuard" : "Source map"}
              </Badge>
            {/if}
            {#if frame.inApp}
              <Badge tone="info">In app</Badge>
            {:else}
              <Badge>Library</Badge>
            {/if}
          </div>
        </div>
        <Context {frame} />
      </li>
    {/each}
  </ol>{/if}

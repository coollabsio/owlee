<script lang="ts">
  import type { InsightSite } from "@/lib/api";
  import { cn, epochIso, fullTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import { trackerVariants } from "./helpers.svelte";
  import type { TrackerVariant } from "./helpers.svelte";
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import GuideStep from "@/svelte/components/setup-guide/GuideStep.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import VerifyNote from "./VerifyNote.svelte";
  let { site, sawWaiting, overviewLink }: { site: InsightSite; sawWaiting: boolean; overviewLink: string } = $props();
  let variantId = $state<TrackerVariant>("html");

  const variant = $derived(trackerVariants.find((item) => item.id === variantId)!);
  const tag = $derived(`<script defer src="${site.tracker_url}" data-site="${site.public_id}"><\/script>`);
  const last = $derived(site.last_event_at);
</script>

<LayerCard title="Set up the tracker" info="Three steps. The tracker sets no cookies.">
  <ol class="flex flex-col gap-6">
    <GuideStep number={1} title="Verify the domain">
      {#if site.verified}<p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
          <StatusBadge tone="success">Verified</StatusBadge>
          {site.domain} is verified.
        </p>
      {:else}
        <VerifyNote {site} />
        <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
          {site.ingest_open
            ? "This server runs in development, so it accepts events before the domain verifies."
            : "Events are dropped until it verifies."}
        </p>
      {/if}
    </GuideStep><GuideStep number={2} title="Add the tracker">
      <span
        class="inline-flex self-start rounded-md border border-[var(--ui-control-border)] p-0.5"
        role="group"
        aria-label="Framework"
      >
        {#each trackerVariants as item}
          <button
            type="button"
            aria-pressed={item.id === variantId}
            class={cn(
              "h-6 rounded px-2 text-[0.75rem] font-medium",
              item.id === variantId
                ? "bg-[var(--ui-hover)] text-[var(--ui-fg)]"
                : "text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]",
            )}
            onclick={() => (variantId = item.id)}
          >
            {item.label}
          </button>
        {/each}
      </span>
      <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">{variant.hint}</p>
      <CodeBlock file={variant.file} code={variant.code(tag, site)} /><CodeBlock
        file="Optional: custom events"
        code={`owleeEvent("signup", { plan: "hobby" })`}
      />
    </GuideStep><GuideStep number={3} title="Wait for the first page view">
      {#if last == null}
        <div
          class="flex flex-wrap items-center gap-3 rounded-lg border border-[var(--ui-control-border)] px-4 py-3 text-[0.8125rem]"
        >
          <StatusBadge tone="info">Listening</StatusBadge>
          <p class="min-w-0 flex-1 text-[var(--ui-fg-dim)]">
            Open {site.domain} in a browser. This page checks every 3 seconds.
          </p>
        </div>
      {:else}
        <div
          class="flex flex-wrap items-center gap-3 rounded-lg border border-[var(--ui-control-border)] px-4 py-3 text-[0.8125rem]"
        >
          <StatusBadge tone="success">{sawWaiting ? "First page view received" : "Receiving page views"}</StatusBadge>
          <p class="min-w-0 flex-1 text-[var(--ui-fg-dim)]">
            Last event <time dateTime={epochIso(last)} title={fullTime(epochIso(last))}>
              {timeAgo(epochIso(last))}
            </time>.
          </p>
          <a data-route class="button button-highlighted h-7 px-2 text-xs" href={overviewLink}>Open Overview</a>
        </div>
      {/if}
    </GuideStep>
  </ol>
</LayerCard>

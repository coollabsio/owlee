<script lang="ts">
  import type { InsightSite } from "@/lib/api";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import FeatureFlagsCard from "@/svelte/components/feature-flags/FeatureFlagsCard.svelte";
  import VerifyNote from "./VerifyNote.svelte";
  import NameCard from "./NameCard.svelte";
  import DangerCard from "./DangerCard.svelte";
  import SiteQuota from "./SiteQuota.svelte";
  import PostHogCard from "./PostHogCard.svelte";
  import PublicCard from "./PublicCard.svelte";
  let { site }: { site: InsightSite } = $props();
</script>

<div class="grid items-start gap-6 lg:grid-cols-2">
  {#key site.name}<NameCard {site} />{/key}<LayerCard
    title="Domain verification"
    info="Owlee re-checks verified domains about once an hour."
  >
    <div class="flex flex-col gap-3">
      {#if !site.verified}
        <VerifyNote {site} />
      {/if}
      <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
        {site.verified
          ? `${site.domain} is verified.`
          : site.ingest_open
            ? "This server runs in development, so it accepts events before the domain verifies. Production drops them."
            : "Events are dropped until the domain verifies."}
      </p>
    </div>
    {#snippet actions()}
      <StatusBadge tone={site.verified ? "success" : "warning"}>
        {site.verified ? "Verified" : "Unverified"}
      </StatusBadge>
    {/snippet}
  </LayerCard>{#key String(site.quota_override ?? "inherit")}<SiteQuota
      {site}
    />{/key}{#key `${site.accept_without_origin}:${site.posthog_error_app_id}:${site.posthog_log_source_id}`}<PostHogCard
      {site}
    />{/key}<FeatureFlagsCard {site} /><PublicCard {site} /><DangerCard {site} />
</div>

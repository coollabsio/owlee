<script lang="ts">
  import type { InsightSite } from "@/lib/api";
  import { verifyLink } from "./helpers.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  let { site }: { site: InsightSite } = $props();
</script>

<p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
  <StatusBadge tone="warning">Unverified</StatusBadge> Verify {site.domain} or a parent domain on the{" "}<a
    data-route
    class="row-link"
    href={verifyLink(site.domain)}
  >
    Domains page
  </a>.
</p>

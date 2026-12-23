<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { LinkHost, Meta } from "@/lib/api";
  import { pointRecord } from "@/lib/dns";
  import { verifyLink } from "./helpers.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import ZoneDownload from "@/svelte/components/setup-guide/ZoneDownload.svelte";
  let { host }: { host: LinkHost } = $props();
  const meta = createQuery(() => ({ queryKey: ["meta"], queryFn: () => api<Meta>("/api/meta") }));
  const origin = $derived(meta.data?.public_origin);
  const point = $derived(origin ? pointRecord(host.hostname, origin) : undefined);
</script>

<div class="space-y-4">
  <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
    Add this record at your DNS host. It sends visitors of {host.hostname} to Owlee.
  </p>
  {#if point}
    <CodeBlock file={`${point.type} ${point.name}`} code={point.value} />
  {:else}
    <Spinner />
  {/if}
  {#if point}
    <ZoneDownload hostname={host.hostname} records={[point]} />
  {/if}
  {#if !host.verified}<p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
      {host.redirect_open ? "" : "Links on this hostname do not redirect until it verifies. "}Verify {host.hostname} or a
      parent domain on the <a data-route class="row-link" href={verifyLink(host.hostname)}>Domains page</a>.
    </p>
  {/if}
</div>

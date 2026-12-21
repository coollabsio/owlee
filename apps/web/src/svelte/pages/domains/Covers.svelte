<script lang="ts">
  import type { Domain } from "@/lib/api";
  let { domain }: { domain: Domain } = $props();
</script>

{#if domain.sites.length === 0 && domain.link_hosts.length === 0 && domain.status_pages.length === 0}<span
    class="text-[var(--ui-fg-faint)]"
  >
    Nothing yet
  </span>{:else}
  <div class="flex flex-col gap-0.5">
    {#each domain.sites as site}<span>
        <a data-route class="row-link" href={`/analytics/${site.id}`}>{site.name}</a><span
          class="text-[var(--ui-fg-faint)]"
        >
          {" "}· site · {site.domain}
        </span>
      </span>{/each}
    {#each domain.link_hosts as host}<span>
        <a data-route class="row-link" href="/links">{host.hostname}</a><span class="text-[var(--ui-fg-faint)]">
          {" "}· link host
        </span>
      </span>{/each}
    {#each domain.status_pages as page}<span>
        <a data-route class="row-link" href={`/pages/${page.id}`}>{page.title}</a><span
          class="text-[var(--ui-fg-faint)]"
        >
          {" "}· status page · {page.hostname}
        </span>
      </span>{/each}
  </div>
{/if}

<script lang="ts">
  import type { MonitorDetail } from "@/lib/api";
  import { providerLabel } from "@/lib/utils";
  import { linkClass, smallButton } from "./helpers.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import SetupItem from "./SetupItem.svelte";
  let { monitor, canEdit, bannerShown }: { monitor: MonitorDetail; canEdit: boolean; bannerShown: boolean } = $props();
  const channels = $derived(monitor.alert_channel_count);
  const pages = $derived(monitor.status_pages);
</script>

<LayerCard title="Setup" info="Who hears about a failure, and where it shows.">
  <ul class="flex flex-col gap-4">
    {#snippet notificationAction()}<a data-route class={smallButton} href="/notifications"> Add a channel </a>{/snippet}
    <SetupItem
      tone={channels > 0 ? "success" : "neutral"}
      label={channels > 0 ? "On" : "Off"}
      title="Alerts"
      action={canEdit && channels === 0 ? notificationAction : undefined}
    >
      {channels === 0
        ? "No alert channel. A failure opens an incident, but nobody is told."
        : canEdit
          ? `Sent to ${monitor.alert_channels.map((channel) => `${channel.name} (${providerLabel[channel.provider]})`).join(", ")}.`
          : `Sent to ${channels} alert ${channels === 1 ? "channel" : "channels"}.`}
    </SetupItem>
    {#snippet pageAction()}<a data-route class={smallButton} href="/pages"> Add to a page </a>{/snippet}
    <SetupItem
      tone={pages.length > 0 ? "success" : "neutral"}
      label={pages.length > 0 ? "On" : "Off"}
      title="Status pages"
      action={canEdit && pages.length === 0 ? pageAction : undefined}
    >
      {#if pages.length === 0}{"Not shown on a status page."}{:else}Shown on{" "}{#each pages as page, index}<span>
            {#if index > 0}{", "}{/if}
            {#if canEdit}<a data-route class={linkClass} href={`/pages/${page.id}`}>
                {page.title}
              </a>{:else}{page.title}{/if}
          </span>{/each}.{/if}
    </SetupItem>
    {#snippet incidentAction()}<a data-route class={smallButton} href={`/incidents/${monitor.open_incident_id}`}>
        View incident
      </a>{/snippet}
    <SetupItem
      tone={monitor.open_incident_id ? "error" : "success"}
      label={monitor.open_incident_id ? "Open" : "None"}
      title="Incident"
      action={monitor.open_incident_id && !bannerShown ? incidentAction : undefined}
    >
      {monitor.open_incident_id ? "An incident is open for this monitor." : "No open incident."}
    </SetupItem>
  </ul>
</LayerCard>

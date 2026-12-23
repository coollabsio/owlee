<script lang="ts">
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import NotificationChannels from "./NotificationChannels.svelte";
</script>

{#if !useCanEdit()}
  <div class="flex flex-col gap-6">
    <PageHeader title="Notifications" description="Only an admin can view notification channels." />
  </div>
{:else}
  <NotificationChannels />
{/if}

<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import { useAccess } from "@/svelte/lib/workspace.svelte";
  import type { StorageSettings } from "./helpers.svelte";
  import { storageKey, moving } from "./helpers.svelte";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PlacementCard from "./PlacementCard.svelte";
  import BucketForm from "./BucketForm.svelte";

  const storage = createQuery(() => ({
    queryKey: storageKey,
    queryFn: () => api<StorageSettings>("/api/admin/storage"),
    enabled: useAccess().root,
    // Follows the mover while files are left to move.
    refetchInterval: (query) => (moving(query.state.data) ? 5000 : false),
  }));
  const data = $derived(storage.data);
</script>

<SettingsView title="Storage" requires="root">
  <ErrorText error={storage.error} /><LayerCard
    title="S3 bucket"
    info="Any S3-compatible service works, such as AWS S3, Cloudflare R2, Backblaze B2, or MinIO. Owlee tests the bucket before it saves it."
  >
    {#key JSON.stringify(data?.bucket ?? null)}<BucketForm
        bucket={data?.bucket ?? null}
        canRemove={!!data && !data.blobs_in_s3 && data.in_bucket === 0}
        locked={!!data?.from_environment}
      />{/key}
  </LayerCard>
  {#if data}
    <PlacementCard {data} />
  {/if}
</SettingsView>

<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { StorageSettings } from "./helpers.svelte";
  import { storageKey, moving } from "./helpers.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import Switch from "@/svelte/components/ui/Switch.svelte";
  let { data }: { data: StorageSettings } = $props();
  const client = useQueryClient();
  const toggle = createMutation(() => ({
    mutationFn: (on: boolean) =>
      api<StorageSettings>("/api/admin/storage", { method: "PUT", body: JSON.stringify({ blobs_in_s3: on }) }),
    onSuccess: (next) => client.setQueryData(storageKey, next),
  }));
  const files = (count: number) => `${count.toLocaleString()} ${count === 1 ? "file" : "files"}`;
  const status = $derived.by(() => {
    let status: string;
    if (!data.bucket) status = "Replays and source maps are stored in the database. Save a bucket to move them out.";
    else if (data.blobs_in_s3)
      status =
        data.in_database > 0
          ? `${files(data.in_database)} left to move to the bucket.`
          : "All replays and source maps are in the bucket.";
    else
      status =
        data.in_bucket > 0
          ? `${files(data.in_bucket)} left to move back to the database.`
          : "All replays and source maps are in the database.";
    return status;
  });
</script>

<LayerCard title="Replays and source maps" info="The largest data Owlee stores. Other data stays in the database.">
  <div class="flex flex-col gap-3">
    <div class="flex items-center justify-between gap-4">
      <div>
        <p class="text-[0.8125rem] text-[var(--ui-fg)]">Store in the bucket</p>
        <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
          {#if data.from_environment}<code>OWLEE_S3_BLOBS</code> sets it. Set it to <code>false</code> and restart Owlee to move
            every file back.{:else}{"New files go to the database first and move to the bucket within a minute. Turn it off to move every file back."}{/if}
        </p>
      </div>
      <Switch
        aria-label="Store in the bucket"
        checked={data.blobs_in_s3}
        disabled={!data.bucket || data.from_environment || toggle.isPending}
        onCheckedChange={(on) => toggle.mutate(on)}
      />
    </div>
    <p class="flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-dim)]">
      {#if moving(data) && !data.move_error}
        <Spinner />
      {/if}{status}
    </p>
    {#if data.move_error}<p class="flex flex-wrap items-center gap-2 text-[0.8125rem] text-[var(--ui-error)]">
        <StatusBadge tone="warning">Stopped</StatusBadge>{data.move_error}. Owlee tries again every 15 seconds.
      </p>
    {/if}
    <p class="text-[0.75rem] text-[var(--ui-fg-faint)]">
      <code>owlee backup</code> copies the database only. Back up the bucket too, for example with versioning or replication.
    </p>
    <ErrorText error={toggle.error} />
  </div>
</LayerCard>

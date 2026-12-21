<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { Bucket, StorageSettings } from "./helpers.svelte";
  import { storageKey } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import Switch from "@/svelte/components/ui/Switch.svelte";
  let { bucket, canRemove, locked }: { bucket: Bucket | null; canRemove: boolean; locked: boolean } = $props();
  const client = useQueryClient();
  let endpoint = $state(untrack(() => bucket?.endpoint ?? ""));

  let region = $state(untrack(() => bucket?.region ?? ""));

  let name = $state(untrack(() => bucket?.bucket ?? ""));

  let prefix = $state(untrack(() => bucket?.prefix ?? ""));

  let accessKeyId = $state(untrack(() => bucket?.access_key_id ?? ""));

  let secret = $state("");

  let pathStyle = $state(untrack(() => bucket?.path_style ?? false));
  function setPathStyle(next: typeof pathStyle) {
    pathStyle = next;
  }
  let removing = $state(false);

  const save = createMutation(() => ({
    mutationFn: () =>
      api<StorageSettings>("/api/admin/storage/bucket", {
        method: "PUT",
        body: JSON.stringify({
          endpoint,
          region,
          bucket: name,
          prefix,
          access_key_id: accessKeyId,
          secret_access_key: secret,
          path_style: pathStyle,
        }),
      }),
    onSuccess: (next) => client.setQueryData(storageKey, next),
  }));
  const remove = createMutation(() => ({
    mutationFn: () => api<StorageSettings>("/api/admin/storage/bucket", { method: "DELETE" }),
    onSuccess: (next) => {
      removing = false;
      client.setQueryData(storageKey, next);
    },
  }));
  const fields = $derived(save.error instanceof ApiError ? (save.error.fields ?? {}) : {});
  function submit(event: Event) {
    event.preventDefault();
    save.mutate();
  }
</script>

<form class="space-y-3" onsubmit={submit}>
  {#if locked}<p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
      <code>OWLEE_S3_*</code> environment variables set the bucket. Change them and restart Owlee to use another bucket.
    </p>
  {/if}
  <fieldset disabled={locked} class="min-w-0 space-y-3">
    <div class="grid gap-3 sm:grid-cols-2">
      <Field label="Endpoint" error={fields.endpoint}>
        <Input
          value={endpoint}
          oninput={(event) => (endpoint = event.currentTarget.value)}
          placeholder="https://s3.eu-central-1.amazonaws.com"
          required
        />
      </Field><Field label="Region" hint="optional">
        <Input value={region} oninput={(event) => (region = event.currentTarget.value)} placeholder="us-east-1" />
      </Field><Field label="Bucket" error={fields.bucket}>
        <Input value={name} oninput={(event) => (name = event.currentTarget.value)} required />
      </Field><Field label="Prefix" hint="optional">
        <Input value={prefix} oninput={(event) => (prefix = event.currentTarget.value)} placeholder="owlee" />
      </Field><Field label="Access key ID" error={fields.access_key_id}>
        <Input
          value={accessKeyId}
          oninput={(event) => (accessKeyId = event.currentTarget.value)}
          autocomplete="off"
          required
        />
      </Field><Field
        label="Secret access key"
        hint={bucket?.has_secret && !locked ? "leave blank to keep" : undefined}
        error={fields.secret_access_key}
      >
        <Input
          type="password"
          value={secret}
          oninput={(event) => (secret = event.currentTarget.value)}
          autocomplete="new-password"
          required={!bucket?.has_secret}
        />
      </Field>
    </div>
    <div class="flex items-center justify-between gap-4">
      <div>
        <p class="text-[0.8125rem] text-[var(--ui-fg)]">Path-style URLs</p>
        <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
          For MinIO and other services that do not support bucket names in the hostname.
        </p>
      </div>
      <Switch aria-label="Path-style URLs" checked={pathStyle} onCheckedChange={setPathStyle} disabled={locked} />
    </div>
  </fieldset>
  {#if save.error && Object.keys(fields).length === 0}
    <ErrorText error={save.error} />
  {/if}
  {#if !locked}
    <div class="flex justify-end gap-2 pt-1">
      {#if bucket}
        <Button
          type="button"
          disabled={!canRemove || remove.isPending}
          title={canRemove ? undefined : "Move every file back to the database first."}
          onclick={() => (removing = true)}
        >
          Remove
        </Button>
      {/if}
      <Button type="submit" variant="primary" disabled={save.isPending}>
        {#if save.isPending}
          <Spinner />Testing bucket…{:else}{"Save bucket"}{/if}
      </Button>
    </div>
  {/if}
  <ConfirmDialog
    open={removing}
    title="Remove the bucket?"
    confirmLabel="Remove"
    description="Owlee forgets the bucket and its keys. No file is in the bucket, so nothing is lost. Objects that are still in the bucket stay there."
    pending={remove.isPending}
    error={remove.error}
    onConfirm={() => remove.mutate()}
    onClose={() => {
      removing = false;
      remove.reset();
    }}
  />
</form>

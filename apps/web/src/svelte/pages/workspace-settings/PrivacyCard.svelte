<script lang="ts">
  import { createMutation } from "@tanstack/svelte-query";
  import { deleteUserErrors, exportUserErrors } from "@/lib/api";
  import { downloadText } from "@/lib/dns";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let { workspaceName }: { workspaceName: string } = $props();
  let user = $state("");

  let confirming = $state(false);

  const exported = createMutation(() => ({
    mutationFn: () => exportUserErrors(user.trim()),
    onSuccess: (data) => {
      downloadText("owlee-error-events.json", JSON.stringify(data, null, 2), "application/json");
    },
  }));
  const removed = createMutation(() => ({
    mutationFn: () => deleteUserErrors(user.trim()),
    onSuccess: () => (confirming = false),
  }));
  function submit(event: Event) {
    event.preventDefault();
    exported.mutate();
  }
</script>

<LayerCard
  title="Error events"
  info={`Export or erase the error events stored for one person in the apps of ${workspaceName}. Analytics data cannot be tied to a person, so it needs no request.`}
>
  <form class="flex flex-col gap-3" onsubmit={submit}>
    <Field label="User" hint="Id, email, username, or IP address">
      <Input required value={user} oninput={(event) => (user = event.currentTarget.value)} />
    </Field>
    <div class="flex gap-2">
      <Button type="submit" disabled={!user.trim() || exported.isPending}>
        {#if exported.isPending}
          <Spinner />Exporting…{:else}{"Export JSON"}{/if}
      </Button><Button type="button" variant="danger" disabled={!user.trim()} onclick={() => (confirming = true)}>
        Delete events
      </Button>
    </div>
    {#if exported.isSuccess}<p class="text-xs text-[var(--ui-fg-faint)]">
        Exported {exported.data.events.length} events.
      </p>
    {/if}
    {#if removed.isSuccess}<p class="text-xs text-[var(--ui-fg-faint)]">
        Deleted {removed.data.deleted} events.
      </p>
    {/if}
    <ErrorText error={exported.error} />
  </form>
  <ConfirmDialog
    open={confirming}
    title="Delete error events?"
    description={`Every stored error event for ${user.trim()} is deleted. This cannot be undone.`}
    pending={removed.isPending}
    error={removed.error}
    onConfirm={() => removed.mutate()}
    onClose={() => (confirming = false)}
  />
</LayerCard>

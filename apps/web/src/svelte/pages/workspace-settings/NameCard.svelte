<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "@/svelte/Notifications.svelte";
  import { ApiError, api } from "@/lib/api";
  import { useCanEdit, useWorkspace, workspaceRoleLabel } from "@/svelte/lib/workspace.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";

  const client = useQueryClient();
  const { workspace } = $derived(useWorkspace());
  const canEdit = $derived(useCanEdit());
  let name = $state(untrack(() => workspace.name));

  const save = createMutation(() => ({
    mutationFn: () => api("/api/workspace", { method: "PUT", body: JSON.stringify({ name: name.trim() }) }),
    onSuccess: () => {
      toast.success("Workspace renamed");
      return client.invalidateQueries({ queryKey: ["me"] });
    },
  }));
  function submit(event: Event) {
    event.preventDefault();
    save.mutate();
  }
</script>

<LayerCard
  title="Workspace"
  description={`You are ${workspaceRoleLabel[workspace.role].toLowerCase()} of this workspace.`}
>
  <form class="flex flex-col gap-3 sm:flex-row sm:items-end" onsubmit={submit}>
    <div class="flex-1">
      <Field label="Name" error={save.error instanceof ApiError ? save.error.fields?.name : undefined}>
        <Input required disabled={!canEdit} value={name} oninput={(event) => (name = event.currentTarget.value)} />
      </Field>
    </div>
    {#if canEdit}
      <Button
        type="submit"
        variant="primary"
        disabled={save.isPending || !name.trim() || name.trim() === workspace.name}
      >
        {save.isPending ? "Saving…" : "Rename"}
      </Button>
    {/if}
  </form>
  <ErrorText error={save.error} />
</LayerCard>

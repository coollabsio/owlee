<script lang="ts">
  import { createMutation } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import { resetWorkspace, useWorkspace } from "@/svelte/lib/workspace.svelte";
  import { navigate } from "@/svelte/lib/router.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";

  const { workspace } = $derived(useWorkspace());
  let confirming = $state(false);

  const remove = createMutation(() => ({
    mutationFn: () => api("/api/workspace", { method: "DELETE" }),
    onSuccess: () => {
      navigate("/", { replace: true });
      resetWorkspace();
    },
  }));
</script>

<LayerCard className="is-danger" title="Danger zone" info="Delete this workspace and remove access for all members.">
  <Button variant="danger" onclick={() => (confirming = true)}>Delete workspace</Button><Dialog
    open={confirming}
    title={`Delete ${workspace.name}?`}
    description="This cannot be undone. Status pages, short links, and DSNs from this workspace stop working at once."
    onClose={() => (confirming = false)}
  >
    <ErrorText error={remove.error} />
    {#snippet footer()}
      <Button type="button" onclick={() => (confirming = false)}>Cancel</Button><Button
        type="button"
        variant="danger"
        disabled={remove.isPending}
        onclick={() => remove.mutate()}
      >
        {remove.isPending ? "Deleting…" : "Delete workspace"}
      </Button>
    {/snippet}
  </Dialog>
</LayerCard>

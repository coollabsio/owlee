<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import type { Agent } from "@/lib/api";
  import { ApiError, renameAgent } from "@/lib/api";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let { agent, onRenamed }: { agent: Agent; onRenamed: (agent: Agent) => void } = $props();
  const client = useQueryClient();
  let name = $state(untrack(() => agent.name));

  let fields = $state<Record<string, string>>({});

  const save = createMutation(() => ({
    mutationFn: () => renameAgent(agent.id, name),
    onSuccess: async (renamed) => {
      onRenamed(renamed);
      name = renamed.name;
      await client.invalidateQueries({ queryKey: ["agents"] });
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    save.mutate();
  }
</script>

<form class="flex flex-col gap-2" onsubmit={submit}>
  <Field
    label="Name"
    hint="New checks use the new name as their region. Old checks keep the old name."
    error={fields.name}
  >
    <div class="flex gap-2">
      <Input value={name} oninput={(event) => (name = event.currentTarget.value)} maxlength={60} required /><Button
        type="submit"
        disabled={save.isPending || name.trim() === agent.name || name.trim() === ""}
      >
        {#if save.isPending}
          <Spinner />Saving…{:else}{"Rename"}{/if}
      </Button>
    </div>
  </Field><ErrorText error={fields.name ? null : save.error} />
</form>

<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { ErrorApp } from "@/lib/api";
  import type { PlatformId } from "@/lib/platform-guides";
  import { platformGuides, platformIds } from "@/lib/platform-guides";
  import { navigate } from "@/svelte/lib/router.svelte";
  import { defaultProject } from "@/svelte/lib/workspace.svelte";
  import ProjectField from "@/svelte/components/project/ProjectField.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";

  const client = useQueryClient();
  let name = $state("");

  let platform = $state<PlatformId>("php");
  function setPlatform(next: typeof platform) {
    platform = next;
  }
  let pickedProject = $state<string | null>(null);
  const projectId = $derived(pickedProject ?? defaultProject());
  const create = createMutation(() => ({
    mutationFn: () =>
      api<ErrorApp>("/api/error-apps", {
        method: "POST",
        body: JSON.stringify({ name, platform, project_id: projectId }),
      }),
    onSuccess: async (app) => {
      client.setQueryData(["app", app.id], app);
      await client.invalidateQueries({ queryKey: ["apps"] });
      navigate(`/errors/apps/${app.id}`);
    },
  }));
</script>

<form
  class="flex flex-col gap-4"
  onsubmit={(event) => {
    event.preventDefault();
    create.mutate();
  }}
>
  <div class="grid gap-3 sm:grid-cols-2">
    <Field label="Name">
      <Input
        value={name}
        required
        placeholder={`${platformGuides[platform].label} app`}
        oninput={(event) => (name = event.currentTarget.value)}
      />
    </Field><Field label="Platform">
      <Select
        aria-label="Platform"
        value={platform}
        options={platformIds.map((id) => ({ value: id, label: platformGuides[id].label }))}
        onChange={setPlatform}
      />
    </Field>
  </div>
  <ProjectField
    value={projectId}
    onChange={(id) => {
      pickedProject = id;
    }}
  /><ErrorText error={create.error} />
  <div class="flex justify-end">
    <Button variant="highlighted" type="submit" disabled={create.isPending}>
      {#if create.isPending}
        <Spinner />Creating…{:else}{"Create app"}{/if}
    </Button>
  </div>
</form>

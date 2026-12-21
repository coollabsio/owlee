<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { InsightSite } from "@/lib/api";
  import { cleanHost, siteName } from "@/lib/site-host";
  import { navigate } from "@/svelte/lib/router.svelte";
  import { defaultProject } from "@/svelte/lib/workspace.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import ProjectField from "@/svelte/components/project/ProjectField.svelte";

  const client = useQueryClient();

  let domain = $state("");

  let name = $state<string | null>(null);

  let pickedProject = $state<string | null>(null);
  const projectId = $derived(pickedProject ?? defaultProject());
  const host = $derived(cleanHost(domain));
  const shownName = $derived(name ?? siteName(host));
  const create = createMutation(() => ({
    mutationFn: () =>
      api<InsightSite>("/api/sites", {
        method: "POST",
        body: JSON.stringify({ name: shownName, domain: host, project_id: projectId }),
      }),
    onSuccess: async (site) => {
      await client.invalidateQueries({ queryKey: ["sites"] });
      navigate(`/analytics/${site.id}`);
    },
  }));
</script>

<form
  class="space-y-4"
  onsubmit={(event) => {
    event.preventDefault();
    domain = host;
    create.mutate();
  }}
>
  <Field label="Domain">
    <Input
      required
      value={domain}
      oninput={(event) => (domain = event.currentTarget.value)}
      onblur={() => (domain = host)}
      placeholder="coolify.io"
    />
  </Field><Field label="Name">
    <Input
      required
      value={shownName}
      oninput={(event) => (name = event.currentTarget.value)}
      placeholder="coolify.io"
    />
  </Field><ProjectField
    value={projectId}
    onChange={(id) => {
      pickedProject = id;
    }}
  /><ErrorText error={create.error} /><Button variant="primary" type="submit" disabled={create.isPending}>
    {#if create.isPending}
      <Spinner />Creating…{:else}{"Create site"}{/if}
  </Button>
</form>

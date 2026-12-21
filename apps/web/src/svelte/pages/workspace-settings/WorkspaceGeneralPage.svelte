<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { Meta } from "@/lib/api";
  import { useWorkspace } from "@/svelte/lib/workspace.svelte";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import NameCard from "./NameCard.svelte";
  import LeaveCard from "./LeaveCard.svelte";

  const { workspace } = $derived(useWorkspace());
  const meta = createQuery(() => ({ queryKey: ["meta"], queryFn: () => api<Meta>("/api/meta") }));
  const version = $derived(meta.data?.version);
</script>

<SettingsView title="General">
  {#key workspace.name}<NameCard />{/key}<LeaveCard />
  {#if version}<p class="text-center text-xs text-[var(--ui-fg-faint)] tabular-nums">
      Owlee v{version}
    </p>
  {/if}
</SettingsView>

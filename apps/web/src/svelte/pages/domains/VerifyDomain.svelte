<script lang="ts">
  import { createMutation } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { Domain } from "@/lib/api";
  import { useRefresh } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import ZoneDownload from "@/svelte/components/setup-guide/ZoneDownload.svelte";
  let { domain, onDone }: { domain: Domain; onDone: () => void } = $props();
  const refresh = useRefresh();
  const verify = createMutation(() => ({
    mutationFn: () => api<Domain>(`/api/domains/${domain.id}/verify`, { method: "POST" }),
    onSuccess: async () => {
      await refresh();
      onDone();
    },
  }));
</script>

<div class="space-y-4">
  <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
    Add this TXT record at your DNS host, then verify. It proves that you own {domain.domain} and its subdomains.
  </p>
  <CodeBlock file="TXT name" code={domain.verify_name} /><CodeBlock
    file="TXT value"
    code={domain.verify_value}
  /><ZoneDownload
    hostname={domain.domain}
    records={[{ name: domain.verify_name, type: "TXT", value: domain.verify_value }]}
  /><ErrorText error={verify.error} /><Button
    variant="primary"
    type="button"
    disabled={verify.isPending}
    onclick={() => verify.mutate()}
  >
    {#if verify.isPending}
      <Spinner />Verifying…{:else}{"Verify"}{/if}
  </Button>
</div>

<script lang="ts">
  import { otelEnv } from "@/lib/otel-guides";
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import CopyInput from "@/svelte/components/ui/CopyInput.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  let { token }: { token: string } = $props();
  const origin = $derived(window.location.origin);
</script>

<div role="status" class="flex flex-col gap-4">
  <Field label="Token"><CopyInput value={token} label="Copy token" /></Field><CodeBlock
    file="Environment variables"
    code={otelEnv(origin, token).join("\n")}
  />
</div>

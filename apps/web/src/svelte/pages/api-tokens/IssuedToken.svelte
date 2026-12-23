<script lang="ts">
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import CopyInput from "@/svelte/components/ui/CopyInput.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  let { token, origin }: { token: string; origin: string } = $props();
  const mcp = $derived(`${origin}/api/mcp`);
  const cursor = $derived(
    JSON.stringify({ mcpServers: { owlee: { url: mcp, headers: { Authorization: `Bearer ${token}` } } } }, null, 2),
  );
</script>

<div role="status" class="flex flex-col gap-4">
  <Field label="Token"><CopyInput value={token} label="Copy token" /></Field><CodeBlock
    file="Claude Code"
    code={`claude mcp add --transport http owlee ${mcp} --header "Authorization: Bearer ${token}"`}
  /><CodeBlock file="Cursor: ~/.cursor/mcp.json" code={cursor} /><CodeBlock
    file="curl"
    code={`curl -H "Authorization: Bearer ${token}" ${origin}/api/error-issues`}
  />
</div>

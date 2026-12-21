<script lang="ts">
  import { cn } from "@/lib/utils";
  import Input from "./Input.svelte";
  import CopyButton from "./CopyButton.svelte";
  let { value, label, className }: { value: string; label?: string; className?: string } = $props();
</script>

<div class="relative">
  <Input
    readonly
    {value}
    class={cn("pr-9 font-mono", className)}
    onfocus={(event) => event.currentTarget.select()}
  /><CopyButton text={value} {label} />
</div>

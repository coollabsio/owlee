<script lang="ts">
  import { keyParts } from "@/lib/shortcuts";
  import { cn } from "@/lib/utils";
  let { keys, className }: { keys: string; className?: string } = $props();
</script>

<span class={cn("shortcut-keys", className)}>
  {#each keyParts(keys) as part}<kbd>{part}</kbd>{/each}
</span>

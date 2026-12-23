<script lang="ts">
  import { cn } from "@/lib/utils";
  let { className }: { className?: string } = $props();
</script>

<span class={cn("skeleton", className)} aria-hidden="true"></span>

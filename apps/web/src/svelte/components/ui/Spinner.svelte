<script lang="ts">
  import { cn } from "@/lib/utils";
  let { className }: { className?: string } = $props();
</script>

<span class={cn("spinner", className)} aria-hidden="true"></span>

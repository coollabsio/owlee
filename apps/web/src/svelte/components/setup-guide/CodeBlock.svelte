<script lang="ts">
  import type { GuideCode } from "@/lib/platform-guides";
  import CopyButton from "@/svelte/components/ui/CopyButton.svelte";
  let { file, code }: GuideCode = $props();
</script>

<div class="min-w-0">
  <div class="field-label"><span class="truncate">{file ?? ""}</span></div>
  <div class="relative">
    <pre
      class="overflow-auto rounded-lg border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] py-3 pl-3 pr-10 font-mono text-[0.75rem] leading-5 text-[var(--ui-fg)]">{code}</pre>
    <CopyButton text={code} />
  </div>
</div>

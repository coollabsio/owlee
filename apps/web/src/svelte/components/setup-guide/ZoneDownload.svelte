<script lang="ts">
  import type { DnsRecord } from "@/lib/dns";
  import { downloadText, zoneFile } from "@/lib/dns";
  import Button from "@/svelte/components/ui/Button.svelte";
  let { hostname, records }: { hostname: string; records: DnsRecord[] } = $props();
</script>

<div class="flex flex-wrap items-center gap-3">
  <Button type="button" onclick={() => downloadText(`${hostname}.zone.txt`, zoneFile(records))}>
    Download zone file
  </Button><span class="text-[0.75rem] text-[var(--ui-fg-faint)]">
    A BIND zone file. Import it at your DNS host if it accepts zone files, or add the records by hand.
  </span>
</div>

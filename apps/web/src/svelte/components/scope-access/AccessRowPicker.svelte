<script lang="ts">
  import type { ApiScope } from "@/lib/api";
  import { SCOPE_ACCESSES } from "@/lib/api";
  import { LEVEL_LABELS, levelSummary, accessLevel, withAccessLevel, lockedReason } from "./helpers.svelte";
  import type { AccessRow, AccessHolder } from "./helpers.svelte";
  import InfoTip from "@/svelte/components/ui/InfoTip.svelte";
  import Segmented from "@/svelte/components/ui/Segmented.svelte";
  let {
    row,
    scopes,
    onChange,
    holder,
  }: { row: AccessRow; scopes: ApiScope[]; onChange: (scopes: ApiScope[]) => void; holder: AccessHolder } = $props();
  const level = $derived(accessLevel(scopes, row.product));
</script>

<div class="flex flex-col gap-3">
  <div class="flex flex-wrap items-center justify-between gap-3">
    <span class="inline-flex items-center gap-1 text-[0.8125rem] font-medium text-[var(--ui-fg)]">
      {row.label}<InfoTip text={row.hint} />
    </span>
    <div class="ml-auto">
      <Segmented
        aria-label={`${row.label} access`}
        value={level}
        onChange={(next) => onChange(withAccessLevel(scopes, row, next))}
        options={(["none", ...row.accesses] as const).map((option) => {
          const locked = option === "none" ? undefined : lockedReason(row, option, holder);
          const included =
            option !== "none" && level !== "none" && SCOPE_ACCESSES.indexOf(option) < SCOPE_ACCESSES.indexOf(level);
          return {
            value: option,
            label: LEVEL_LABELS[option],
            disabled: locked !== undefined,
            included,
            title: locked,
          };
        })}
      />
    </div>
  </div>
  <p class="-mt-2 text-right text-[0.75rem] text-[var(--ui-fg-faint)]">{levelSummary(row, level)}</p>
</div>

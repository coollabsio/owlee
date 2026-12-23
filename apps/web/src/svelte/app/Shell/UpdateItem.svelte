<script lang="ts">
  import { useUpdateStatus } from "@/svelte/lib/workspace.svelte";
  import Download from "reicon-svelte/icons/Download";

  const query = useUpdateStatus();
  const update = $derived(query.data);
  const label = $derived(`Update to v${update?.latest_version}`);
</script>

{#if !update?.latest_version || !update.release_url}{:else}<a
    href={update.release_url}
    target="_blank"
    rel="noopener noreferrer"
    data-tip={label}
    aria-label={label}
    class="menu-item menu-item-active mb-0.5"
  >
    <Download class="menu-item-icon"></Download><span class="menu-item-label">{label}</span>
  </a>{/if}

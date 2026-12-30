<script lang="ts">
  import { SHORTCUTS } from "@/lib/shortcuts";
  import { GROUPS } from "./helpers.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import ShortcutKeys from "./ShortcutKeys.svelte";
  let { open, onClose }: { open: boolean; onClose: () => void } = $props();
  let query = $state("");

  const needle = $derived(query.trim().toLowerCase());
  const rows = $derived(
    SHORTCUTS.filter(
      (row) =>
        !needle ||
        row.title.toLowerCase().includes(needle) ||
        row.keys.some((keys) => keys.toLowerCase().includes(needle)),
    ),
  );
</script>

<Dialog
  {open}
  title="Keyboard shortcuts"
  onClose={() => {
    query = "";
    onClose();
  }}
>
  <Input
    type="search"
    aria-label="Search shortcuts"
    placeholder="Search shortcuts…"
    value={query}
    oninput={(event) => (query = event.currentTarget.value)}
    class="shortcut-help-search"
  />
  {#if rows.length === 0}<p class="shortcut-help-empty">
      No shortcut matches “{query.trim()}”.
    </p>
  {/if}
  {#each GROUPS as group}{const groupRows = $derived(rows.filter((row) => row.group === group))}{#if groupRows.length > 0}
      <section role="group" aria-label={group} class="shortcut-help-group">
        <h3>{group}</h3>
        <ul>
          {#each groupRows as row}
            <li>
              <span class="truncate">{row.title}</span><span class="shortcut-help-keys">
                {#each row.keys as keys}{#key keys}<ShortcutKeys {keys} />{/key}{/each}
              </span>
            </li>
          {/each}
        </ul>
      </section>
    {/if}
  {/each}
</Dialog>

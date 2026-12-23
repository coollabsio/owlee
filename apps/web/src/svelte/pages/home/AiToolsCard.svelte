<script lang="ts">
  import Key from "reicon-svelte/icons/Key";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
</script>

<LayerCard>
  <div class="flex flex-col gap-3 p-1 sm:flex-row sm:items-center sm:gap-4">
    <div class="flex min-w-0 flex-1 flex-col gap-3">
      <div class="flex items-center gap-2.5">
        <span
          class="flex size-8 shrink-0 items-center justify-center rounded-md border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] text-[var(--ui-fg)]"
        >
          <Key class="size-4" aria-hidden="true"></Key>
        </span>
        <h2 class="text-[0.875rem] font-medium text-[var(--ui-fg)]">Use Owlee from your AI tools</h2>
      </div>
      <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
        Create an API token to read and triage errors from scripts, or connect Claude Code and Cursor to the Owlee MCP
        server.
      </p>
    </div>
    <a data-route class="button button-highlighted shrink-0 self-start sm:self-center" href="/settings/api">
      Create an API token
    </a>
  </div>
</LayerCard>

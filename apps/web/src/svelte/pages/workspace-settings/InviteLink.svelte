<script lang="ts">
  import type { CreatedInvitation } from "@/lib/api";
  import CopyInput from "@/svelte/components/ui/CopyInput.svelte";
  let { invitation }: { invitation: CreatedInvitation } = $props();
  const url = $derived(new URL(invitation.url, window.location.origin).toString());
</script>

<div class="mt-4">
  <div class="field-label">Invite link for {invitation.email}</div>
  <CopyInput value={url} label="Copy invite link" className="text-[12px]" />
  <p class="mt-1 text-xs text-[var(--ui-fg-faint)]">
    Owlee shows this link once. Send it to them directly if mail is not set up.
  </p>
</div>

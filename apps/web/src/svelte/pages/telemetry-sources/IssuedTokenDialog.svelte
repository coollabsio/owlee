<script lang="ts">
  import { navigate } from "@/svelte/lib/router.svelte";
  import type { Issued } from "./helpers.svelte";
  import { sourcePath } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import TokenFields from "./TokenFields.svelte";
  let { issued, onClose }: { issued: Issued | null; onClose: () => void } = $props();
</script>

<Dialog
  open={issued !== null}
  wide
  title={issued ? `${issued.name} is ready` : "Token"}
  description="Copy this token now. Owlee stores only its hash and cannot show it again."
  {onClose}
>
  {#if issued}
    <TokenFields token={issued.token} />
  {/if}
  {#snippet footer()}
    <Button type="button" onclick={onClose}>Done</Button><Button
      type="button"
      variant="highlighted"
      onclick={() => {
        if (!issued) return;
        // onClose clears `issued`, so read it first.
        const { id, token } = issued;
        onClose();
        navigate(sourcePath(id), { state: { token } });
      }}
    >
      Open setup guide
    </Button>
  {/snippet}
</Dialog>

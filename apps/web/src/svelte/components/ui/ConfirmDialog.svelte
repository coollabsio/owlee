<script lang="ts">
  import type { Snippet } from "svelte";
  import Button from "./Button.svelte";
  import Dialog from "./Dialog.svelte";
  import Spinner from "./Spinner.svelte";
  import ErrorText from "./ErrorText.svelte";
  let {
    open,
    title,
    description,
    confirmLabel = "Delete",
    confirmDisabled,
    danger = true,
    pending,
    error,
    onConfirm,
    onClose,
    children,
  }: {
    open: boolean;
    title: string;
    description?: string;
    confirmLabel?: string;
    confirmDisabled?: boolean;
    danger?: boolean;
    pending?: boolean;
    error?: unknown;
    onConfirm: () => void;
    onClose: () => void;
    children?: Snippet;
  } = $props();
</script>

{#snippet body()}{@render children?.()}<ErrorText {error} />{/snippet}
<Dialog {open} {title} {description} {onClose} className="is-confirm" children={children || error ? body : undefined}>
  {#snippet footer()}
    <Button type="button" data-autofocus onclick={onClose}>Cancel</Button><Button
      type="button"
      variant={danger ? "danger" : "primary"}
      onclick={onConfirm}
      disabled={pending || confirmDisabled}
    >
      {#if pending}
        <Spinner />
      {/if}{confirmLabel}
    </Button>
  {/snippet}
</Dialog>

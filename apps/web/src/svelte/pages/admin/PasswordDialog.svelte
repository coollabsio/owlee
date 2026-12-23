<script lang="ts">
  import { createMutation } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { AdminUser } from "@/lib/api";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let { user, onClose }: { user: AdminUser; onClose: () => void } = $props();
  let password = $state("");

  let fields = $state<Record<string, string>>({});

  const save = createMutation(() => ({
    mutationFn: () =>
      api(`/api/admin/users/${user.id}/password`, { method: "PUT", body: JSON.stringify({ password }) }),
    onSuccess: onClose,
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    save.mutate();
  }
</script>

<Dialog
  open
  title={`Set a password for ${user.display_name}`}
  description="They are signed out everywhere. Share the new password with them."
  {onClose}
>
  <form class="space-y-4" onsubmit={submit}>
    <Field label="New password" hint="12+ characters" error={fields.password}>
      <Input
        type="password"
        required
        autocomplete="new-password"
        value={password}
        oninput={(event) => (password = event.currentTarget.value)}
      />
    </Field><ErrorText error={Object.keys(fields).length ? null : save.error} />
    <div class="flex justify-end gap-2">
      <Button type="button" onclick={onClose}>Cancel</Button><Button
        type="submit"
        variant="primary"
        disabled={save.isPending}
      >
        {#if save.isPending}
          <Spinner />Saving…{:else}{"Set password"}{/if}
      </Button>
    </div>
  </form>
</Dialog>

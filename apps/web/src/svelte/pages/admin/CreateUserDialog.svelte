<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { AdminUser } from "@/lib/api";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let { onClose }: { onClose: () => void } = $props();
  const client = useQueryClient();
  let displayName = $state("");

  let email = $state("");

  let password = $state("");

  let fields = $state<Record<string, string>>({});

  const create = createMutation(() => ({
    mutationFn: () =>
      api<AdminUser>("/api/admin/users", {
        method: "POST",
        body: JSON.stringify({ email, password, display_name: displayName }),
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ["admin-users"] });
      onClose();
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    create.mutate();
  }
</script>

<Dialog
  open
  title="Create user"
  description="New accounts are members. Share the password with them. They can change it in Account settings."
  {onClose}
>
  <form class="space-y-4" onsubmit={submit}>
    <Field label="Name" hint="optional" error={fields.display_name}>
      <Input
        value={displayName}
        oninput={(event) => (displayName = event.currentTarget.value)}
        placeholder="Andras Bacsai"
      />
    </Field><Field label="Email" error={fields.email}>
      <Input
        type="email"
        required
        value={email}
        oninput={(event) => (email = event.currentTarget.value)}
        placeholder="you@coollabs.io"
      />
    </Field><Field label="Password" hint="12+ characters" error={fields.password}>
      <Input
        type="password"
        required
        autocomplete="new-password"
        value={password}
        oninput={(event) => (password = event.currentTarget.value)}
      />
    </Field><ErrorText error={Object.keys(fields).length ? null : create.error} />
    <div class="flex justify-end gap-2">
      <Button type="button" onclick={onClose}>Cancel</Button><Button
        type="submit"
        variant="primary"
        disabled={create.isPending}
      >
        {#if create.isPending}
          <Spinner />Creating…{:else}{"Create user"}{/if}
      </Button>
    </div>
  </form>
</Dialog>

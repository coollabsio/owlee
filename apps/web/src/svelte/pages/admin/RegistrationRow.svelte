<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { InstanceSettings } from "@/lib/api";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Switch from "@/svelte/components/ui/Switch.svelte";
  let {
    root,
    signupOpen,
    settings,
    error,
  }: {
    root: boolean;
    /** From `/api/meta`, for an admin who cannot read the instance settings. */
    signupOpen?: boolean;
    settings?: InstanceSettings;
    error: unknown;
  } = $props();
  const client = useQueryClient();
  const mutation = createMutation(() => ({
    mutationFn: (open: boolean) =>
      api<InstanceSettings>("/api/admin/settings/registration", {
        method: "PUT",
        body: JSON.stringify({ open }),
      }),
    onSuccess: (data) => {
      client.setQueryData(["instance-settings"], data);
      void client.invalidateQueries({ queryKey: ["meta"] });
    },
  }));
  const open = $derived(root ? (settings?.registration_open ?? false) : (signupOpen ?? false));
  const ready = $derived(settings?.smtp_ready ?? false);
  const disabled = $derived(!root || mutation.isPending || !settings || (!ready && !open));
  const help = $derived(
    !root
      ? "Only the root user can change this."
      : error
        ? "Instance settings could not be loaded."
        : ready
          ? "On: anyone can create an account. Off: people join only by invitation."
          : "Set up a mail server in Email first. Registration stays closed until this instance can send mail.",
  );
</script>

<div class="flex items-center gap-4">
  <div class="min-w-0 flex-1">
    <div class="text-[0.8125rem] font-medium text-[var(--ui-fg)]">Open registration</div>
    <p class="mt-0.5 text-xs text-[var(--ui-fg-faint)]">{help}</p>
    <ErrorText error={mutation.error} />
  </div>
  <Switch
    aria-label="Open registration"
    checked={open}
    {disabled}
    onCheckedChange={(checked) => mutation.mutate(checked)}
  />
</div>

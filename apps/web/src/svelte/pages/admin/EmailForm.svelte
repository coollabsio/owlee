<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { InstanceSettings } from "@/lib/api";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let { settings }: { settings?: InstanceSettings } = $props();
  const client = useQueryClient();
  let host = $state(untrack(() => settings?.smtp?.host ?? ""));

  let port = $state(untrack(() => (settings?.smtp ? String(settings.smtp.port) : "587")));

  let username = $state(untrack(() => settings?.smtp?.username ?? ""));

  let password = $state("");

  let from = $state(untrack(() => settings?.smtp?.from ?? ""));

  let fields = $state<Record<string, string>>({});

  let clearing = $state(false);

  const save = createMutation(() => ({
    mutationFn: () =>
      api<InstanceSettings>("/api/admin/settings/smtp", {
        method: "PUT",
        body: JSON.stringify({
          host,
          port: Number(port),
          username,
          password: password.trim() ? password : null,
          from,
        }),
      }),
    onSuccess: (data) => {
      client.setQueryData(["instance-settings"], data);
      password = "";
      fields = {};
      void client.invalidateQueries({ queryKey: ["meta"] });
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  const clear = createMutation(() => ({
    mutationFn: () => api<InstanceSettings>("/api/admin/settings/smtp", { method: "DELETE" }),
    onSuccess: (data) => {
      client.setQueryData(["instance-settings"], data);
      password = "";
      clearing = false;
      void client.invalidateQueries({ queryKey: ["meta"] });
    },
  }));
  const source = $derived(settings?.smtp?.source);
  function submit(event: Event) {
    event.preventDefault();
    save.mutate();
  }
</script>

<LayerCard title="Mail server" info="Registration can open only after a mail server is available.">
  <form class="space-y-3" onsubmit={submit}>
    {#if source === "environment"}<p class="text-xs text-[var(--ui-fg-faint)]">
        A mail server is set from the environment. Saving stores one for this instance and uses it instead. Clearing the
        saved server closes registration.
      </p>
    {:else}<p class="text-xs text-[var(--ui-fg-faint)]">
        Saved here, or with OWLEE_SMTP_HOST and OWLEE_SMTP_FROM. Clearing the saved server closes registration.
      </p>
    {/if}
    <div class="grid gap-3 sm:grid-cols-2">
      <Field label="Host" error={fields.host}>
        <Input
          value={host}
          oninput={(event) => (host = event.currentTarget.value)}
          placeholder="smtp.example.com"
          required
        />
      </Field><Field label="Port" error={fields.port}>
        <Input value={port} oninput={(event) => (port = event.currentTarget.value)} inputmode="numeric" required />
      </Field><Field label="Username" hint="optional" error={fields.username}>
        <Input value={username} oninput={(event) => (username = event.currentTarget.value)} autocomplete="off" />
      </Field><Field
        label="Password"
        hint={settings?.smtp?.has_password ? "leave blank to keep" : "optional"}
        error={fields.password}
      >
        <Input
          type="password"
          value={password}
          oninput={(event) => (password = event.currentTarget.value)}
          autocomplete="new-password"
        />
      </Field>
    </div>
    <Field label="From" error={fields.from}>
      <Input
        type="email"
        value={from}
        oninput={(event) => (from = event.currentTarget.value)}
        placeholder="status@example.com"
        required
      />
    </Field><ErrorText error={save.error} />
    <div class="flex justify-end gap-2 pt-1">
      {#if source === "saved" || settings?.registration_open}
        <Button type="button" disabled={clear.isPending} onclick={() => (clearing = true)}>Clear</Button>
      {/if}
      <Button type="submit" variant="primary" disabled={save.isPending}>
        {#if save.isPending}
          <Spinner />Saving…{:else}{"Save mail server"}{/if}
      </Button>
    </div>
  </form>
  <ConfirmDialog
    open={clearing}
    title="Delete mail server settings?"
    description={`The saved server${settings?.smtp?.host ? ` ${settings.smtp.host}` : ""} and its password are deleted. Owlee cannot send email until a mail server is configured again.`}
    pending={clear.isPending}
    error={clear.error}
    onConfirm={() => clear.mutate()}
    onClose={() => {
      clearing = false;
      clear.reset();
    }}
  />
</LayerCard>

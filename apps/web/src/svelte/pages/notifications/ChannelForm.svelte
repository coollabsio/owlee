<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { Channel, Monitor } from "@/lib/api";
  import { useListScope } from "@/svelte/lib/workspace.svelte";
  import { providerLabel } from "@/lib/utils";
  import { providers, keepMonitors } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import Switch from "@/svelte/components/ui/Switch.svelte";
  let { channel, onDone }: { channel?: Channel; onDone: () => void } = $props();
  const client = useQueryClient();
  const workspaceWide = $derived(useListScope({ allProjects: true }));
  const monitors = createQuery(() => ({
    queryKey: workspaceWide.key("monitors"),
    queryFn: () => api<Monitor[]>(workspaceWide.path("/api/monitors")),
  }));
  let name = $state(untrack(() => channel?.name ?? ""));

  let provider = $state<(typeof providers)[number]>(untrack(() => channel?.provider ?? "email"));
  function setProvider(next: typeof provider) {
    provider = next;
    // Telegram and ntfy tokens differ; a blank token keeps the saved one.
    token = "";
  }
  let target = $state(untrack(() => channel?.config.to ?? ""));

  let secret = $state("");

  let token = $state("");

  let chatId = $state(untrack(() => channel?.config.chat_id ?? ""));

  let threadId = $state(untrack(() => channel?.config.thread_id ?? ""));

  let serverUrl = $state(untrack(() => channel?.config.server_url ?? "https://ntfy.sh"));

  let topic = $state(untrack(() => channel?.config.topic ?? ""));

  const initialMonitors = $derived(channel?.monitor_ids ?? []);
  let monitorId = $state(untrack(() => (initialMonitors.length > 1 ? keepMonitors : (initialMonitors[0] ?? ""))));
  function setMonitorId(next: typeof monitorId) {
    monitorId = next;
  }
  let enabled = $state(untrack(() => channel?.enabled ?? true));
  function setEnabled(next: typeof enabled) {
    enabled = next;
  }
  let errorIssues = $state(untrack(() => channel?.error_issues ?? true));
  function setErrorIssues(next: typeof errorIssues) {
    errorIssues = next;
  }
  let fields = $state<Record<string, string>>({});

  const saved = $derived(
    channel && channel.provider === provider && !channel.config.unreadable ? channel.config : undefined,
  );
  const keepsUrl = $derived(provider !== "email" && saved?.url_preview !== undefined);
  const keepsToken = $derived(saved?.has_token === true);
  // ntfy keeps the saved token only for the server it was saved for.
  const keepsNtfyToken = $derived(keepsToken && serverUrl.trim().replace(/\/+$/, "") === saved?.server_url);
  const save = createMutation(() => ({
    mutationFn: () =>
      api<Channel>(channel ? `/api/notifications/${channel.id}` : "/api/notifications", {
        method: channel ? "PUT" : "POST",
        body: JSON.stringify({
          name,
          provider,
          config:
            provider === "email"
              ? { to: target }
              : provider === "telegram"
                ? { token, chat_id: chatId, thread_id: threadId }
                : provider === "ntfy"
                  ? { server_url: serverUrl, topic, token }
                  : { url: target, secret },
          monitor_ids: monitorId === keepMonitors ? initialMonitors : monitorId ? [monitorId] : [],
          enabled,
          error_issues: errorIssues,
        }),
      }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["notifications"] });
      onDone();
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    save.mutate();
  }
</script>

<form class="space-y-3" onsubmit={submit}>
  <Field label="Name" error={fields.name}>
    <Input value={name} oninput={(event) => (name = event.currentTarget.value)} required />
  </Field><Field label="Provider" error={fields.provider}>
    <Select
      value={provider}
      options={providers.map((item) => ({ value: item, label: providerLabel[item] }))}
      onChange={setProvider}
      aria-label="Provider"
    />
  </Field>
  {#if provider === "telegram"}
    <Field
      label="Bot token"
      hint={keepsToken ? "Leave blank to keep the saved token" : "From @BotFather"}
      error={fields.config}
    >
      <Input
        type="password"
        autocomplete="new-password"
        value={token}
        oninput={(event) => (token = event.currentTarget.value)}
        placeholder="123456:ABC-DEF…"
        required={!keepsToken}
      />
    </Field><Field label="Chat ID" hint="Negative for groups, or @channel">
      <Input
        value={chatId}
        oninput={(event) => (chatId = event.currentTarget.value)}
        placeholder="-1001234567890"
        required
      />
    </Field><Field label="Message thread ID" hint="optional, for a forum topic">
      <Input value={threadId} oninput={(event) => (threadId = event.currentTarget.value)} inputmode="numeric" />
    </Field>
  {:else if provider === "ntfy"}
    <Field label="Server URL" hint="ntfy.sh or your own server" error={fields.config}>
      <Input
        value={serverUrl}
        oninput={(event) => (serverUrl = event.currentTarget.value)}
        placeholder="https://ntfy.sh"
        required
      />
    </Field><Field label="Topic">
      <Input value={topic} oninput={(event) => (topic = event.currentTarget.value)} placeholder="owlee-alerts" required />
    </Field><Field label="Access token" hint={keepsNtfyToken ? "Leave blank to keep the saved token" : "optional"}>
      <Input
        type="password"
        autocomplete="new-password"
        value={token}
        oninput={(event) => (token = event.currentTarget.value)}
        placeholder="tk_…"
      />
    </Field>
  {:else}
    <Field
      label={provider === "email" ? "Recipient" : "Webhook URL"}
      hint={keepsUrl ? "Leave blank to keep the saved URL" : undefined}
      error={fields.config}
    >
      <Input
        value={target}
        oninput={(event) => (target = event.currentTarget.value)}
        placeholder={provider === "email" ? "ops@coollabs.io" : (saved?.url_preview ?? "https://")}
        required={!keepsUrl}
      />
    </Field>
  {/if}
  {#if provider === "webhook"}
    <Field label="Signing secret" hint={saved?.has_secret ? "Leave blank to keep the saved secret" : "optional"}>
      <Input
        type="password"
        autocomplete="new-password"
        value={secret}
        oninput={(event) => (secret = event.currentTarget.value)}
      />
    </Field>
  {/if}
  <Field label="Monitor">
    <Select
      value={monitorId}
      options={[
        { value: "", label: "All monitors" },
        ...(initialMonitors.length > 1
          ? [{ value: keepMonitors, label: `Keep current ${initialMonitors.length} monitors` }]
          : []),
        ...(monitors.data ?? []).map((monitor) => ({ value: monitor.id, label: monitor.name })),
      ]}
      onChange={setMonitorId}
      aria-label="Monitor"
    />
  </Field>
  <div class="flex items-center justify-between">
    <span class="text-[0.8125rem] text-[var(--ui-fg)]">New and regressed error issues</span><Switch
      checked={errorIssues}
      onCheckedChange={setErrorIssues}
      aria-label="New and regressed error issues"
    />
  </div>
  {#if channel}
    <div class="flex items-center justify-between">
      <span class="text-[0.8125rem] text-[var(--ui-fg)]">Enabled</span><Switch
        checked={enabled}
        onCheckedChange={setEnabled}
        aria-label="Enabled"
      />
    </div>
  {/if}
  <ErrorText error={save.error} />
  <div class="flex justify-end pt-1">
    <Button type="submit" variant="primary" disabled={save.isPending}>
      {#if save.isPending}
        <Spinner />Saving…{:else}{channel ? "Save" : "Add channel"}{/if}
    </Button>
  </div>
</form>

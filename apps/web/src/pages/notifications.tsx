import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { type Column, DataTable } from "@/components/data-table";
import { Button, ConfirmDialog, Dialog, ErrorText, Field, FilterChips, FilterValue, Input, LayerCard, PageHeader, RowActions, Select, Spinner, StatusBadge, Switch } from "@/components/ui";
import { ApiError, api, type Channel, type Delivery, type Monitor } from "@/lib/api";
import { useCanEdit } from "@/lib/me";
import { useListScope } from "@/lib/workspace";
import { formatTime, providerLabel } from "@/lib/utils";

const providers = ["email", "webhook", "slack", "discord", "telegram", "ntfy"] as const;

export function NotificationsPage() {
  if (!useCanEdit()) {
    return (
      <div className="flex flex-col gap-6">
        <PageHeader title="Notifications" description="Only an admin can view notification channels." />
      </div>
    );
  }
  return <NotificationChannels />;
}

function NotificationChannels() {
  const client = useQueryClient();
  const query = useQuery({ queryKey: ["notifications"], queryFn: () => api<Channel[]>("/api/notifications") });
  const [open, setOpen] = useState(false);
  const [editing, setEditing] = useState<Channel | null>(null);
  const [deleting, setDeleting] = useState<Channel | null>(null);
  const [providerFilter, setProviderFilter] = useState<Channel["provider"] | null>(null);
  const test = useMutation({
    mutationFn: (id: string) => api<Channel>(`/api/notifications/${id}/test`, { method: "POST" }),
    onSuccess: () => client.invalidateQueries({ queryKey: ["notifications"] }),
  });
  const remove = useMutation({
    mutationFn: (id: string) => api(`/api/notifications/${id}`, { method: "DELETE" }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["notifications"] });
      setDeleting(null);
    },
  });

  const all = query.data ?? [];
  const channels = all.filter((channel) => !providerFilter || channel.provider === providerFilter);
  const columns: Column<Channel>[] = [
    {
      key: "name",
      header: "Channel",
      sort: (channel) => channel.name,
      cellClassName: "max-w-[20rem]",
      cell: (channel) => (
        <>
          <div className="font-medium text-[var(--ui-fg)]">{channel.name}</div>
          <div className="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">
            <FilterValue active={providerFilter === channel.provider} label={providerLabel[channel.provider]} onToggle={() => setProviderFilter(providerFilter === channel.provider ? null : channel.provider)}>
              {providerLabel[channel.provider]}
            </FilterValue>{" "}
            · {channel.config.unreadable ? "Settings unreadable, edit to re-enter" : channel.config.to || channel.config.url_preview || (channel.config.chat_id && `chat ${channel.config.chat_id}`) || (channel.config.topic && `${channel.config.server_url}/${channel.config.topic}`)}
          </div>
        </>
      ),
    },
    {
      key: "scope",
      header: "Scope",
      className: "hidden md:table-cell",
      cellClassName: "whitespace-nowrap",
      sort: (channel) => channel.monitor_ids.length,
      cell: (channel) => (
        <>
          {channel.monitor_ids.length === 0 ? "All monitors" : `${channel.monitor_ids.length} monitors`}
          {channel.error_issues ? <div className="text-[0.6875rem] text-[var(--ui-fg-faint)]">and error issues</div> : null}
        </>
      ),
    },
    {
      key: "delivery",
      header: "Last delivery",
      className: "hidden xl:table-cell",
      cellClassName: "max-w-[16rem]",
      sort: (channel) => (channel.deliveries[0] ? Date.parse(channel.deliveries[0].created_at) : null),
      cell: (channel) => {
        const last = channel.deliveries[0];
        if (!last) return "-";
        return (
          <>
            <div className="truncate">{deliveryStatus(last)} · {last.event}</div>
            <div className="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">
              {formatTime(last.created_at)}
              {last.attempts > 1 ? ` · ${last.attempts} attempts` : ""}
              {last.error ? ` · ${last.error}` : ""}
            </div>
          </>
        );
      },
    },
    {
      key: "status",
      header: "Status",
      sort: (channel) => (channel.enabled ? "Enabled" : "Off"),
      cell: (channel) => <StatusBadge tone={channel.enabled ? "success" : "neutral"}>{channel.enabled ? "Enabled" : "Off"}</StatusBadge>,
    },
    {
      key: "actions",
      header: "Actions",
      className: "text-right",
      cell: (channel) => (
        <RowActions
          label={channel.name}
          actions={[
            { label: "Edit", onSelect: () => setEditing(channel) },
            { label: "Send test", onSelect: () => test.mutate(channel.id), disabled: test.isPending },
            { label: "Delete", danger: true, onSelect: () => setDeleting(channel) },
          ]}
        />
      ),
    },
  ];

  return (
    <div className="flex flex-col gap-6">
      <PageHeader title="Notifications" info="Email, webhooks, Slack, Discord, Telegram, and ntfy. Slack and Discord use their incoming-webhook URL; Telegram uses a bot token and a chat ID; ntfy uses a server URL and a topic." />
      <ErrorText error={test.error} />
      <LayerCard
        title="Channels"
        description={query.data ? `${all.length} total` : undefined}
        actions={<Button variant="primary" onClick={() => setOpen(true)}>New channel</Button>}
        flush
      >
        {providerFilter ? (
          <div className="border-b border-[var(--ui-divider)] p-2">
            <FilterChips filters={[{ key: "provider", label: `Type: ${providerLabel[providerFilter]}`, onRemove: () => setProviderFilter(null) }]} onClear={() => setProviderFilter(null)} />
          </div>
        ) : null}
        {!query.isLoading && all.length === 0 ? (
          <CardText title="No channels" body="A channel with no monitors attached hears every transition. Link one to narrow it." />
        ) : !query.isLoading && channels.length === 0 ? (
          <CardText title="No matching channels" body="Remove the type filter to see every channel." />
        ) : (
          <DataTable columns={columns} rows={channels} rowKey={(channel) => channel.id} loading={query.isLoading} />
        )}
      </LayerCard>
      <Dialog open={open} title="New channel" description="Alerts fire when a monitor changes state, and for new or regressed error issues." onClose={() => setOpen(false)}>
        {open ? <ChannelForm onDone={() => setOpen(false)} /> : null}
      </Dialog>
      <Dialog open={editing !== null} title="Edit channel" description={editing?.name} onClose={() => setEditing(null)}>
        {editing ? <ChannelForm key={editing.id} channel={editing} onDone={() => setEditing(null)} /> : null}
      </Dialog>
      <ConfirmDialog
        open={deleting !== null}
        title="Delete notification channel?"
        description={`${deleting?.name ?? "This channel"} will stop sending alerts and its delivery history will be deleted.`}
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => deleting && remove.mutate(deleting.id)}
        onClose={() => {
          setDeleting(null);
          remove.reset();
        }}
      />
    </div>
  );
}

const keepMonitors = "__keep";

function ChannelForm({ channel, onDone }: { channel?: Channel; onDone: () => void }) {
  const client = useQueryClient();
  const workspaceWide = useListScope({ allProjects: true });
  const monitors = useQuery({ queryKey: workspaceWide.key("monitors"), queryFn: () => api<Monitor[]>(workspaceWide.path("/api/monitors")) });
  const [name, setName] = useState(channel?.name ?? "");
  const [provider, setProvider] = useState<(typeof providers)[number]>(channel?.provider ?? "email");
  const [target, setTarget] = useState(channel?.config.to ?? "");
  const [secret, setSecret] = useState("");
  const [token, setToken] = useState("");
  const [chatId, setChatId] = useState(channel?.config.chat_id ?? "");
  const [threadId, setThreadId] = useState(channel?.config.thread_id ?? "");
  const [serverUrl, setServerUrl] = useState(channel?.config.server_url ?? "https://ntfy.sh");
  const [topic, setTopic] = useState(channel?.config.topic ?? "");
  // The form picks one monitor. Keep a wider set made through the API until the user picks another.
  const initialMonitors = channel?.monitor_ids ?? [];
  const [monitorId, setMonitorId] = useState(initialMonitors.length > 1 ? keepMonitors : (initialMonitors[0] ?? ""));
  const [enabled, setEnabled] = useState(channel?.enabled ?? true);
  const [errorIssues, setErrorIssues] = useState(channel?.error_issues ?? true);
  const [fields, setFields] = useState<Record<string, string>>({});
  // A blank URL or secret keeps the saved one while the provider stays the same.
  const saved = channel && channel.provider === provider && !channel.config.unreadable ? channel.config : undefined;
  const keepsUrl = provider !== "email" && saved?.url_preview !== undefined;
  const keepsToken = saved?.has_token === true;
  // ntfy keeps the saved token only for the server it was saved for.
  const keepsNtfyToken = keepsToken && serverUrl.trim().replace(/\/+$/, "") === saved?.server_url;
  const save = useMutation({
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
    onError: (error) => setFields(error instanceof ApiError ? error.fields ?? {} : {}),
  });

  function submit(event: FormEvent) {
    event.preventDefault();
    setFields({});
    save.mutate();
  }

  return (
    <form className="space-y-3" onSubmit={submit}>
      <Field label="Name" error={fields.name}><Input value={name} onChange={(event) => setName(event.target.value)} required /></Field>
      <Field label="Provider" error={fields.provider}>
        <Select value={provider} options={providers.map((item) => ({ value: item, label: providerLabel[item] }))} onChange={(next) => {
          setProvider(next);
          // Telegram and ntfy tokens differ; a blank token keeps the saved one.
          setToken("");
        }} aria-label="Provider" />
      </Field>
      {provider === "telegram" ? (
        <>
          <Field label="Bot token" hint={keepsToken ? "Leave blank to keep the saved token" : "From @BotFather"} error={fields.config}>
            <Input type="password" autoComplete="new-password" value={token} onChange={(event) => setToken(event.target.value)} placeholder="123456:ABC-DEF…" required={!keepsToken} />
          </Field>
          <Field label="Chat ID" hint="Negative for groups, or @channel">
            <Input value={chatId} onChange={(event) => setChatId(event.target.value)} placeholder="-1001234567890" required />
          </Field>
          <Field label="Message thread ID" hint="optional, for a forum topic">
            <Input value={threadId} onChange={(event) => setThreadId(event.target.value)} inputMode="numeric" />
          </Field>
        </>
      ) : provider === "ntfy" ? (
        <>
          <Field label="Server URL" hint="ntfy.sh or your own server" error={fields.config}>
            <Input value={serverUrl} onChange={(event) => setServerUrl(event.target.value)} placeholder="https://ntfy.sh" required />
          </Field>
          <Field label="Topic">
            <Input value={topic} onChange={(event) => setTopic(event.target.value)} placeholder="owlee-alerts" required />
          </Field>
          <Field label="Access token" hint={keepsNtfyToken ? "Leave blank to keep the saved token" : "optional"}>
            <Input type="password" autoComplete="new-password" value={token} onChange={(event) => setToken(event.target.value)} placeholder="tk_…" />
          </Field>
        </>
      ) : (
        <Field
          label={provider === "email" ? "Recipient" : "Webhook URL"}
          hint={keepsUrl ? "Leave blank to keep the saved URL" : undefined}
          error={fields.config}
        >
          <Input
            value={target}
            onChange={(event) => setTarget(event.target.value)}
            placeholder={provider === "email" ? "ops@coollabs.io" : (saved?.url_preview ?? "https://")}
            required={!keepsUrl}
          />
        </Field>
      )}
      {provider === "webhook" ? (
        <Field label="Signing secret" hint={saved?.has_secret ? "Leave blank to keep the saved secret" : "optional"}>
          <Input type="password" autoComplete="new-password" value={secret} onChange={(event) => setSecret(event.target.value)} />
        </Field>
      ) : null}
      <Field label="Monitor">
        <Select
          value={monitorId}
          options={[
            { value: "", label: "All monitors" },
            ...(initialMonitors.length > 1 ? [{ value: keepMonitors, label: `Keep current ${initialMonitors.length} monitors` }] : []),
            ...(monitors.data ?? []).map((monitor) => ({ value: monitor.id, label: monitor.name })),
          ]}
          onChange={setMonitorId}
          aria-label="Monitor"
        />
      </Field>
      <div className="flex items-center justify-between">
        <span className="text-[0.8125rem] text-[var(--ui-fg)]">New and regressed error issues</span>
        <Switch checked={errorIssues} onCheckedChange={setErrorIssues} aria-label="New and regressed error issues" />
      </div>
      {channel ? (
        <div className="flex items-center justify-between">
          <span className="text-[0.8125rem] text-[var(--ui-fg)]">Enabled</span>
          <Switch checked={enabled} onCheckedChange={setEnabled} aria-label="Enabled" />
        </div>
      ) : null}
      <ErrorText error={save.error} />
      <div className="flex justify-end pt-1">
        <Button type="submit" variant="primary" disabled={save.isPending}>{save.isPending ? <><Spinner />Saving…</> : channel ? "Save" : "Add channel"}</Button>
      </div>
    </form>
  );
}

function deliveryStatus(delivery: Delivery): string {
  // A pending delivery without an error is mid-attempt; with one, it waits for a retry.
  if (delivery.status === "pending" && delivery.error && delivery.next_attempt_at) return `retry at ${formatTime(delivery.next_attempt_at)}`;
  return delivery.status;
}

function CardText({ title, body }: { title: string; body?: string }) {
  return (
    <div className="flex min-h-32 flex-col items-center justify-center px-4 py-8 text-center">
      <p className="text-[0.875rem] font-medium text-[var(--ui-fg)]">{title}</p>
      {body ? <p className="mx-auto mt-1 max-w-[28rem] text-[0.8125rem] text-[var(--ui-fg-faint)]">{body}</p> : null}
    </div>
  );
}

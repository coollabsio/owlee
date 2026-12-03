import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { Button, ConfirmDialog, Dialog, ErrorText, Field, Input, LayerCard, RowActions, type RowAction, Spinner, StatusBadge, Switch } from "@/components/ui";
import {
  ApiError,
  api,
  type AdminUser,
  type InstanceSettings,
  type Meta,
} from "@/lib/api";
import { useAccess } from "@/lib/me";
import { SettingsView } from "@/components/settings-view";
import { UserAvatar } from "@/components/profile-menu";

function useInstanceSettings(enabled: boolean) {
  return useQuery({
    queryKey: ["instance-settings"],
    queryFn: () => api<InstanceSettings>("/api/admin/settings"),
    enabled,
  });
}

/** The install's own settings. Only the root user changes registration; admins see its state. */
export function AdminGeneralPage() {
  const { root } = useAccess();
  const meta = useQuery({ queryKey: ["meta"], queryFn: () => api<Meta>("/api/meta") });
  const settings = useInstanceSettings(root);
  return (
    <SettingsView title="General" requires="admin">
      <LayerCard title="Registration" description="Who can create an account on this Owlee.">
        <RegistrationRow root={root} signupOpen={meta.data?.signup_open} settings={settings.data} error={settings.error} />
      </LayerCard>
    </SettingsView>
  );
}

export function AdminEmailPage() {
  const settings = useInstanceSettings(useAccess().root);
  return (
    <SettingsView title="Email" requires="root">
      <ErrorText error={settings.error} />
      <EmailCard settings={settings.data} />
    </SettingsView>
  );
}

export function AdminQuotasPage() {
  const settings = useInstanceSettings(useAccess().root);
  return (
    <SettingsView title="Ingest quotas" requires="root">
      <ErrorText error={settings.error} />
      <QuotaCard settings={settings.data} />
    </SettingsView>
  );
}

export function AdminUsersPage() {
  const { admin, root } = useAccess();
  const users = useQuery({
    queryKey: ["admin-users"],
    queryFn: () => api<AdminUser[]>("/api/admin/users"),
    enabled: admin,
  });
  return (
    <SettingsView title="Users" requires="admin">
      <SummaryCards users={users.data} />
      <UsersCard users={users.data} error={users.error} root={root} />
    </SettingsView>
  );
}

const DAY = 24 * 60 * 60 * 1000;

/** A row of labelled numbers; `–` until the value loads. */
function StatGrid({ stats }: { stats: { label: string; value: number | undefined }[] }) {
  return (
    <dl className="grid auto-cols-fr grid-flow-col divide-x divide-[var(--ui-divider)]">
      {stats.map((stat) => (
        <div key={stat.label} className="flex flex-col gap-1 px-4 py-3">
          <dt className="text-xs text-[var(--ui-fg-faint)]">{stat.label}</dt>
          <dd className="text-xl font-semibold text-[var(--ui-fg)] tabular-nums">{stat.value ?? "–"}</dd>
        </div>
      ))}
    </dl>
  );
}

/** Counted from the account list: the number of accounts, then the daily, weekly and monthly active users. */
function SummaryCards({ users }: { users?: AdminUser[] }) {
  const [now] = useState(() => Date.now());
  const count = (keep: (user: AdminUser) => boolean) => users?.filter(keep).length;
  const activeWithin = (days: number) =>
    count((user) => user.last_active_at !== null && now - Date.parse(user.last_active_at) <= days * DAY);
  return (
    <>
      <LayerCard title="Overview" flush>
        <StatGrid
          stats={[
            { label: "Users", value: users?.length },
            { label: "Admins", value: count((user) => user.installation_admin) },
            { label: "Disabled", value: count((user) => user.disabled) },
          ]}
        />
      </LayerCard>
      <LayerCard
        title="Active users"
        description="Accounts that used Owlee while signed in during the last 24 hours, 7 days and 30 days. API tokens do not count."
        flush
      >
        <StatGrid
          stats={[
            { label: "Daily", value: activeWithin(1) },
            { label: "Weekly", value: activeWithin(7) },
            { label: "Monthly", value: activeWithin(30) },
          ]}
        />
      </LayerCard>
    </>
  );
}

function QuotaCard({ settings }: { settings?: InstanceSettings }) {
  const key = settings ? `${settings.error_daily_quota}:${settings.analytics_daily_quota}` : "loading";
  return <QuotaForm key={key} settings={settings} />;
}

function QuotaForm({ settings }: { settings?: InstanceSettings }) {
  const client = useQueryClient();
  const [errorQuota, setErrorQuota] = useState(settings ? String(settings.error_daily_quota) : "10000");
  const [analyticsQuota, setAnalyticsQuota] = useState(settings ? String(settings.analytics_daily_quota) : "100000");
  const [fields, setFields] = useState<Record<string, string>>({});
  const save = useMutation({
    mutationFn: () =>
      api<InstanceSettings>("/api/admin/settings/quotas", {
        method: "PUT",
        body: JSON.stringify({
          error_daily: Number(errorQuota),
          analytics_daily: Number(analyticsQuota),
        }),
      }),
    onSuccess: (data) => {
      client.setQueryData(["instance-settings"], data);
      setErrorQuota(String(data.error_daily_quota));
      setAnalyticsQuota(String(data.analytics_daily_quota));
      setFields({});
    },
    onError: (error) => setFields(error instanceof ApiError ? (error.fields ?? {}) : {}),
  });
  return (
    <LayerCard
      title="Default caps"
      description="A safety valve so a runaway client cannot fill the disk. Each error app and site uses this number unless that app or site sets its own cap. Normal traffic should not reach it."
    >
      <form
        className="grid gap-3 sm:grid-cols-2"
        onSubmit={(event) => {
          event.preventDefault();
          save.mutate();
        }}
      >
        <Field label="Errors per app per day" error={fields.error_daily}>
          <Input
            inputMode="numeric"
            value={errorQuota}
            onChange={(event) => setErrorQuota(event.target.value)}
            required
          />
        </Field>
        <Field label="Analytics events per site per day" error={fields.analytics_daily}>
          <Input
            inputMode="numeric"
            value={analyticsQuota}
            onChange={(event) => setAnalyticsQuota(event.target.value)}
            required
          />
        </Field>
        <div className="sm:col-span-2">
          <Button variant="primary" type="submit" disabled={save.isPending || !settings}>
            Save quotas
          </Button>
          <ErrorText error={save.error} />
        </div>
      </form>
    </LayerCard>
  );
}

function RegistrationRow({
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
}) {
  const client = useQueryClient();
  const mutation = useMutation({
    mutationFn: (open: boolean) =>
      api<InstanceSettings>("/api/admin/settings/registration", {
        method: "PUT",
        body: JSON.stringify({ open }),
      }),
    onSuccess: (data) => {
      client.setQueryData(["instance-settings"], data);
      void client.invalidateQueries({ queryKey: ["meta"] });
    },
  });
  const open = root ? (settings?.registration_open ?? false) : (signupOpen ?? false);
  const ready = settings?.smtp_ready ?? false;
  const disabled = !root || mutation.isPending || !settings || (!ready && !open);
  const help = !root
    ? "Only the root user can change this."
    : error
      ? "Instance settings could not be loaded."
      : ready
        ? "On: anyone can create an account. Off: people join only by invitation."
        : "Set up a mail server in Email first. Registration stays closed until this instance can send mail.";
  return (
    <div className="flex items-center gap-4">
      <div className="min-w-0 flex-1">
        <div className="text-[0.8125rem] font-medium text-[var(--ui-fg)]">Open registration</div>
        <p className="mt-0.5 text-xs text-[var(--ui-fg-faint)]">{help}</p>
        <ErrorText error={mutation.error} />
      </div>
      <Switch aria-label="Open registration" checked={open} disabled={disabled} onCheckedChange={(checked) => mutation.mutate(checked)} />
    </div>
  );
}

function EmailCard({ settings }: { settings?: InstanceSettings }) {
  const smtpKey = settings?.smtp ? `${settings.smtp.source}:${settings.smtp.host}:${settings.smtp.port}:${settings.smtp.from}` : "none";
  return <EmailForm key={smtpKey} settings={settings} />;
}

function EmailForm({ settings }: { settings?: InstanceSettings }) {
  const client = useQueryClient();
  const [host, setHost] = useState(settings?.smtp?.host ?? "");
  const [port, setPort] = useState(settings?.smtp ? String(settings.smtp.port) : "587");
  const [username, setUsername] = useState(settings?.smtp?.username ?? "");
  const [password, setPassword] = useState("");
  const [from, setFrom] = useState(settings?.smtp?.from ?? "");
  const [fields, setFields] = useState<Record<string, string>>({});
  const [clearing, setClearing] = useState(false);
  const save = useMutation({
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
      setPassword("");
      setFields({});
      void client.invalidateQueries({ queryKey: ["meta"] });
    },
    onError: (error) => setFields(error instanceof ApiError ? (error.fields ?? {}) : {}),
  });
  const clear = useMutation({
    mutationFn: () => api<InstanceSettings>("/api/admin/settings/smtp", { method: "DELETE" }),
    onSuccess: (data) => {
      client.setQueryData(["instance-settings"], data);
      setPassword("");
      setClearing(false);
      void client.invalidateQueries({ queryKey: ["meta"] });
    },
  });
  const source = settings?.smtp?.source;
  function submit(event: FormEvent) {
    event.preventDefault();
    save.mutate();
  }
  return (
    <LayerCard
      title="Mail server"
      description="Registration can open only after a mail server is available."
    >
      <form className="space-y-3" onSubmit={submit}>
        {source === "environment" ? (
          <p className="text-xs text-[var(--ui-fg-faint)]">
            A mail server is set from the environment. Saving stores one for this instance and uses it instead. Clearing the saved server closes registration.
          </p>
        ) : (
          <p className="text-xs text-[var(--ui-fg-faint)]">
            Saved here, or with OWLEE_SMTP_HOST and OWLEE_SMTP_FROM. Clearing the saved server closes registration.
          </p>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Host" error={fields.host}>
            <Input value={host} onChange={(event) => setHost(event.target.value)} placeholder="smtp.example.com" required />
          </Field>
          <Field label="Port" error={fields.port}>
            <Input value={port} onChange={(event) => setPort(event.target.value)} inputMode="numeric" required />
          </Field>
          <Field label="Username" hint="optional" error={fields.username}>
            <Input value={username} onChange={(event) => setUsername(event.target.value)} autoComplete="off" />
          </Field>
          <Field label="Password" hint={settings?.smtp?.has_password ? "leave blank to keep" : "optional"} error={fields.password}>
            <Input type="password" value={password} onChange={(event) => setPassword(event.target.value)} autoComplete="new-password" />
          </Field>
        </div>
        <Field label="From" error={fields.from}>
          <Input type="email" value={from} onChange={(event) => setFrom(event.target.value)} placeholder="status@example.com" required />
        </Field>
        <ErrorText error={save.error} />
        <div className="flex justify-end gap-2 pt-1">
          {source === "saved" || settings?.registration_open ? (
            <Button type="button" disabled={clear.isPending} onClick={() => setClearing(true)}>
              Clear
            </Button>
          ) : null}
          <Button type="submit" variant="primary" disabled={save.isPending}>
            {save.isPending ? <><Spinner />Saving…</> : "Save mail server"}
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
          setClearing(false);
          clear.reset();
        }}
      />
    </LayerCard>
  );
}

type UserAction = { kind: "demote" | "disable" | "delete" | "password"; user: AdminUser };

function UsersCard({
  users,
  error,
  root,
}: {
  users?: AdminUser[];
  error: unknown;
  /** Only the root user changes installation admins. Admins manage members. */
  root: boolean;
}) {
  const client = useQueryClient();
  const [creating, setCreating] = useState(false);
  const [query, setQuery] = useState("");
  const [pending, setPending] = useState<UserAction | null>(null);
  const change = useMutation({
    mutationFn: ({ path, method, body }: { path: string; method: "PUT" | "DELETE"; body?: unknown }) =>
      api(`/api/admin/users/${path}`, { method, body: body === undefined ? undefined : JSON.stringify(body) }),
    onSuccess: () => {
      setPending(null);
      void client.invalidateQueries({ queryKey: ["admin-users"] });
    },
  });
  const close = () => {
    setPending(null);
    change.reset();
  };
  const name = pending?.user.display_name ?? "This user";

  function actions(user: AdminUser): RowAction[] {
    const list: RowAction[] = [];
    if (root) {
      list.push(
        user.installation_admin
          ? { label: "Remove admin", onSelect: () => setPending({ kind: "demote", user }) }
          : { label: "Make admin", onSelect: () => change.mutate({ path: `${user.id}/admin`, method: "PUT", body: { admin: true } }) },
      );
    }
    list.push({ label: "Set password", onSelect: () => setPending({ kind: "password", user }) });
    list.push(
      user.disabled
        ? { label: "Enable", onSelect: () => change.mutate({ path: `${user.id}/disabled`, method: "PUT", body: { disabled: false } }) }
        : { label: "Disable", danger: true, onSelect: () => setPending({ kind: "disable", user }) },
    );
    list.push({ label: "Delete", danger: true, onSelect: () => setPending({ kind: "delete", user }) });
    return list.map((action) => ({ ...action, disabled: change.isPending }));
  }

  const search = query.trim().toLowerCase();
  const shown = (users ?? []).filter(
    (user) => !search || user.display_name.toLowerCase().includes(search) || user.email.toLowerCase().includes(search),
  );

  return (
    <LayerCard
      title="Accounts"
      description="The root user is created at setup and cannot be changed. Admins manage members. Only the root user can make, remove, or change an installation admin."
      actions={
        <span className="flex items-center gap-2">
          <Input
            type="search"
            aria-label="Search users"
            placeholder="Search by name or email…"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            className="w-56 max-sm:w-36"
          />
          <Button type="button" size="sm" variant="primary" onClick={() => setCreating(true)}>
            Create user
          </Button>
        </span>
      }
      flush
    >
      {error || (!pending && change.error) ? (
        <div className="px-4 pt-3"><ErrorText error={error || change.error} /></div>
      ) : null}
      {search && users && shown.length === 0 ? (
        <p className="px-4 py-3 text-[0.8125rem] text-[var(--ui-fg-faint)]">No user matches "{query.trim()}".</p>
      ) : null}
      <ul className="divide-y divide-[var(--ui-divider)]">
        {shown.map((user) => (
          <li key={user.id} className="flex items-center gap-3 px-4 py-2.5">
            <UserAvatar id={user.id} name={user.display_name || user.email} />
            <div className="min-w-0 flex-1">
              <div className="flex min-w-0 items-center gap-2">
                <span className="truncate text-[0.8125rem] font-medium text-[var(--ui-fg)]">{user.display_name}</span>
                {user.root ? <StatusBadge tone="info">Root</StatusBadge> : user.installation_admin ? <StatusBadge>Admin</StatusBadge> : null}
                {user.disabled ? <StatusBadge tone="warning">Disabled</StatusBadge> : null}
              </div>
              <div className="truncate text-xs text-[var(--ui-fg-faint)]">{user.email}</div>
            </div>
            <span className="shrink-0 text-xs text-[var(--ui-fg-faint)] tabular-nums max-[899px]:hidden">
              {user.workspace_count} {user.workspace_count === 1 ? "workspace" : "workspaces"} ·{" "}
              {user.last_active_at ? `Active ${new Date(user.last_active_at).toLocaleDateString()}` : "Never signed in"}
            </span>
            <span className="flex w-8 shrink-0 justify-end">
              {!user.root && (root || !user.installation_admin) ? (
                <RowActions label={user.display_name} actions={actions(user)} />
              ) : null}
            </span>
          </li>
        ))}
      </ul>
      <ConfirmDialog
        open={pending?.kind === "demote"}
        title="Remove admin?"
        description={`${name} loses installation admin access. The root user can make them an admin again.`}
        confirmLabel="Remove admin"
        pending={change.isPending}
        error={change.error}
        onConfirm={() => pending && change.mutate({ path: `${pending.user.id}/admin`, method: "PUT", body: { admin: false } })}
        onClose={close}
      />
      <ConfirmDialog
        open={pending?.kind === "disable"}
        title={`Disable ${name}?`}
        description="They are signed out everywhere and cannot sign in until an admin enables the account. Their data and workspace memberships stay."
        confirmLabel="Disable"
        pending={change.isPending}
        error={change.error}
        onConfirm={() => pending && change.mutate({ path: `${pending.user.id}/disabled`, method: "PUT", body: { disabled: true } })}
        onClose={close}
      />
      <ConfirmDialog
        open={pending?.kind === "delete"}
        title={`Delete ${name}?`}
        description="The account, its sessions, its workspace memberships, and the invitations it sent are deleted. This cannot be undone. An account that owns a workspace cannot be deleted. Disable it instead."
        confirmLabel="Delete account"
        pending={change.isPending}
        error={change.error}
        onConfirm={() => pending && change.mutate({ path: pending.user.id, method: "DELETE" })}
        onClose={close}
      />
      {pending?.kind === "password" ? <PasswordDialog user={pending.user} onClose={close} /> : null}
      {creating ? <CreateUserDialog onClose={() => setCreating(false)} /> : null}
    </LayerCard>
  );
}

function CreateUserDialog({ onClose }: { onClose: () => void }) {
  const client = useQueryClient();
  const [displayName, setDisplayName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [fields, setFields] = useState<Record<string, string>>({});
  const create = useMutation({
    mutationFn: () =>
      api<AdminUser>("/api/admin/users", {
        method: "POST",
        body: JSON.stringify({ email, password, display_name: displayName }),
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ["admin-users"] });
      onClose();
    },
    onError: (error) => setFields(error instanceof ApiError ? (error.fields ?? {}) : {}),
  });
  function submit(event: FormEvent) {
    event.preventDefault();
    setFields({});
    create.mutate();
  }
  return (
    <Dialog open title="Create user" description="New accounts are members. Share the password with them. They can change it in Account settings." onClose={onClose}>
      <form className="space-y-4" onSubmit={submit}>
        <Field label="Name" hint="optional" error={fields.display_name}>
          <Input value={displayName} onChange={(event) => setDisplayName(event.target.value)} placeholder="Andras Bacsai" />
        </Field>
        <Field label="Email" error={fields.email}>
          <Input type="email" required value={email} onChange={(event) => setEmail(event.target.value)} placeholder="you@coollabs.io" />
        </Field>
        <Field label="Password" hint="12+ characters" error={fields.password}>
          <Input type="password" required autoComplete="new-password" value={password} onChange={(event) => setPassword(event.target.value)} />
        </Field>
        <ErrorText error={Object.keys(fields).length ? null : create.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" disabled={create.isPending}>
            {create.isPending ? <><Spinner />Creating…</> : "Create user"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

function PasswordDialog({ user, onClose }: { user: AdminUser; onClose: () => void }) {
  const [password, setPassword] = useState("");
  const [fields, setFields] = useState<Record<string, string>>({});
  const save = useMutation({
    mutationFn: () =>
      api(`/api/admin/users/${user.id}/password`, { method: "PUT", body: JSON.stringify({ password }) }),
    onSuccess: onClose,
    onError: (error) => setFields(error instanceof ApiError ? (error.fields ?? {}) : {}),
  });
  function submit(event: FormEvent) {
    event.preventDefault();
    setFields({});
    save.mutate();
  }
  return (
    <Dialog open title={`Set a password for ${user.display_name}`} description="They are signed out everywhere. Share the new password with them." onClose={onClose}>
      <form className="space-y-4" onSubmit={submit}>
        <Field label="New password" hint="12+ characters" error={fields.password}>
          <Input type="password" required autoComplete="new-password" value={password} onChange={(event) => setPassword(event.target.value)} />
        </Field>
        <ErrorText error={Object.keys(fields).length ? null : save.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" disabled={save.isPending}>
            {save.isPending ? <><Spinner />Saving…</> : "Set password"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

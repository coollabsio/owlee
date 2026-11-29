import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useId, useState } from "react";
import { Item, SettingsView } from "@/components/settings-view";
import { Button, ConfirmDialog, ErrorText, Field, Input, LayerCard, Spinner, StatusBadge } from "@/components/ui";
import {
  ApiError,
  type AuthSession,
  changePassword,
  listSessions,
  revokeSession,
  type User,
} from "@/lib/api";
import { useMe } from "@/lib/me";
import { useWorkspace, workspaceRoleLabel } from "@/lib/workspace";
import { formatTime, timeAgo } from "@/lib/utils";

export function ProfilePage() {
  const me = useMe();
  const { workspace } = useWorkspace();
  return (
    <SettingsView title="Profile">
      <LayerCard title="Account">
        <dl className="grid gap-4 sm:grid-cols-2">
          <Item label="Name">{me.data?.display_name ?? "…"}</Item>
          <Item label="Email">{me.data?.email ?? "…"}</Item>
          <Item label={`Role in ${workspace.name}`}>{workspaceRoleLabel[workspace.role]}</Item>
          <Item label="Instance access">{instanceAccess(me.data)}</Item>
        </dl>
      </LayerCard>
    </SettingsView>
  );
}

export function SecurityPage() {
  return (
    <SettingsView title="Security">
      <PasswordCard />
    </SettingsView>
  );
}

export function SessionsPage() {
  return (
    <SettingsView title="Sessions">
      <SessionsCard />
    </SettingsView>
  );
}


function PasswordCard() {
  const client = useQueryClient();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [confirm, setConfirm] = useState("");
  const [fields, setFields] = useState<Record<string, string>>({});
  const formId = useId();
  const save = useMutation({
    mutationFn: () => changePassword({ current_password: current, new_password: next }),
    onSuccess: () => {
      setCurrent("");
      setNext("");
      setConfirm("");
      setFields({});
      void client.invalidateQueries({ queryKey: ["auth-sessions"] });
    },
    onError: (error) => setFields(error instanceof ApiError ? (error.fields ?? {}) : {}),
  });
  function submit(event: FormEvent) {
    event.preventDefault();
    if (next !== confirm) {
      save.reset();
      setFields({ confirm: "The new password confirmation does not match." });
      return;
    }
    setFields({});
    save.mutate();
  }
  return (
    <LayerCard
      title="Password"
      description="Other devices will be signed out."
      actions={
        <Button type="submit" form={formId} disabled={save.isPending}>
          {save.isPending ? <><Spinner />Saving…</> : "Change password"}
        </Button>
      }
    >
      <form id={formId} className="grid gap-4 sm:grid-cols-2" onSubmit={submit}>
        <div className="sm:col-span-2">
          <Field label="Current password" error={fields.current_password}>
            <Input type="password" required autoComplete="current-password" value={current} onChange={(event) => setCurrent(event.target.value)} />
          </Field>
        </div>
        <Field label="New password" hint="12+ characters" error={fields.new_password}>
          <Input type="password" required autoComplete="new-password" value={next} onChange={(event) => setNext(event.target.value)} />
        </Field>
        <Field label="Confirm new password" error={fields.confirm}>
          <Input type="password" required autoComplete="new-password" aria-invalid={fields.confirm ? true : undefined} value={confirm} onChange={(event) => setConfirm(event.target.value)} />
        </Field>
        {save.isSuccess ? <p className="text-xs text-[var(--ui-fg-faint)] sm:col-span-2">Password changed. Other devices are signed out.</p> : null}
        {save.error && Object.keys(fields).length === 0 ? <div className="sm:col-span-2"><ErrorText error={save.error} /></div> : null}
      </form>
    </LayerCard>
  );
}

function SessionsCard() {
  const client = useQueryClient();
  const sessions = useQuery({ queryKey: ["auth-sessions"], queryFn: listSessions });
  const [revoking, setRevoking] = useState<AuthSession[] | null>(null);
  const others = (sessions.data ?? []).filter((session) => !session.current);
  const revoke = useMutation({
    mutationFn: async (targets: AuthSession[]) => {
      const results = await Promise.allSettled(targets.map((session) => revokeSession(session.id)));
      const failed = results.filter((result) => result.status === "rejected").length;
      if (failed > 0) throw new Error(`${failed} of ${targets.length} sessions could not be revoked.`);
    },
    onSettled: () => client.invalidateQueries({ queryKey: ["auth-sessions"] }),
    onSuccess: () => setRevoking(null),
  });
  const single = revoking?.length === 1 ? revoking[0] : null;
  return (
    <LayerCard
      title="Sessions"
      description="Devices signed in to your account. Revoking a session signs that device out."
      actions={others.length > 0 ? <Button type="button" onClick={() => setRevoking(others)}>Sign out all other sessions</Button> : null}
      flush
    >
      {sessions.error ? <div className="px-4 py-3"><ErrorText error={sessions.error} /></div> : null}
      <ul className="divide-y divide-[var(--ui-divider)]">
        {(sessions.data ?? []).map((session: AuthSession) => (
          <li key={session.id} className="flex items-center gap-3 px-4 py-3">
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2 text-[0.8125rem] font-medium text-[var(--ui-fg)]">
                <span className="truncate">Signed in {formatTime(session.created_at)}</span>
                {session.current ? <StatusBadge tone="info">Current</StatusBadge> : null}
              </div>
              <div className="truncate text-xs text-[var(--ui-fg-faint)]">Last active {timeAgo(session.last_activity_at)}</div>
            </div>
            {session.current ? null : (
              <Button type="button" variant="ghost" className="w-auto px-2.5 text-[0.8125rem]" onClick={() => setRevoking([session])}>
                Revoke
              </Button>
            )}
          </li>
        ))}
      </ul>
      <ConfirmDialog
        open={revoking !== null}
        title={single ? "Revoke session?" : "Sign out all other sessions?"}
        description={
          single
            ? `The device signed in ${formatTime(single.created_at)} is signed out and has to sign in again.`
            : "Every other device signed in to your account is signed out and has to sign in again."
        }
        confirmLabel={single ? "Revoke" : "Sign out"}
        pending={revoke.isPending}
        error={revoke.error}
        onConfirm={() => revoking && revoke.mutate(revoking)}
        onClose={() => {
          setRevoking(null);
          revoke.reset();
        }}
      />
    </LayerCard>
  );
}

function instanceAccess(user: User | undefined) {
  if (!user) return "…";
  if (user.root) return "Root";
  return user.installation_admin ? "Installation admin" : "None";
}


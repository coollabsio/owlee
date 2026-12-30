<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import type { ApiToken } from "@/lib/api";
  import { listApiTokens, revokeApiToken, rotateApiToken, setApiTokenPaused } from "@/lib/api";
  import { scopesLabel } from "@/lib/token-templates";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import { formatDate, isExpired, useWorkspaceResources, resourceSummary, CONFIRM } from "./helpers.svelte";
  import type { Issued } from "./helpers.svelte";
  import Key from "reicon-svelte/icons/Key";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import RowActions from "@/svelte/components/ui/RowActions.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  let { onCreate, onIssued }: { onCreate: () => void; onIssued: (issued: Issued) => void } = $props();
  const client = useQueryClient();
  const query = createQuery(() => ({ queryKey: ["api-tokens"], queryFn: listApiTokens }));
  const resources = useWorkspaceResources();
  const projectNames = $derived(new Map(resources.projects.map((project) => [project.id, project.name])));
  const appNames = $derived(new Map(resources.apps.map((app) => [app.id, app.name])));
  let confirming = $state<{ kind: keyof typeof CONFIRM; token: ApiToken } | null>(null);

  let typed = $state("");

  const refresh = () => client.invalidateQueries({ queryKey: ["api-tokens"] });
  const close = () => {
    confirming = null;
    typed = "";
    confirm.reset();
  };
  const confirm = createMutation(() => ({
    mutationFn: async ({ kind, token }: { kind: keyof typeof CONFIRM; token: ApiToken }) => {
      if (kind === "revoke") return revokeApiToken(token.id);
      const rotated = await rotateApiToken(token.id);
      onIssued({ name: rotated.name, token: rotated.token });
    },
    onSuccess: async () => {
      await refresh();
      close();
    },
  }));
  const pause = createMutation(() => ({
    mutationFn: ({ token, paused }: { token: ApiToken; paused: boolean }) => setApiTokenPaused(token.id, paused),
    onSuccess: refresh,
  }));
  const tokens = $derived(query.data ?? []);
  const ask = (kind: keyof typeof CONFIRM, token: ApiToken) => {
    pause.reset();
    confirming = { kind, token };
  };
</script>

<LayerCard title="Active API tokens" info="Tokens you created in this workspace." flush>
  {#if query.isLoading}<p class="px-4 py-3 text-[0.8125rem] text-[var(--ui-fg-faint)]">Loading API tokens…</p>
  {/if}
  {#if query.error}
    <div class="px-4 py-3"><ErrorText error={query.error} /></div>
  {/if}
  {#if pause.error}
    <div class="px-4 py-3">
      <ErrorText error={pause.error} />
    </div>
  {/if}
  {#if query.isSuccess && tokens.length === 0}<p class="px-4 py-3 text-[0.8125rem] text-[var(--ui-fg-faint)]">
      No active API tokens.
    </p>
  {/if}
  <ul class="divide-y divide-[var(--ui-divider)]">
    {#each tokens as token (token.id)}{const expired = $derived(isExpired(token))}{const paused = $derived(token.paused_at !== null)}
      <li class="flex items-center gap-3 px-4 py-2.5">
        <div class={`flex min-w-0 flex-1 items-center gap-3${paused ? " opacity-60" : ""}`}>
          <span
            class="flex size-8 shrink-0 items-center justify-center rounded-md border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] text-[var(--ui-fg-dim)]"
          >
            <Key class="size-4" aria-hidden="true"></Key>
          </span>
          <div class="flex min-w-0 flex-1 flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
            <div class="flex min-w-0 flex-1 flex-col gap-0.5">
              <span class="flex items-center gap-2 text-[0.8125rem] font-medium text-[var(--ui-fg)]">
                <span class="truncate">{token.name}</span>{#if paused}
                  <StatusBadge tone="warning">Paused</StatusBadge>
                {/if}
                {#if expired}
                  <StatusBadge tone="error">Expired</StatusBadge>
                {/if}
              </span><span class="text-xs text-[var(--ui-fg-faint)] [overflow-wrap:anywhere]">
                <code class="font-mono">
                  {token.prefix}…
                </code>{` · ${resourceSummary(token.resources, projectNames, appNames)} · `}{token.expires_at
                  ? `${expired ? "expired" : "expires"} ${formatDate(token.expires_at)}`
                  : "never expires"}{` · created ${timeAgo(token.created_at)}`}{#if token.last_used_at}{` · used ${timeAgo(token.last_used_at)}`}{/if}
              </span>
            </div>
            <details class="text-[0.75rem] text-[var(--ui-fg-dim)] sm:max-w-[50%]">
              <summary class="cursor-pointer hover:text-[var(--ui-fg)]">
                {scopesLabel(token.scopes, token.resources !== null)}
              </summary>
              <span class="mt-2 flex flex-wrap gap-1">
                {#each token.scopes as item}<span
                    class="rounded border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] px-1.5 py-px font-mono text-[0.6875rem] text-[var(--ui-fg)]"
                  >
                    {item}
                  </span>{/each}
              </span>
            </details>
          </div>
        </div>
        <RowActions
          label={token.name}
          actions={[
            { label: "Rotate", onSelect: () => ask("rotate", token) },
            {
              label: paused ? "Resume" : "Pause",
              disabled: pause.isPending,
              onSelect: () => pause.mutate({ token, paused: !paused }),
            },
            { label: "Revoke", danger: true, onSelect: () => ask("revoke", token) },
          ]}
        />
      </li>
    {/each}
  </ul>
  <ConfirmDialog
    open={confirming !== null}
    title={`${confirming ? CONFIRM[confirming.kind].label : "Revoke"} ${confirming?.token.name ?? "token"}?`}
    description={confirming ? CONFIRM[confirming.kind].description : undefined}
    confirmLabel={confirming ? CONFIRM[confirming.kind].label : "Revoke"}
    confirmDisabled={typed !== confirming?.token.name}
    pending={confirm.isPending}
    error={confirm.error}
    onConfirm={() => confirming && typed === confirming.token.name && confirm.mutate(confirming)}
    onClose={close}
  >
    <Field>
      {#snippet label()}<span>
        Type{" "}<code
          class="rounded border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] px-1.5 py-px font-mono font-semibold text-[var(--ui-fg)] select-all"
        >
          {confirming?.token.name}
        </code>{" "}to confirm
      </span>{/snippet}
    
      <Input
        value={typed}
        oninput={(event) => (typed = event.currentTarget.value)}
        autocomplete="off"
        spellcheck={false}
      />
    </Field>
  </ConfirmDialog>
  {#snippet actions()}
    <Button type="button" variant="highlighted" onclick={onCreate}>Create token</Button>
  {/snippet}
</LayerCard>

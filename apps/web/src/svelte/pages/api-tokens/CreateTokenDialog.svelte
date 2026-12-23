<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import {
    ALL_RESOURCES,
    isResourceSelectionEmpty,
    toTokenResources,
    usableScopes,
  } from "@/svelte/components/scope-access/helpers.svelte";
  import type { ResourceSelection } from "@/svelte/components/scope-access/helpers.svelte";
  import { API_PRODUCTS, ApiError, createApiToken } from "@/lib/api";
  import type { ApiScope } from "@/lib/api";
  import { useAccess } from "@/svelte/lib/workspace.svelte";
  import { EXPIRY_OPTIONS, useWorkspaceResources } from "./helpers.svelte";
  import type { Issued } from "./helpers.svelte";
  import AccessPicker from "@/svelte/components/scope-access/AccessPicker.svelte";
  import ResourcePicker from "@/svelte/components/scope-access/ResourcePicker.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let {
    open,
    defaultScopes,
    onClose,
    onIssued,
  }: {
    open: boolean;
    defaultScopes: ApiScope[];
    onClose: () => void;
    onIssued: (issued: Issued) => void;
  } = $props();
  const client = useQueryClient();
  const access = $derived(useAccess());
  const canGrantAll = $derived(access.editor);
  const rows = $derived(API_PRODUCTS.filter((row) => access.admin || !row.installationAdminOnly));
  const resources = useWorkspaceResources();
  let name = $state("");

  let expiry = $state("90");
  function setExpiry(next: typeof expiry) {
    expiry = next;
  }
  let scopes = $state<ApiScope[]>(
    (() => usableScopes(defaultScopes, rows, { member: !canGrantAll, owner: access.owner, limited: false }))(),
  );
  function setScopes(next: typeof scopes) {
    scopes = next;
  }
  let limit = $state<ResourceSelection>(ALL_RESOURCES);

  const holder = $derived({ member: !canGrantAll, owner: access.owner, limited: !limit.all });
  let fields = $state<Record<string, string>>({});

  const save = createMutation(() => ({
    mutationFn: () =>
      createApiToken({
        name: name.trim(),
        scopes,
        expires_in_days: EXPIRY_OPTIONS.find((option) => option.value === expiry)!.days,
        resources: scopes.length === 0 ? null : toTokenResources(limit),
      }),
    onSuccess: async (token) => {
      onIssued({ name: token.name, token: token.token });
      name = "";
      scopes = ["errors:read"];
      limit = ALL_RESOURCES;
      await client.invalidateQueries({ queryKey: ["api-tokens"] });
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  const noResources = $derived(isResourceSelectionEmpty(limit));
  const ready = $derived(name.trim() !== "" && scopes.length > 0 && !noResources);
  function submit(event: Event) {
    event.preventDefault();
    if (!ready) return;
    fields = {};
    save.mutate();
  }
  const fieldError = $derived(fields.name ?? fields.scopes ?? fields.expires_in_days ?? fields.resources);
</script>

<Dialog
  {open}
  wide
  title="Create API token"
  description="Pick what the token may do. It can never do more than your role allows. Owlee shows the token once."
  {onClose}
>
  <form id="create-api-token" class="flex flex-col gap-4" onsubmit={submit}>
    <div class="grid gap-4 sm:grid-cols-2">
      <Field label="Name" error={fields.name}>
        <Input
          value={name}
          oninput={(event) => (name = event.currentTarget.value)}
          placeholder="Claude Code on my laptop"
          maxlength={100}
          required
        />
      </Field><Field label="Expires" error={fields.expires_in_days}>
        <Select value={expiry} options={EXPIRY_OPTIONS} onChange={setExpiry} aria-label="Expires" />
      </Field>
    </div>
    <div>
      <div class="field-label">
        <span>Access</span>{#if !canGrantAll}<span class="ml-auto text-[0.6875rem] font-normal">
            Only workspace owners and admins can grant write, delete, or admin.
          </span>{/if}
      </div>
      <AccessPicker {holder} {scopes} onChange={setScopes} {rows} />
      {#if fields.scopes}<p class="field-error">
          {fields.scopes}
        </p>
      {:else}{#if scopes.length === 0}<p class="field-error">Choose access for at least one product.</p>
        {/if}
      {/if}
    </div>
    {#if scopes.length > 0}
      <div>
        <div class="field-label"><span>Projects and apps</span></div>
        <ResourcePicker
          projects={resources.projects}
          apps={resources.apps}
          loading={resources.loading}
          value={limit}
          onChange={(next) => {
            // A limited token cannot hold workspace-wide accesses, so the picker drops them and disables their levels.
            limit = next;
            scopes = usableScopes(scopes, rows, { ...holder, limited: !next.all });
          }}
        />
        {#if fields.resources}<p class="field-error">{fields.resources}</p>
        {:else}{#if noResources}<p class="text-[0.75rem] text-[var(--ui-fg-faint)]">
              Choose at least one project or app.
            </p>
          {/if}
        {/if}
      </div>
    {/if}
    <ErrorText error={fieldError ? null : save.error} />
  </form>
  {#snippet footer()}
    <Button type="button" onclick={onClose}>Cancel</Button><Button
      type="submit"
      form="create-api-token"
      variant="highlighted"
      disabled={save.isPending || !ready}
    >
      {#if save.isPending}
        <Spinner />Creating…{:else}{"Create token"}{/if}
    </Button>
  {/snippet}
</Dialog>

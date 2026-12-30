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
  import { TOKEN_FEATURES, TOKEN_TEMPLATES, describeScopes, templateScopes, toggleFeature } from "@/lib/token-templates";
  import type { TokenFeature, TokenTemplate } from "@/lib/token-templates";
  import { useAccess } from "@/svelte/lib/workspace.svelte";
  import { EXPIRY_OPTIONS, useWorkspaceResources } from "./helpers.svelte";
  import type { Issued } from "./helpers.svelte";
  import AccessPicker from "@/svelte/components/scope-access/AccessPicker.svelte";
  import Check from "@/svelte/components/scope-access/Check.svelte";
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
    defaultScope,
    onClose,
    onIssued,
  }: {
    open: boolean;
    defaultScope?: ApiScope;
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
  let template = $state<TokenTemplate>((() => (defaultScope === "sourcemaps:write" ? "sourcemaps" : "read"))());
  let features = $state<TokenFeature[]>(["all"]);
  // The edited access. It takes the place of the template until the user chooses a card again.
  let custom = $state<ApiScope[] | null>(
    (() => (defaultScope && defaultScope !== "sourcemaps:write" ? [defaultScope] : null))(),
  );
  // The edits that a card replaced, so the user can get them back.
  let replaced = $state<ApiScope[] | null>(null);
  let picking = $state((() => custom !== null)());
  let limit = $state<ResourceSelection>(ALL_RESOURCES);

  const holder = $derived({ member: !canGrantAll, owner: access.owner, limited: !limit.all });
  // A limited token cannot hold workspace-wide accesses, so they drop out here and the picker disables their levels.
  const chosen = $derived(custom ?? templateScopes(template, rows, features));
  const scopes = $derived(usableScopes(chosen, rows, holder));
  const leftOut = $derived(
    custom === null && usableScopes(chosen, rows, { ...holder, limited: false }).length > scopes.length,
  );
  const selected = $derived(custom === null ? template : null);
  const summary = $derived(describeScopes(scopes));
  function chooseTemplate(next: TokenTemplate) {
    replaced = custom ?? replaced;
    custom = null;
    template = next;
  }
  function restoreEdits() {
    custom = replaced;
    replaced = null;
    picking = true;
  }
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
      template = "read";
      features = ["all"];
      custom = null;
      replaced = null;
      picking = false;
      limit = ALL_RESOURCES;
      await client.invalidateQueries({ queryKey: ["api-tokens"] });
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  // The user is fixing this field, so its message and the failed request behind it go.
  function clearError(field: string) {
    delete fields[field];
    save.reset();
  }
  const noResources = $derived(isResourceSelectionEmpty(limit));
  function submit(event: Event) {
    event.preventDefault();
    const missing: Record<string, string> = {};
    if (name.trim() === "") missing.name = "Enter a name for the token.";
    if (noResources) missing.resources = "Choose at least one project or app.";
    fields = missing;
    if (missing.name) (event.currentTarget as HTMLFormElement).querySelector("input")?.focus();
    if (scopes.length === 0 || Object.keys(missing).length > 0) return;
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
          oninput={(event) => {
            name = event.currentTarget.value;
            clearError("name");
          }}
          placeholder="Claude Code on my laptop"
          maxlength={100}
          aria-required="true"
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
      <div class="flex flex-col gap-4">
        <div role="group" aria-label="Access" class="grid grid-cols-2 gap-2 lg:grid-cols-4">
          {#each TOKEN_TEMPLATES as option (option.value)}<button
              type="button"
              class={["choice-card", option.value === selected && "is-selected"]}
              aria-pressed={option.value === selected}
              disabled={option.editorOnly && !canGrantAll}
              onclick={() => chooseTemplate(option.value)}
            >
              <span class="block px-3 py-2.5">
                <span class="block text-[0.8125rem] font-medium text-[var(--ui-fg)]">{option.label}</span>
                <span class="mt-0.5 block text-[0.75rem] text-[var(--ui-fg-faint)]">{option.description}</span>
              </span>
            </button>{/each}
        </div>
        {#if custom !== null || template !== "sourcemaps"}
          <div>
            <div class="field-label"><span>Features</span></div>
            <div role="group" aria-label="Features" class="flex flex-wrap gap-x-5 gap-y-2">
              {#each TOKEN_FEATURES as feature (feature.value)}<Check
                  checked={custom === null && features.includes(feature.value)}
                  disabled={custom !== null}
                  onChange={() => (features = toggleFeature(features, feature.value))}
                >
                  {feature.label}
                </Check>{/each}
            </div>
          </div>
        {/if}
        <div
          class={[
            "flex flex-wrap items-center gap-3 rounded-lg border px-3 py-2.5 text-[0.75rem] text-[var(--ui-fg)]",
            summary.warnings.length > 0
              ? "border-[color-mix(in_oklab,var(--ui-warning)_45%,transparent)]"
              : "border-[var(--ui-divider)]",
          ]}
        >
          <div class="flex min-w-48 flex-1 flex-col gap-0.5" aria-live="polite">
            {#if custom !== null}<p class="text-[var(--ui-fg-faint)]">
                Custom access. Choose a card to use a template again.
              </p>{/if}
            {#each summary.lines as line (line.label)}<p>
                <span class="text-[var(--ui-fg-dim)]">{line.label}:</span>
                {line.products}
              </p>{/each}
            {#if summary.readOnly}<p class="text-[var(--ui-fg-dim)]">Cannot change or delete anything.</p>{/if}
            {#each summary.warnings as warning (warning)}<p class="text-[var(--ui-warning)]">{warning}</p>{/each}
            {#if leftOut}<p class="text-[var(--ui-fg-faint)]">
                Workspace-wide access is left out, because the token is limited to projects or apps.
              </p>{/if}
          </div>
          {#if custom === null && replaced !== null}<Button type="button" size="sm" onclick={restoreEdits}>
              Restore my changes
            </Button>{/if}<Button
            type="button"
            size="sm"
            aria-expanded={picking}
            onclick={() => (picking = !picking)}
          >
            {picking ? "Hide products" : "Customize"}
          </Button>
        </div>
        {#if picking}
          <AccessPicker {holder} {scopes} onChange={(next) => (custom = next)} {rows} />
        {/if}
      </div>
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
            limit = next;
            clearError("resources");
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
      disabled={save.isPending}
    >
      {#if save.isPending}
        <Spinner />Creating…{:else}{"Create token"}{/if}
    </Button>
  {/snippet}
</Dialog>

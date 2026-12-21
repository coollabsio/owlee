<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "@/svelte/Notifications.svelte";
  import { ApiError, api } from "@/lib/api";
  import type { StatusPage } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { untrack } from "svelte";
  import { route, navigate } from "@/svelte/lib/router.svelte";
  import { useAllMonitors } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import Textarea from "@/svelte/components/ui/Textarea.svelte";
  import MonitorPicker from "./MonitorPicker.svelte";

  const { id = "" } = $derived(route.params);

  const canEdit = $derived(useCanEdit());
  const client = useQueryClient();
  const existing = createQuery(() => ({
    queryKey: ["page", id],
    queryFn: () => api<StatusPage>(`/api/pages/${id}`),
  }));
  const monitors = useAllMonitors();
  const page = $derived(existing.data!);
  let title = $state(untrack(() => page?.title ?? ""));

  let description = $state(untrack(() => page?.description ?? ""));

  let slug = $state(untrack(() => page?.slug ?? ""));

  let homepage = $state(untrack(() => page?.homepage_url ?? ""));

  let hostname = $state(untrack(() => page?.hostname ?? ""));

  let published = $state(untrack(() => page?.published ?? true));

  let selected = $state<string[]>(untrack(() => page?.components.map((component) => component.monitor_id) ?? []));
  function setSelected(next: typeof selected) {
    selected = next;
  }
  let fields = $state<Record<string, string>>({});

  let deleting = $state(false);

  $effect(() => {
    if (!page) return;
    title = page.title;
    description = page.description;
    slug = page.slug;
    homepage = page.homepage_url ?? "";
    hostname = page.hostname ?? "";
    published = page.published;
    selected = page.components.map((component) => component.monitor_id);
  });
  const save = createMutation(() => ({
    mutationFn: () =>
      api<StatusPage>(`/api/pages/${id}`, {
        method: "PUT",
        body: JSON.stringify({
          title,
          description,
          slug,
          homepage_url: homepage,
          hostname,
          published,
          monitor_ids: selected,
        }),
      }),
    onSuccess: async (saved) => {
      toast.success("Status page saved");
      await client.invalidateQueries({ queryKey: ["pages"] });
      navigate(`/pages/${saved.id}`);
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  const remove = createMutation(() => ({
    mutationFn: () => api(`/api/pages/${id}`, { method: "DELETE" }),
    onSuccess: () => navigate("/pages"),
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    save.mutate();
  }
</script>

{#if existing.isLoading}
  <div class="mx-auto flex w-full max-w-3xl flex-col gap-6" aria-busy="true">
    <div class="space-y-2"><Skeleton className="h-6 w-48" /><Skeleton className="h-3 w-72" /></div>
    <LayerCard><Skeleton className="h-48 w-full" /></LayerCard><LayerCard>
      <Skeleton className="h-24 w-full" />
    </LayerCard>
  </div>
{:else}<form class="mx-auto flex w-full max-w-3xl flex-col gap-6" onsubmit={submit}>
    {#snippet pageActions()}<a data-route class="button" href={`/status/${page.slug}`}>
        View public page
      </a>{/snippet}
    <PageHeader
      title={canEdit ? "Edit status page" : "Status page"}
      info="Choose a slug and the monitors that appear on it."
      actions={page?.published ? pageActions : undefined}
    />
    <fieldset disabled={!canEdit} class="contents">
      <LayerCard
        title="Details"
        description={page?.published
          ? `Public URL: /status/${page.slug}${page.hostname ? ` and https://${page.hostname}/` : ""}`
          : undefined}
        info="What customers see at the top of the page."
      >
        <div class="flex flex-col gap-4">
          <Field label="Title" error={fields.title}>
            <Input value={title} oninput={(event) => (title = event.currentTarget.value)} required />
          </Field><Field label="Description" error={fields.description}>
            <Textarea value={description} oninput={(event) => (description = event.currentTarget.value)} />
          </Field>
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Slug" hint="public URL" error={fields.slug}>
              <Input
                value={slug}
                oninput={(event) => (slug = event.currentTarget.value)}
                placeholder="coollabs"
                required
              />
            </Field><Field label="Homepage" error={fields.homepage_url}>
              <Input
                value={homepage}
                oninput={(event) => (homepage = event.currentTarget.value)}
                placeholder="https://coolify.io"
              />
            </Field>
          </div>
          <Field label="Custom hostname" hint="optional" error={fields.hostname}>
            <Input
              value={hostname}
              oninput={(event) => (hostname = event.currentTarget.value)}
              placeholder="status.example.com"
            />
          </Field>
          <p class="-mt-2 text-[0.75rem] text-[var(--ui-fg-faint)]">
            Serves the page at the root of this hostname once a verified domain covers it. Verify it on the{" "}<a
              data-route
              class="row-link"
              href={page?.hostname ? `/domains?add=${encodeURIComponent(page.hostname)}` : "/domains"}
            >
              Domains page
            </a>, and route the hostname to Owlee in your reverse proxy.
          </p>
          <Field label="Visibility">
            <Select
              value={published ? "published" : "draft"}
              options={[
                { value: "published", label: "Published" },
                { value: "draft", label: "Draft" },
              ]}
              onChange={(value) => (published = value === "published")}
              aria-label="Visibility"
            />
          </Field>
        </div>
      </LayerCard><LayerCard title="Monitors" info="Each selected monitor shows as a component on the page.">
        <MonitorPicker monitors={monitors.data ?? []} {selected} onChange={setSelected} />
        {#if fields.monitor_ids}<p class="field-error">
            {fields.monitor_ids}
          </p>
        {/if}
      </LayerCard>
    </fieldset>
    <ErrorText error={save.error} />
    {#if canEdit}
      <div class="flex justify-between gap-2">
        <Button type="button" variant="danger" onclick={() => (deleting = true)}>Delete</Button><Button
          type="submit"
          variant="highlighted"
          disabled={save.isPending}
        >
          {#if save.isPending}
            <Spinner />Saving…{:else}{"Save page"}{/if}
        </Button>
      </div>
    {/if}
    <ConfirmDialog
      open={deleting}
      title="Delete status page?"
      description={`${page?.title ?? "This page"} will be deleted and /status/${page?.slug ?? slug} will stop working. Its monitors are kept.`}
      pending={remove.isPending}
      error={remove.error}
      onConfirm={() => remove.mutate()}
      onClose={() => (deleting = false)}
    />
  </form>{/if}

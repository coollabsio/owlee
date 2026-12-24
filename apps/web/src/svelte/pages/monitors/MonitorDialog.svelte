<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { CheckOutcome, MonitorDetail } from "@/lib/api";
  import { cn } from "@/lib/utils";
  import { intervalOptions, timeZones, typeDefaults } from "@/lib/heartbeat";
  import { normalizeTarget } from "@/lib/monitor-target";
  import { navigate } from "@/svelte/lib/router.svelte";
  import { defaultProject } from "@/svelte/lib/workspace.svelte";
  import type { Draft } from "./helpers.svelte";
  import { emptyDraft, draftFrom, resolved, payload, probeTypes, schedules, methods, advancedFields } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Collapsible from "@/svelte/components/ui/Collapsible.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import Textarea from "@/svelte/components/ui/Textarea.svelte";
  import ProjectField from "@/svelte/components/project/ProjectField.svelte";
  import TestResult from "./TestResult.svelte";
  let { open, onClose, monitor }: { open: boolean; onClose: () => void; monitor?: MonitorDetail } = $props();
  const client = useQueryClient();

  let pickedProject = $state<string | null>(null);
  const projectId = $derived(pickedProject ?? defaultProject());
  let draft = $state<Draft>(untrack(() => (monitor ? draftFrom(monitor) : emptyDraft)));

  let advanced = $state(untrack(() => Boolean(monitor)));
  function setAdvanced(next: typeof advanced) {
    advanced = next;
  }
  let fields = $state<Record<string, string>>({});

  const timeZonesId = $props.id();
  const target = $derived(resolved(draft));
  const heartbeat = $derived(target.job_type === "heartbeat");
  const body = () => JSON.stringify({ ...payload(draft), project_id: monitor?.project_id ?? projectId });
  const testBody = () =>
    JSON.stringify({ ...payload(draft), project_id: monitor?.project_id ?? projectId, monitor_id: monitor?.id });
  const keepsBody = $derived(Boolean(monitor?.has_body) && !draft.clear_body);
  function setHeader(index: number, patch: Partial<Draft["headers"][number]>) {
    update({ headers: draft.headers.map((header, at) => (at === index ? { ...header, ...patch } : header)) });
  }
  function showFields(error: Error) {
    const next = error instanceof ApiError ? (error.fields ?? {}) : {};
    fields = next;
    if (advancedFields.some((field) => next[field])) advanced = true;
  }
  const test = createMutation(() => ({
    mutationFn: () => api<CheckOutcome>("/api/monitors/test", { method: "POST", body: testBody() }),
    onError: showFields,
  }));
  const save = createMutation(() => ({
    mutationFn: () =>
      api<MonitorDetail>(monitor ? `/api/monitors/${monitor.id}` : "/api/monitors", {
        method: monitor ? "PUT" : "POST",
        body: body(),
      }),
    onSuccess: async (saved) => {
      client.setQueryData(["monitor", saved.id], saved);
      await client.invalidateQueries({ queryKey: ["monitors"] });
      await client.invalidateQueries({ queryKey: ["overview"] });
      close();
      if (!monitor) navigate(`/monitors/${saved.id}`);
    },
    onError: showFields,
  }));
  function update(patch: Partial<Draft>) {
    draft = { ...draft, ...patch };
    test.reset();
  }
  function close() {
    draft = monitor ? draftFrom(monitor) : emptyDraft;
    advanced = Boolean(monitor);
    fields = {};
    test.reset();
    save.reset();
    onClose();
  }
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    save.mutate();
  }
  const fieldError = $derived(Object.keys(fields).length > 0);
</script>

<Dialog
  {open}
  onClose={close}
  title={monitor ? "Edit monitor" : "New monitor"}
  description={heartbeat ? "A job pings a unique URL on a schedule." : "Paste what to check. Owlee fills in the rest."}
>
  <form class="space-y-3" onsubmit={submit}>
    {#if !heartbeat}
      <Field label="URL or host:port" error={fields.url}>
        <Input
          value={draft.url}
          oninput={(event) => update({ url: event.currentTarget.value })}
          placeholder="example.com or db.internal:5432"
          autofocus={!monitor}
          required
        />
      </Field>
      {#if target.url && target.url !== draft.url.trim()}<p class="-mt-1 text-[0.75rem] text-[var(--ui-fg-faint)]">
          Checks {target.url}
        </p>
      {/if}
    {/if}
    <div class="grid gap-3 sm:grid-cols-2">
      <Field label="Name" error={fields.name}>
        <Input
          value={target.name}
          oninput={(event) => update({ name: event.currentTarget.value, name_edited: true })}
          placeholder={heartbeat ? "Nightly backup" : "Taken from the URL"}
          required
          autofocus={!monitor && heartbeat}
        />
      </Field><Field label="Type">
        <Select
          value={target.job_type}
          options={monitor && !heartbeat ? probeTypes : [...probeTypes, { value: "heartbeat", label: "Heartbeat" }]}
          disabled={Boolean(monitor) && heartbeat}
          onChange={(job_type) =>
            update({
              ...typeDefaults(target.job_type, job_type),
              job_type,
              type_edited: true,
              url: job_type === "heartbeat" ? draft.url : normalizeTarget(job_type, draft.url),
              name_edited: job_type === "heartbeat" ? true : draft.name_edited,
            })}
          aria-label="Type"
        />
      </Field>
    </div>
    <div class="grid gap-3 sm:grid-cols-2">
      {#if heartbeat}
        <Field label="Schedule">
          <Select
            value={draft.schedule}
            options={schedules}
            onChange={(schedule) => update({ schedule })}
            aria-label="Schedule"
          />
        </Field>
      {/if}
      {#if heartbeat && draft.schedule === "crontab"}
        <Field label="Crontab" error={fields.crontab}>
          <Input
            class="font-mono"
            value={draft.crontab}
            oninput={(event) => update({ crontab: event.currentTarget.value })}
            placeholder="0 3 * * *"
            required
          />
        </Field>
        <Field label="Time zone" error={fields.timezone}>
          <Input
            value={draft.timezone}
            oninput={(event) => update({ timezone: event.currentTarget.value })}
            list={timeZonesId}
            placeholder="UTC"
            required
          />
          <datalist id={timeZonesId}>
            {#each timeZones as zone (zone)}<option value={zone}></option>{/each}
          </datalist>
        </Field>
      {:else}
        <Field label="Interval" error={fields.interval_seconds}>
          <Select
            value={draft.interval_seconds}
            options={intervalOptions(target.job_type, monitor?.interval_seconds)}
            onChange={(interval_seconds) => update({ interval_seconds })}
            aria-label="Interval"
          />
        </Field>
      {/if}
      {#if heartbeat}
        <Field label="Grace period" hint="seconds" error={fields.grace_seconds}>
          <Input
            value={draft.grace_seconds}
            oninput={(event) => update({ grace_seconds: event.currentTarget.value })}
            inputmode="numeric"
            required
          />
        </Field>
      {/if}
      {#if !monitor}
        <ProjectField
          value={projectId}
          onChange={(id) => {
            pickedProject = id;
          }}
          error={fields.project_id}
        />
      {/if}
    </div>
    <Collapsible title="Advanced" open={advanced} onOpenChange={setAdvanced}>
      <div class="space-y-3">
        {#if target.job_type === "http"}
          <div class="grid gap-3 sm:grid-cols-2">
            <Field label="Method">
              <Select
                value={draft.method}
                options={methods}
                onChange={(method) => update({ method })}
                aria-label="Method"
              />
            </Field><Field label="Expected status" hint="blank = any 2xx" error={fields.expected_status}>
              <Input
                value={draft.expected_status}
                oninput={(event) => update({ expected_status: event.currentTarget.value })}
                inputmode="numeric"
              />
            </Field>
          </div>
        {/if}
        {#if heartbeat}
          <div class="grid gap-3 sm:grid-cols-2">
            <Field label="Slug" hint="Sentry monitor_slug" error={fields.slug}>
              <Input
                value={draft.slug}
                oninput={(event) => update({ slug: event.currentTarget.value })}
                placeholder="Taken from the name"
              />
            </Field><Field label="Environment" hint="Sentry environment" error={fields.environment}>
              <Input
                value={draft.environment}
                oninput={(event) => update({ environment: event.currentTarget.value })}
                placeholder="production"
              />
            </Field>
          </div>
        {/if}
        <div class={cn("grid gap-3", heartbeat ? "sm:grid-cols-2" : "sm:grid-cols-3")}>
          {#if heartbeat}
            <Field label="Maximum run time" hint="seconds, Sentry check-ins" error={fields.max_runtime_seconds}>
              <Input
                value={draft.max_runtime_seconds}
                oninput={(event) => update({ max_runtime_seconds: event.currentTarget.value })}
                inputmode="numeric"
              />
            </Field>
          {:else}
            <Field label="Timeout" hint="seconds" error={fields.timeout_ms}>
              <Input
                value={draft.timeout_seconds}
                oninput={(event) => update({ timeout_seconds: event.currentTarget.value })}
              />
            </Field><Field label="Degraded after" hint="ms" error={fields.degraded_after_ms}>
              <Input
                value={draft.degraded_after_ms}
                oninput={(event) => update({ degraded_after_ms: event.currentTarget.value })}
              />
            </Field>
          {/if}
          <Field label="Failures" hint="before down" error={fields.failure_threshold}>
            <Input
              value={draft.failure_threshold}
              oninput={(event) => update({ failure_threshold: event.currentTarget.value })}
            />
          </Field>
        </div>
        {#if target.job_type === "http"}
          <div class="space-y-3">
            {#if monitor?.request_unreadable}<p class="field-error">
                The saved headers and body do not open with OWLEE_APP_KEY. Enter them again.
              </p>
            {/if}
            <div>
              <span class="field-label">
                <span>Headers</span>{#if draft.headers.some((header) => header.saved)}<span
                    class="ml-auto text-[0.6875rem] font-normal"
                  >
                    Leave a value blank to keep it
                  </span>{/if}
              </span>
              <div class="space-y-2">
                {#each draft.headers as header, index}
                  <div class="flex gap-2">
                    <Input
                      class="flex-1"
                      value={header.name}
                      oninput={(event) => setHeader(index, { name: event.currentTarget.value })}
                      placeholder="Authorization"
                      aria-label="Header name"
                    /><Input
                      class="flex-1"
                      type="password"
                      autocomplete="new-password"
                      value={header.value}
                      oninput={(event) => setHeader(index, { value: event.currentTarget.value })}
                      placeholder={header.saved ? "Leave blank to keep" : "Value"}
                      aria-label="Header value"
                    /><Button
                      type="button"
                      onclick={() => update({ headers: draft.headers.filter((_, at) => at !== index) })}
                    >
                      Remove
                    </Button>
                  </div>
                {/each}
                <Button
                  type="button"
                  size="sm"
                  onclick={() => update({ headers: [...draft.headers, { name: "", value: "", saved: false }] })}
                >
                  Add header
                </Button>
              </div>
              {#if fields.headers}<p class="field-error">{fields.headers}</p>
              {/if}
            </div>
            {#if ["POST", "PUT", "PATCH"].includes(draft.method) || monitor?.has_body}
              <Field
                label="Request body"
                hint={keepsBody ? "Leave blank to keep the saved body" : undefined}
                error={fields.body}
              >
                <Textarea
                  value={draft.body}
                  oninput={(event) => update({ body: event.currentTarget.value, clear_body: false })}
                  placeholder={keepsBody ? "Saved body hidden" : undefined}
                />
              </Field>
            {/if}
            {#if keepsBody}
              <Button type="button" size="sm" onclick={() => update({ body: "", clear_body: true })}>
                Remove saved body
              </Button>
            {:else}{#if monitor?.has_body}<p class="text-[0.75rem] text-[var(--ui-fg-faint)]">
                  The saved body is removed on save.
                </p>
              {/if}
            {/if}
          </div>
        {/if}
        {#if target.job_type === "http"}
          <Field label="Body contains" error={fields.assertions}>
            <Input
              value={draft.body_contains}
              oninput={(event) => update({ body_contains: event.currentTarget.value })}
              placeholder="optional assertion"
            />
          </Field>
        {/if}
        {#if target.job_type === "http" && target.url.startsWith("https://")}
          <Field label="Certificate expiry" hint="fail when fewer days are left" error={fields.certificate_days}>
            <Input
              value={draft.certificate_days}
              oninput={(event) => update({ certificate_days: event.currentTarget.value })}
              inputmode="numeric"
              placeholder="for example 14"
            />
          </Field>
        {/if}
        <Field label="Description">
          <Textarea value={draft.description} oninput={(event) => update({ description: event.currentTarget.value })} />
        </Field>
      </div>
    </Collapsible>
    {#if test.data}
      <TestResult outcome={test.data} />
    {/if}
    <ErrorText error={fieldError ? null : save.error || test.error} />
    <div class="flex justify-end gap-2 pt-2">
      <Button type="button" onclick={close}>Cancel</Button>{#if !heartbeat}<Button
        type="button"
        onclick={() => {
          fields = {};
          test.mutate();
        }}
        disabled={!draft.url.trim() || test.isPending}
      >
        {#if test.isPending}
          <Spinner />Testing…{:else}{"Test"}{/if}
      </Button>{/if}<Button type="submit" variant="primary" disabled={save.isPending}>
        {#if save.isPending}
          <Spinner />Saving…{:else}{"Save monitor"}{/if}
      </Button>
    </div>
  </form>
</Dialog>

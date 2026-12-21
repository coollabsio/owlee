<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "@/svelte/Notifications.svelte";
  import { api } from "@/lib/api";
  import type { ErrorApp, InsightSite } from "@/lib/api";
  import type { TelemetrySource } from "@/lib/logs";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  let { site }: { site: InsightSite } = $props();
  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  let enabled = $state(untrack(() => site.accept_without_origin));

  let errorApp = $state(untrack(() => site.posthog_error_app_id ?? ""));
  function setErrorApp(next: typeof errorApp) {
    errorApp = next;
  }
  let logSource = $state(untrack(() => site.posthog_log_source_id ?? ""));
  function setLogSource(next: typeof logSource) {
    logSource = next;
  }
  const apps = createQuery(() => ({
    queryKey: ["apps", "posthog"],
    queryFn: () => api<ErrorApp[]>("/api/error-apps"),
  }));
  const scope = $derived(useListScope({ allProjects: true }));
  const sources = createQuery(() => ({
    queryKey: scope.key("telemetry-sources"),
    queryFn: () => api<TelemetrySource[]>(scope.path("/api/telemetry-sources")),
  }));
  const save = createMutation(() => ({
    mutationFn: async () => {
      if (enabled !== site.accept_without_origin) {
        await api<InsightSite>(`/api/sites/${site.id}/origin`, {
          method: "PUT",
          body: JSON.stringify({ accept_without_origin: enabled }),
        });
      }
      if (errorApp !== (site.posthog_error_app_id ?? "")) {
        await api<InsightSite>(`/api/sites/${site.id}/posthog-errors`, {
          method: "PUT",
          body: JSON.stringify({ posthog_error_app_id: errorApp || null }),
        });
      }
      if (logSource !== (site.posthog_log_source_id ?? "")) {
        await api<InsightSite>(`/api/sites/${site.id}/posthog-logs`, {
          method: "PUT",
          body: JSON.stringify({ posthog_log_source_id: logSource || null }),
        });
      }
    },
    onSuccess: () => {
      toast.success("PostHog settings saved");
      return client.invalidateQueries({ queryKey: ["sites"] });
    },
  }));
  const code = $derived(
    `posthog.init("${site.public_id}", {\n  api_host: "${site.posthog_host}",\n  cookieless_mode: "always",\n})`,
  );
  const recordings = $derived(apps.data?.find((app) => app.id === site.posthog_error_app_id)?.replays.enabled ?? false);
  const consentCode = $derived(
    `posthog.init("${site.public_id}", {\n  api_host: "${site.posthog_host}",\n  cookieless_mode: "on_reject",\n  opt_out_capturing_by_default: true,\n})\n\n// From your consent banner:\nposthog.opt_in_capturing()  // accepted\nposthog.opt_out_capturing() // rejected`,
  );
</script>

<LayerCard
  title="PostHog SDKs"
  info="Send page views, screens, custom events, errors and logs from PostHog's SDKs for web, mobile and servers."
>
  <form
    class="space-y-4"
    onsubmit={(event: Event) => {
      event.preventDefault();
      save.mutate();
    }}
  >
    <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
      Use the site's public id as the project token and this server as the host. Feature flags are set below. Surveys
      are not supported.
    </p>
    <CodeBlock file="posthog-js" {code} />
    {#if recordings}<p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
        The error app stores replays, but posthog-js records nothing in <code>cookieless_mode: "always"</code>. To
        record sessions, use this snippet instead: analytics stay cookieless until the visitor accepts, and recording
        starts after that.
      </p>
      <CodeBlock file="posthog-js with recordings" code={consentCode} />
    {/if}<label class="flex items-center gap-2 text-[0.8125rem] font-medium text-[var(--ui-fg-dim)]">
      <input
        type="checkbox"
        class="accent-[var(--ui-accent)]"
        disabled={!canEdit}
        checked={enabled}
        oninput={(event) => (enabled = event.currentTarget.checked)}
      />Accept events without an Origin
    </label>
    <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
      Mobile apps and servers send no Origin. The token is public, so the rate limits and the daily cap protect the
      site.
    </p>
    <div class="sm:w-72">
      <Field label="Send errors to">
        <Select
          aria-label="Send errors to"
          disabled={!canEdit}
          value={errorApp}
          options={[
            { value: "", label: "None" },
            ...(apps.data ?? []).map((app) => ({ value: app.id, label: app.name })),
          ]}
          onChange={setErrorApp}
        />
      </Field>
    </div>
    <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
      Errors that PostHog SDKs capture go to this error app, under its rules, and the SDKs report uncaught errors. When
      the app stores replays, posthog-js records sessions there too, after the visitor accepts (see the second snippet).
      None drops them.
    </p>
    <div class="sm:w-72">
      <Field label="Send logs to">
        <Select
          aria-label="Send logs to"
          disabled={!canEdit}
          value={logSource}
          options={[
            { value: "", label: "None" },
            ...(sources.data ?? []).map((source) => ({ value: source.id, label: source.name })),
          ]}
          onChange={setLogSource}
        />
      </Field>
    </div>
    <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
      Logs that PostHog SDKs send go to this telemetry source. The site's public id is public, so anyone who has it can
      then write logs to the source.
    </p>
    <ErrorText error={save.error} />
    {#if canEdit}
      <Button type="submit" variant="primary" disabled={save.isPending}>Save</Button>
    {/if}
  </form>
</LayerCard>

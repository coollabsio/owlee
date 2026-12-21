<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { InstanceSettings } from "@/lib/api";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let { settings }: { settings?: InstanceSettings } = $props();
  const client = useQueryClient();
  let errorQuota = $state(untrack(() => (settings ? String(settings.error_daily_quota) : "10000")));

  let analyticsQuota = $state(untrack(() => (settings ? String(settings.analytics_daily_quota) : "100000")));

  let fields = $state<Record<string, string>>({});

  const save = createMutation(() => ({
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
      errorQuota = String(data.error_daily_quota);
      analyticsQuota = String(data.analytics_daily_quota);
      fields = {};
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
</script>

<LayerCard
  title="Default caps"
  info="A safety valve so a runaway client cannot fill the disk. Each error app and site uses this number unless that app or site sets its own cap. Normal traffic should not reach it."
>
  <form
    class="grid gap-3 sm:grid-cols-2"
    onsubmit={(event) => {
      event.preventDefault();
      save.mutate();
    }}
  >
    <Field label="Errors per app per day" error={fields.error_daily}>
      <Input
        inputmode="numeric"
        value={errorQuota}
        oninput={(event) => (errorQuota = event.currentTarget.value)}
        required
      />
    </Field><Field label="Analytics events per site per day" error={fields.analytics_daily}>
      <Input
        inputmode="numeric"
        value={analyticsQuota}
        oninput={(event) => (analyticsQuota = event.currentTarget.value)}
        required
      />
    </Field>
    <div class="sm:col-span-2">
      <Button variant="primary" type="submit" disabled={save.isPending || !settings}>Save quotas</Button><ErrorText
        error={save.error}
      />
    </div>
  </form>
</LayerCard>

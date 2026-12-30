<script lang="ts">
  import type { Agent } from "@/lib/api";
  import type { AgentCheckDraft, CheckType, SetupFormat } from "@/lib/agent-setup";
  import { agentSnippet, CHECK_TYPES, usesPassword } from "@/lib/agent-setup";
  import { FORMATS, FORMAT_HINTS, TYPE_OPTIONS } from "./helpers.svelte";
  import Snippet from "./Snippet.svelte";
  import X from "reicon-svelte/icons/X";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Segmented from "@/svelte/components/ui/Segmented.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Switch from "@/svelte/components/ui/Switch.svelte";
  import ConnectStatus from "./ConnectStatus.svelte";
  let { token, connecting, onDone }: { token: string | null; connecting?: Agent; onDone: () => void } = $props();
  let checks = $state<AgentCheckDraft[]>([
    { name: "Main DB", type: "postgres", target: "localhost:5432", user: "status", database: "app", password: true },
  ]);

  let format = $state<SetupFormat>("docker");
  function setFormat(next: typeof format) {
    format = next;
  }
  const snippet = $derived(agentSnippet(format, { server: window.location.origin, token: token ?? "<token>", checks }));
  const hasPassword = $derived(checks.some(usesPassword));
  function update(index: number, change: Partial<AgentCheckDraft>) {
    checks = checks.map((check, i) => (i === index ? { ...check, ...change } : check));
  }
  function changeType(index: number, type: CheckType) {
    const check = checks[index];
    const spec = CHECK_TYPES[type];
    update(index, {
      type,
      ...(check.target === CHECK_TYPES[check.type].target ? { target: spec.target } : {}),
      ...(spec.user === "optional" ? { user: "" } : {}),
    });
  }
</script>

<div class="flex flex-col gap-4">
  {#if token}
    <Snippet label="Token" value={token} />
  {/if}
  <div>
    <div class="grid grid-cols-1 items-center gap-2 sm:grid-cols-[9rem_9rem_minmax(0,1fr)_7rem_7rem_2rem]">
      {#each ["Name", "Type", "Target", "User", "Database", ""] as label}
        <div class="field-label mb-0 hidden sm:block">
          {label}
        </div>
      {/each}
      {#each checks as check, index}{const spec = $derived(CHECK_TYPES[check.type])}<Input
          value={check.name}
          oninput={(event) => update(index, { name: event.currentTarget.value })}
          placeholder="Name"
          aria-label={`Check ${index + 1} name`}
        /><Select
          value={check.type}
          options={TYPE_OPTIONS}
          onChange={(type) => changeType(index, type)}
          aria-label={`Check ${index + 1} type`}
        /><Input
          value={check.target}
          oninput={(event) => update(index, { target: event.currentTarget.value })}
          placeholder={spec.target}
          aria-label={`Check ${index + 1} target`}
        />
        {#if spec.user}
          <Input
            value={check.user}
            oninput={(event) => update(index, { user: event.currentTarget.value })}
            placeholder={spec.user === "required" ? "User" : "Optional"}
            aria-label={`Check ${index + 1} user`}
          />
        {:else}
          <div class="hidden sm:block"></div>
        {/if}
        {#if spec.database}
          <Input
            value={check.database}
            oninput={(event) => update(index, { database: event.currentTarget.value })}
            placeholder="Database"
            aria-label={`Check ${index + 1} database`}
          />
        {:else}{#if spec.password === "optional"}<label
              class="flex items-center gap-2 text-[0.75rem] text-[var(--ui-fg-dim)]"
            >
              <Switch
                checked={check.password}
                onCheckedChange={(password) => update(index, { password })}
                aria-label={`Check ${index + 1} uses a password`}
              />Password
            </label>{:else}
            <div class="hidden sm:block"></div>
          {/if}
        {/if}
        {#if checks.length > 1}
          <Button
            variant="ghost"
            aria-label={`Remove check ${index + 1}`}
            onclick={() => (checks = checks.filter((_, i) => i !== index))}
          >
            <X class="size-3.5"></X>
          </Button>
        {:else}
          <div class="hidden sm:block"></div>
        {/if}
      {/each}
    </div>
    <Button
      size="sm"
      class="mt-2"
      onclick={() =>
        (checks = [
          ...checks,
          { name: "", type: "http", target: CHECK_TYPES.http.target, user: "", database: "", password: true },
        ])}
    >
      Add check
    </Button>
  </div>
  <div class="flex flex-col gap-2">
    <div><Segmented aria-label="Setup method" value={format} options={FORMATS} onChange={setFormat} /></div>
    <Snippet label="Setup" value={snippet} />
    <p class="text-[0.75rem] text-[var(--ui-fg-faint)]">
      {hasPassword ? "Replace <password> on the host, so passwords never leave it. " : ""}{FORMAT_HINTS[format]}
    </p>
  </div>
  {#if connecting}
    <ConnectStatus agent={connecting} />
  {/if}
  <div class="flex justify-end"><Button variant="highlighted" onclick={onDone}>Done</Button></div>
</div>

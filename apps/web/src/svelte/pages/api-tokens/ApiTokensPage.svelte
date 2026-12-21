<script lang="ts">
  import { untrack } from "svelte";
  import { API_PRODUCTS } from "@/lib/api";
  import type { ApiScope } from "@/lib/api";
  import { route } from "@/svelte/lib/router.svelte";
  import type { Issued } from "./helpers.svelte";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import CopyInput from "@/svelte/components/ui/CopyInput.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import CreateTokenDialog from "./CreateTokenDialog.svelte";
  import IssuedToken from "./IssuedToken.svelte";
  import TokenList from "./TokenList.svelte";

  const origin = $derived(window.location.origin);
  const params = $derived(new URLSearchParams(route.search));
  const preset = $derived(
    API_PRODUCTS.flatMap(({ product, accesses }) => accesses.map((access): ApiScope => `${product}:${access}`)).find(
      (scope) => scope === params.get("scope"),
    ),
  );
  let creating = $state(untrack(() => preset !== undefined));

  let issued = $state<Issued | null>(null);
  function setIssued(next: typeof issued) {
    issued = next;
  }
</script>

<SettingsView title="API & MCP">
  <LayerCard
    title="MCP endpoint"
    info="Add this URL to your AI tool as a remote MCP server, with a token in the Authorization header."
  >
    <div class="flex flex-col gap-3">
      <CopyInput value={`${origin}/api/mcp`} label="Copy MCP endpoint" />
      <div class="flex flex-col gap-1">
        <span class="text-[0.75rem] text-[var(--ui-fg-dim)]">
          OpenAPI document of the token API, readable without a token
        </span><CopyInput value={`${origin}/api/v1/openapi.json`} label="Copy OpenAPI URL" />
      </div>
      <p class="text-[0.75rem] text-[var(--ui-fg-faint)]">
        A token acts as you, with your current role in this workspace. Its access can narrow that, never widen it. If
        your role changes or you leave the workspace, the token follows.
      </p>
    </div>
  </LayerCard><TokenList onCreate={() => (creating = true)} onIssued={setIssued} /><CreateTokenDialog
    open={creating}
    defaultScopes={preset ? [preset] : ["errors:read"]}
    onClose={() => (creating = false)}
    onIssued={(token) => {
      creating = false;
      issued = token;
    }}
  /><Dialog
    open={issued !== null}
    wide
    title={issued ? `${issued.name} is ready` : "Token"}
    description="Copy this token now. Owlee stores only its hash and cannot show it again."
    onClose={() => (issued = null)}
  >
    {#if issued}
      <IssuedToken token={issued.token} {origin} />
    {/if}
    {#snippet footer()}
      <Button type="button" variant="highlighted" onclick={() => (issued = null)}>Done</Button>
    {/snippet}
  </Dialog>
</SettingsView>

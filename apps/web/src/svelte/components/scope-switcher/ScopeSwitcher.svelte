<script lang="ts">
  import { createMutation } from "@tanstack/svelte-query";
  import { createWorkspace } from "@/lib/api";
  import { useMe, selectProject, switchWorkspace, useWorkspace } from "@/svelte/lib/workspace.svelte";
  import { cn } from "@/lib/utils";
  import { navigate } from "@/svelte/lib/router.svelte";
  import { useMenu } from "./helpers.svelte";
  import ChevronExpandY from "reicon-svelte/icons/ChevronExpandY";
  import Plus from "reicon-svelte/icons/Plus";
  import Settings from "reicon-svelte/icons/Settings";
  import ProjectDot from "@/svelte/components/project/ProjectDot.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Option from "./Option.svelte";
  let { onNavigate, topbar = false }: { onNavigate?: () => void; topbar?: boolean } = $props();

  const me = useMe();
  const { workspace, projects, project } = $derived(useWorkspace());
  let creating = $state(false);

  let name = $state("");

  const menu = useMenu(() => (creating = false));
  const current = $derived(projects.find((item) => item.id === project));
  const projectName = $derived(current?.name ?? "All projects");
  function done() {
    menu.close();
    onNavigate?.();
  }
  function chooseProject(id: string) {
    selectProject(workspace.id, id);
    menu.close();
  }
  function openWorkspace(id: string) {
    done();
    if (id === workspace.id) return;
    navigate("/");
    switchWorkspace(id);
  }
  const create = createMutation(() => ({
    mutationFn: () => createWorkspace(name.trim()),
    onSuccess: (created) => {
      name = "";
      openWorkspace(created.id);
    },
  }));
  function submit(event: Event) {
    event.preventDefault();
    create.mutate();
  }
</script>

<div class={cn("scope-switcher profile-menu", topbar && "is-topbar")} bind:this={menu.root}>
  <button
    type="button"
    class="scope-trigger"
    title={`${workspace.name} / ${projectName}`}
    aria-label={`Workspace ${workspace.name}, project ${projectName}`}
    aria-haspopup="true"
    aria-expanded={menu.open}
    onclick={menu.toggle}
  >
    <span class="scope-avatar" aria-hidden="true">{workspace.name.trim().charAt(0).toUpperCase() || "W"}</span><span
      class="scope-text"
    >
      <span class="scope-workspace">{workspace.name}</span><span class="scope-project">
        <ProjectDot color={current?.color ?? "var(--ui-fg-faint)"} /><span class="truncate">{projectName}</span>
      </span>
    </span><ChevronExpandY class="scope-chevron" aria-hidden="true"></ChevronExpandY>
  </button>
  {#if menu.open}
    <div class="profile-menu-panel">
      <div class="scope-heading">Projects</div>
      <Option selected={project === "all"} onClick={() => chooseProject("all")}>
        <ProjectDot color="var(--ui-fg-faint)" /><span class="truncate">All projects</span>
      </Option>
      {#each projects as item}{#key item.id}<Option
            selected={item.id === project}
            onClick={() => chooseProject(item.id)}
          >
            <ProjectDot color={item.color} /><span class="truncate">{item.name}</span>
          </Option>{/key}{/each}<a
        data-route
        class="listbox-option scope-muted"
        href="/settings/projects"
        onclick={done}
      >
        <Settings class="size-3.5 shrink-0" aria-hidden="true"></Settings>Manage projects
      </a>
      <div class="profile-menu-divider"></div>
      <div class="scope-heading">Workspaces</div>
      {#each me.data?.workspaces ?? [] as item}{#key item.id}<Option
            selected={item.id === workspace.id}
            onClick={() => openWorkspace(item.id)}
          >
            <span class="scope-avatar is-small" aria-hidden="true">
              {item.name.trim().charAt(0).toUpperCase() || "W"}
            </span><span class="truncate">{item.name}</span>
          </Option>{/key}{/each}
      {#if creating}<form class="flex flex-col gap-2 p-1" onsubmit={submit}>
          <Input
            autofocus
            required
            value={name}
            oninput={(event) => (name = event.currentTarget.value)}
            placeholder="Workspace name"
            aria-label="Workspace name"
          /><ErrorText error={create.error} />
          <div class="flex justify-end gap-2">
            <Button type="button" size="sm" onclick={() => (creating = false)}>Cancel</Button><Button
              type="submit"
              size="sm"
              variant="primary"
              disabled={create.isPending || !name.trim()}
            >
              {create.isPending ? "Creating…" : "Create"}
            </Button>
          </div>
        </form>{:else}
        <button type="button" class="listbox-option scope-muted" onclick={() => (creating = true)}>
          <Plus class="size-3.5 shrink-0" aria-hidden="true"></Plus>Create workspace
        </button>
      {/if}<a data-route class="listbox-option scope-muted" href="/settings" onclick={done}>
        <Settings class="size-3.5 shrink-0" aria-hidden="true"></Settings>Workspace settings
      </a>
    </div>
  {/if}
</div>

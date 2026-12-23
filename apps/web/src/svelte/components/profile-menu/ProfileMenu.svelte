<script lang="ts">
  import type { User } from "@/lib/api";
  import { cn } from "@/lib/utils";
  import { initials, userColor } from "./helpers.svelte";
  import Brush from "reicon-svelte/icons/Brush";
  import ChevronDown from "reicon-svelte/icons/ChevronDown";
  import Logout from "reicon-svelte/icons/Logout";
  import UserIcon from "reicon-svelte/icons/User";

  let {
    user,
    onLogout,
    onNavigate,
    compact = false,
  }: {
    user?: User;
    onLogout: () => Promise<void>;
    onNavigate?: () => void;
    /** Avatar and chevron with the menu opening down, for the mobile top bar. */
    compact?: boolean;
  } = $props();
  let open = $state(false);

  let loggingOut = $state(false);

  let logoutFailed = $state(false);

  let root = $state<HTMLDivElement | null>(null);
  const panelId = $props.id();
  const name = $derived(user?.display_name || "Account");
  const avatarStyle = $derived(user ? { "--avatar-color": userColor(user.id) } : undefined);
  function close() {
    open = false;
    logoutFailed = false;
  }
  function go() {
    close();
    onNavigate?.();
  }
  async function logout() {
    loggingOut = true;
    logoutFailed = false;
    try {
      await onLogout();
      close();
      onNavigate?.();
    } catch {
      logoutFailed = true;
    } finally {
      loggingOut = false;
    }
  }
  $effect(() => {
    if (!open) return;
    function onKey(event: KeyboardEvent) {
      if (event.key === "Escape") {
        event.stopPropagation();
        close();
      }
    }
    function onPointer(event: PointerEvent) {
      if (!root?.contains(event.target as Node)) close();
    }
    document.addEventListener("keydown", onKey);
    document.addEventListener("pointerdown", onPointer);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("pointerdown", onPointer);
    };
  });
</script>

<div class={cn("profile-menu", compact && "is-compact")} bind:this={root}>
  <button
    type="button"
    class="button profile-trigger"
    title={name}
    aria-label={`Account menu for ${name}`}
    aria-haspopup="true"
    aria-expanded={open}
    aria-controls={panelId}
    onclick={() => (open ? close() : (open = true))}
  >
    <span
      class={cn("profile-avatar", user && "is-tinted")}
      style:--avatar-color={avatarStyle?.["--avatar-color"]}
      aria-hidden="true"
    >
      {initials(user?.display_name || user?.email || "A")}
    </span><span class="profile-trigger-name">{name}</span><ChevronDown
      class={cn("profile-chevron", open && "is-open")}
      aria-hidden="true"
    ></ChevronDown>
  </button>
  {#if open}
    <div id={panelId} class="profile-menu-panel">
      <div class="profile-menu-identity">
        <div class="profile-menu-name">{name}</div>
        {#if user?.email}
          <div class="profile-menu-email">{user.email}</div>
        {/if}
      </div>
      <div class="profile-menu-divider"></div>
      <a data-route class="listbox-option" href="/profile" onclick={go}>
        <span class="flex items-center gap-2"><UserIcon class="size-4 opacity-80"></UserIcon>Account settings</span>
      </a><a data-route class="listbox-option" href="/profile/appearance" onclick={go}>
        <span class="flex items-center gap-2"><Brush class="size-4 opacity-80"></Brush>Appearance</span>
      </a>
      <div class="profile-menu-divider"></div>
      <button type="button" class="listbox-option is-danger" disabled={loggingOut} onclick={() => void logout()}>
        <span class="flex items-center gap-2">
          <Logout class="size-4 opacity-90"></Logout>{loggingOut ? "Logging out…" : "Log out"}
        </span>
      </button>
      {#if logoutFailed}<p class="px-2 py-1.5 text-xs text-[var(--color-error)]" role="alert">
          Could not log out. Please try again.
        </p>
      {/if}
    </div>
  {/if}
</div>

<script lang="ts">
  import { initials, userColor } from "./helpers.svelte";
  let { id, name }: { id: string; name: string } = $props();
</script>

<span class="profile-avatar is-tinted is-row" style:--avatar-color={userColor(id)} aria-hidden="true">
  {initials(name)}
</span>

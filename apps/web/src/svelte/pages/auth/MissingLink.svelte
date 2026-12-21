<script lang="ts">
  let { to, label }: { to: string; label: string } = $props();
</script>

<p class="text-sm text-[var(--ui-fg-faint)]">
  Open the link from the email. <a data-route class="auth-text-link" href={to}>{label}</a>
</p>

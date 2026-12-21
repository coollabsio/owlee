<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { Meta } from "@/lib/api";
  import AuthShell from "./AuthShell.svelte";
  import LoginForm from "./LoginForm.svelte";

  const meta = createQuery(() => ({ queryKey: ["meta"], queryFn: () => api<Meta>("/api/meta") }));
  const footer = $derived(meta.data?.signup_open ? signupLink : meta.data && !meta.data.setup_complete ? setupHint : null);
</script>

{#snippet signupLink()}Need an account? <a data-route class="auth-text-link" href="/register">Create one</a>{/snippet}
{#snippet setupHint()}Open the setup URL in the server logs. Restart the server to print a new one.{/snippet}
<AuthShell title="Sign in" subtitle="Status pages and uptime for the coolLabs stack." {footer}><LoginForm /></AuthShell>

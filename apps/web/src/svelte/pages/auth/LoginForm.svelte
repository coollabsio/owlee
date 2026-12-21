<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { Meta, User } from "@/lib/api";
  import { route, navigate } from "@/svelte/lib/router.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";

  const location = route;
  const client = useQueryClient();
  const demoQuery = createQuery(() => ({ queryKey: ["meta"], queryFn: () => api<Meta>("/api/meta") }));
  const demo = $derived(demoQuery.data?.demo);
  let typedEmail = $state<string | null>(null);

  let typedPassword = $state<string | null>(null);

  const email = $derived(typedEmail ?? demo?.email ?? "");
  const password = $derived(typedPassword ?? demo?.password ?? "");
  let fields = $state<Record<string, string>>({});

  const from = $derived(new URLSearchParams(location.search).get("from"));
  const mutation = createMutation(() => ({
    mutationFn: () => api<User>("/api/auth/login", { method: "POST", body: JSON.stringify({ email, password }) }),
    onSuccess: () => {
      client.clear();
      // Only a path on this origin: `//host` would leave it.
      navigate(from?.startsWith("/") && !from.startsWith("//") ? from : "/", { replace: true });
    },
    onError: (error) => {
      fields = error instanceof ApiError ? (error.fields ?? {}) : {};
    },
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    mutation.mutate();
  }
</script>

<form class="space-y-4" onsubmit={submit}>
  <Field label="Email" error={fields.email}>
    <Input
      type="email"
      required
      value={email}
      oninput={(event) => (typedEmail = event.currentTarget.value)}
      placeholder="you@coollabs.io"
    />
  </Field><Field label="Password" error={fields.password}>
    <Input type="password" required value={password} oninput={(event) => (typedPassword = event.currentTarget.value)} />
  </Field><ErrorText error={mutation.error} /><Button
    class="w-full"
    variant="primary"
    type="submit"
    disabled={mutation.isPending}
  >
    {#if mutation.isPending}
      <Spinner />Working…{:else}{"Sign in"}{/if}
  </Button>
  <p class="text-center text-[0.8125rem]">
    <a data-route class="auth-text-link" href="/forgot-password">Forgot password?</a>
  </p>
</form>

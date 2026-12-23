<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { Meta } from "@/lib/api";
  import type { Snippet } from "svelte";
  import type { Content } from "@/svelte/lib/shared.svelte";
  import Logo from "@/svelte/app/Shell/Logo.svelte";
  import ContentView from "@/svelte/ContentView.svelte";
  let {
    title,
    subtitle,
    footer,
    children,
  }: {
    title: string;
    subtitle: string;
    footer: Content;
    children: Snippet;
  } = $props();
  const meta = createQuery(() => ({ queryKey: ["meta"], queryFn: () => api<Meta>("/api/meta") }));
</script>

<section class="auth-shell">
  <div class="auth-shell-content">
    <div class="w-full max-w-[27rem]">
      <div class="mb-5 text-center">
        <Logo className="mx-auto mb-3 size-10" />
        <div class="text-[0.9375rem] font-semibold tracking-tight text-[var(--ui-fg)]">Owlee</div>
        <div class="text-[0.6875rem] text-[var(--ui-fg-faint)]">coolLabs</div>
      </div>
      <div class="auth-card">
        <div class="auth-card-heading">
          <h1><ContentView value={title} /></h1>
          <p>{subtitle}</p>
        </div>
        <div class="auth-card-body">{@render children?.()}</div>
        {#if footer}<footer class="auth-card-footer"><ContentView value={footer} /></footer>{/if}
      </div>
      {#if meta.data?.demo}<p class="mt-4 text-center text-xs text-[var(--ui-fg-faint)]">
          Seeded demo: {meta.data.demo.email} / {meta.data.demo.password}
        </p>
      {/if}
    </div>
  </div>
</section>

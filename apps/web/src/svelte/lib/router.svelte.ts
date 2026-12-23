import { onMount, untrack } from "svelte";

type Options = { replace?: boolean; state?: unknown };
export const route = $state({
  pathname: location.pathname,
  hash: location.hash,
  key: 0,
  search: location.search,
  state: history.state,
  action: "POP",
  params: {} as Record<string, string>,
});

function sync(action: string) {
  route.key = untrack(() => route.key) + 1;
  route.hash = location.hash;
  route.pathname = location.pathname;
  route.search = location.search;
  route.state = history.state;
  route.action = action;
}

export function navigate(to: string | { pathname: string; search: string }, options: Options = {}) {
  const url = new URL(typeof to === "string" ? to : to.pathname + (to.search && "?" + to.search), location.href);
  if (url.origin !== location.origin) return;
  // route.state is a $state proxy, and history cannot clone a proxy.
  const state = $state.snapshot(options.state) ?? null;
  if (options.replace) history.replaceState(state, "", url);
  else history.pushState(state, "", url);
  sync(options.replace ? "REPLACE" : "PUSH");
}

export function setParams(params: URLSearchParams | Record<string, string> | string, options?: Options) {
  const url = new URL(location.href);
  url.search = new URLSearchParams(params).toString();
  navigate(url.href, options);
}

export function listen() {
  onMount(() => {
    const pop = () => sync("POP");
    function click(event: MouseEvent) {
      if (event.defaultPrevented || event.button || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey)
        return;
      const link = event.target instanceof Element && event.target.closest<HTMLAnchorElement>("a[data-route]");
      if (!link || link.target || link.hasAttribute("download") || link.origin !== location.origin) return;
      event.preventDefault();
      navigate(link.href, { replace: link.href === location.href });
    }
    window.addEventListener("popstate", pop);
    document.addEventListener("click", click);
    return () => {
      window.removeEventListener("popstate", pop);
      document.removeEventListener("click", click);
    };
  });
}

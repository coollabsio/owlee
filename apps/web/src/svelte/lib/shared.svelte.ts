import type { Snippet } from "svelte";
import { createSubscriber } from "svelte/reactivity";
import { getAppearance, subscribeAppearance } from "@/lib/appearance";
export type Content = Snippet | string | number | null | undefined;
const subscribe = createSubscriber(subscribeAppearance);
export function useAppearance() {
  subscribe();
  return getAppearance();
}
export function documentTitle(title?: string) {
  if (!title) return;
  document.title = title + " · Owlee";
  return () => {
    document.title = "Owlee";
  };
}

import { createSubscriber } from "svelte/reactivity";
import * as utils from "@/lib/utils";

// Svelte renders a text again only when its data changes, so texts that depend on the current time read this clock.
const clock = createSubscriber((update) => {
  const timer = setInterval(update, 30_000);
  return () => clearInterval(timer);
});
export function timeAgo(...args: Parameters<typeof utils.timeAgo>) {
  clock();
  return utils.timeAgo(...args);
}
export function span(...args: Parameters<typeof utils.span>) {
  clock();
  return utils.span(...args);
}
export function intakeSummary(...args: Parameters<typeof utils.intakeSummary>) {
  clock();
  return utils.intakeSummary(...args);
}

import { onDestroy } from "svelte";
export type ButtonVariant = "default" | "primary" | "highlighted" | "danger" | "error" | "ghost";
export type SegmentedOption<T extends string> = {
  value: T;
  label: string;
  disabled?: boolean;
  title?: string;
  included?: boolean;
};
export type SelectOption<T extends string> = { value: T; label: string };
export const focusable =
  'a[href], button:not(:disabled), input:not(:disabled), textarea:not(:disabled), select:not(:disabled), [tabindex]:not([tabindex="-1"])';
export type RowAction = { label: string; onSelect: () => void; danger?: boolean; disabled?: boolean };

export function useCopy() {
  let copied = $state(false);
  let timer: ReturnType<typeof setTimeout> | undefined = undefined;
  onDestroy(() => clearTimeout(timer));
  async function copy(text: string) {
    await navigator.clipboard.writeText(text);
    copied = true;
    clearTimeout(timer);
    timer = setTimeout(() => (copied = false), 1500);
  }
  return {
    get copied() {
      return copied;
    },
    copy,
  };
}

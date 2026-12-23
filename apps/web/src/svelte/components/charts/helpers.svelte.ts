export const barColor: Record<string, string> = {
  up: "bg-[var(--ui-success)]",
  degraded: "bg-[var(--ui-warning)]",
  partial: "bg-[var(--ui-warning)]",
  down: "bg-[var(--ui-error)]",
  maintenance: "bg-[var(--ui-accent)]",
  empty: "bg-[var(--ui-divider)]",
};
export function day(seconds: number) {
  return new Date(seconds * 1000).toISOString().slice(0, 10);
}
export type ChartLine = { label: string; color: string; values: number[] };
export function axisTime(ms: number) {
  return new Date(ms).toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  });
}

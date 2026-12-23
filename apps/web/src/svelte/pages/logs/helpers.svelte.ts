import type { LogLevel } from "@/lib/logs";
export const LEVEL_TONE: Record<
  LogLevel,
  "neutral" | "info" | "warning" | "error"
> = {
  trace: "neutral",
  debug: "neutral",
  info: "info",
  warn: "warning",
  error: "error",
  fatal: "error",
};
export const HELP: [string, string][] = [
  ["timeout", "the message contains this text"],
  ['"connection reset"', "the message contains this phrase"],
  ["service:api", "a column: service, level, env, host, trace"],
  ["level:>=warn", "warn, error, and fatal"],
  ["http.route:/checkout", "an attribute"],
  ["-env:dev", "not"],
  ["a b", "both must match"],
];
export function logTime(ms: number) {
  return new Date(ms).toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    fractionalSecondDigits: 3,
    hour12: false,
  });
}

import type { Delivery } from "@/lib/api";
import { formatTime } from "@/lib/utils";
export const providers = [
  "email",
  "webhook",
  "slack",
  "discord",
  "telegram",
  "ntfy",
] as const;
export const keepMonitors = "__keep";
export function deliveryStatus(delivery: Delivery): string {
  // A pending delivery without an error is mid-attempt; with one, it waits for a retry.
  if (
    delivery.status === "pending" &&
    delivery.error &&
    delivery.next_attempt_at
  )
    return `retry at ${formatTime(delivery.next_attempt_at)}`;
  return delivery.status;
}

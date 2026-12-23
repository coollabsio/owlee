import type { LinkHost } from "@/lib/api";
export const verifyLink = (host: string) =>
  `/domains?add=${encodeURIComponent(host)}`;
export function hostStatus(host: LinkHost) {
  if (!host.enabled) return { label: "Off", tone: "neutral" } as const;
  if (!host.verified) return { label: "Unverified", tone: "warning" } as const;
  return { label: "Enabled", tone: "success" } as const;
}

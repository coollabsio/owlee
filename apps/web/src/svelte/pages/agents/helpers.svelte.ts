import { CHECK_TYPES } from "@/lib/agent-setup";
import type { CheckType } from "@/lib/agent-setup";
import type { SetupFormat } from "@/lib/agent-setup";
export const FORMATS: { value: SetupFormat; label: string }[] = [
  { value: "docker", label: "Docker" },
  { value: "compose", label: "Compose" },
  { value: "systemd", label: "Linux (systemd)" },
];
export const FORMAT_HINTS: Record<SetupFormat, string> = {
  docker:
    "Replace <network> with the Docker network of the targets, and use their container names as targets.",
  compose:
    "Paste it under services: of the compose file that runs the targets, and use their service names as targets.",
  systemd: "Run it as root on the host.",
};
export const TYPE_OPTIONS = (Object.keys(CHECK_TYPES) as CheckType[]).map(
  (type) => ({
    value: type,
    label: CHECK_TYPES[type].label,
  }),
);

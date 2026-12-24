import type { Monitor } from "@/lib/api";
import type { JobType } from "@/lib/monitor-target";
import { formatTime, fullTime, timeAgo } from "@/lib/utils";

const intervals = [15, 30, 60, 300, 600, 1800, 3600];
const heartbeatIntervals = [...intervals, 86_400, 604_800, 2_678_400];

function durationLabel(seconds: number) {
  if (seconds > 86_400 && seconds % 86_400 === 0) return `${seconds / 86_400} days`;
  if (seconds > 3600 && seconds % 3600 === 0) return `${seconds / 3600} h`;
  if (seconds >= 60 && seconds % 60 === 0) return `${seconds / 60} min`;
  return `${seconds}s`;
}

/** The API accepts any interval, so a saved one that is not in the list stays selectable. */
export function intervalOptions(jobType: JobType, saved?: number) {
  const seconds = new Set(jobType === "heartbeat" ? heartbeatIntervals : intervals);
  if (saved) seconds.add(saved);
  return [...seconds].sort((a, b) => a - b).map((value) => ({ value: String(value), label: durationLabel(value) }));
}

/** What a new monitor starts with when its type changes to or from heartbeat. */
export function typeDefaults(from: JobType, to: JobType) {
  if ((from === "heartbeat") === (to === "heartbeat")) return {};
  return to === "heartbeat"
    ? { interval_seconds: "86400", failure_threshold: "1", expected_status: "", degraded_after_ms: "" }
    : { interval_seconds: "60", failure_threshold: "3" };
}

export const timeZones = [...new Set(["UTC", ...Intl.supportedValuesOf("timeZone")])];

export function waitsForFirstPing(monitor: Monitor) {
  return monitor.job_type === "heartbeat" && monitor.active && monitor.state === "pending" && !monitor.last_ping_at;
}

/** Monitors of two environments can share a slug. */
export function heartbeatKey(monitor: Monitor) {
  return monitor.environment && monitor.environment !== "production" ? `${monitor.slug} (${monitor.environment})` : monitor.slug;
}

/** The crontab line of a job that reports its exit code. */
export function crontabLine(monitor: Monitor) {
  return `${monitor.crontab || "0 3 * * *"} /path/to/job.sh; curl -fsS -m 10 --retry 5 "${monitor.ping_url}?status=$?"`;
}

export function heartbeatDetails(monitor: Monitor): { label: string; value: string; title?: string }[] {
  const details = [
    { label: "Schedule", value: monitor.crontab ? `${monitor.crontab} (${monitor.timezone})` : `Every ${durationLabel(monitor.interval_seconds)}` },
    { label: "Grace period", value: durationLabel(monitor.grace_seconds ?? 0) },
  ];
  if (!monitor.last_ping_at) return [...details, { label: "Last ping", value: "Never" }];
  const pinged = [...details, { label: "Last ping", value: timeAgo(monitor.last_ping_at), title: fullTime(monitor.last_ping_at) }];
  if (!monitor.active) return pinged;
  return [...pinged, { label: "Next deadline", value: formatTime(monitor.next_check_at), title: fullTime(monitor.next_check_at) }];
}

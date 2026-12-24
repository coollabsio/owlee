import { expect, test } from "bun:test";
import type { Monitor } from "./api";
import { crontabLine, heartbeatDetails, intervalOptions, waitsForFirstPing } from "./heartbeat";

const heartbeat = {
  job_type: "heartbeat",
  active: true,
  state: "pending",
  interval_seconds: 86_400,
  grace_seconds: 300,
  crontab: "",
  timezone: "UTC",
  last_ping_at: null,
  next_check_at: "2026-12-24T03:05:00Z",
  ping_url: "https://owlee.example.com/api/heartbeat/abc",
} as unknown as Monitor;

test("a saved interval that is not in the list stays selectable", () => {
  expect(intervalOptions("heartbeat", 7200)).toContainEqual({ value: "7200", label: "2 h" });
  expect(intervalOptions("heartbeat").slice(-3).map((option) => option.label)).toEqual(["24 h", "7 days", "31 days"]);
  expect(intervalOptions("http").at(-1)).toEqual({ value: "3600", label: "60 min" });
});

test("a heartbeat waits for its first ping and shows a deadline only after it", () => {
  const labels = (monitor: Monitor) => heartbeatDetails(monitor).map((detail) => detail.label);
  expect(waitsForFirstPing(heartbeat)).toBe(true);
  expect(labels(heartbeat)).not.toContain("Next deadline");

  const pinged = { ...heartbeat, state: "up", last_ping_at: "2026-12-23T03:00:00Z" } as Monitor;
  expect(waitsForFirstPing(pinged)).toBe(false);
  expect(labels(pinged)).toContain("Next deadline");
  expect(labels({ ...pinged, active: false })).not.toContain("Next deadline");
});

test("the crontab line uses the schedule of the monitor", () => {
  expect(crontabLine(heartbeat)).toBe(
    '0 3 * * * /path/to/job.sh; curl -fsS -m 10 --retry 5 "https://owlee.example.com/api/heartbeat/abc?status=$?"',
  );
  expect(crontabLine({ ...heartbeat, crontab: "@daily" })).toStartWith("@daily /path/to/job.sh;");
});

import { expect, test } from "bun:test";
import { clock, mergeSegments, replayTimeline, watchReplayPath } from "./replay";

test("segments merge by time and keep recorded order on equal timestamps", () => {
  const merged = mergeSegments([
    [{ type: 4, timestamp: 1_700_000_000_100 }, { type: 2, timestamp: 1_700_000_000_100 }, { type: 3, timestamp: 1_700_000_000_300 }],
    [{ type: 3, timestamp: 1_700_000_000_200 }],
  ]);
  expect(merged.map((event) => `${event.type}@${event.timestamp}`)).toEqual([
    "4@1700000000100",
    "2@1700000000100",
    "3@1700000000200",
    "3@1700000000300",
  ]);
});

test("custom events with timestamps in seconds merge in ms order", () => {
  const merged = mergeSegments([
    [{ type: 4, timestamp: 1_795_468_793_300 }, { type: 5, timestamp: 1_795_468_793.266 }, { type: 3, timestamp: 1_795_468_794_000 }],
  ]);
  expect(merged.map((event) => `${event.type}@${event.timestamp}`)).toEqual([
    "5@1795468793266",
    "4@1795468793300",
    "3@1795468794000",
  ]);
});

test("the timeline reads SDK breadcrumbs, navigations, and errors in time order", () => {
  const events = [
    { type: 3, timestamp: 1_000 },
    { type: 5, timestamp: 1_500, data: { tag: "breadcrumb", payload: { timestamp: 2, category: "ui.click", message: "button#save" } } },
    { type: 5, timestamp: 1_600, data: { tag: "breadcrumb", payload: { timestamp: 1.25, category: "navigation", data: { from: "/", to: "/cart" } } } },
    { type: 5, timestamp: 1_700, data: { tag: "performanceSpan", payload: { op: "navigation.push", description: "/checkout", startTimestamp: 4 } } },
    { type: 5, timestamp: 1_800, data: { tag: "performanceSpan", payload: { op: "resource.fetch", description: "/api", startTimestamp: 1 } } },
  ];
  const error = { eventId: "e1", issueId: "i1", title: "TypeError: x is undefined", timestampMs: 3_000 };
  expect(replayTimeline(events, [error])).toEqual([
    { kind: "breadcrumb", atMs: 2_000, label: "ui.click", detail: "button#save" },
    { kind: "error", atMs: 3_000, label: "TypeError: x is undefined", detail: null, error },
    { kind: "navigation", atMs: 4_000, label: "/checkout", detail: null },
  ]);
});

test("one history change shows once: the SDK records it as a navigation breadcrumb and a navigation.push span", () => {
  const events = [
    { type: 5, timestamp: 1_000, data: { tag: "breadcrumb", payload: { timestamp: 4.5, category: "navigation", data: { from: "/", to: "/second-page" } } } },
    { type: 5, timestamp: 1_100, data: { tag: "performanceSpan", payload: { op: "navigation.push", description: "https://shop.example.com/second-page", startTimestamp: 4.502 } } },
  ];
  expect(replayTimeline(events, [])).toEqual([
    { kind: "navigation", atMs: 4_502, label: "https://shop.example.com/second-page", detail: null },
  ]);
});

test("the timeline reads page loads and posthog-js page changes once each", () => {
  const events = [
    { type: 4, timestamp: 1_000, data: { href: "https://shop.example/cart", width: 1280, height: 720 } },
    { type: 2, timestamp: 1_001, data: {} },
    { type: 5, timestamp: 1_002, data: { tag: "$pageview", payload: { href: "https://shop.example/cart" } } },
    { type: 6, timestamp: 1_100, data: { plugin: "rrweb/console@1", payload: { level: "log", payload: ["hi"] } } },
    { type: 5, timestamp: 2_000, data: { tag: "$url_changed", payload: { href: "https://shop.example/checkout" } } },
    { type: 4, timestamp: 2_001, data: { href: "https://shop.example/checkout" } },
    { type: 4, timestamp: 3_000, data: { href: "https://shop.example/cart" } },
  ];
  expect(replayTimeline(events, [])).toEqual([
    { kind: "navigation", atMs: 1_000, label: "https://shop.example/cart", detail: null },
    { kind: "navigation", atMs: 2_000, label: "https://shop.example/checkout", detail: null },
    { kind: "navigation", atMs: 3_000, label: "https://shop.example/cart", detail: null },
  ]);
});

test("watch replay opens 5 seconds before the error, never before the start", () => {
  const replay = { id: "r1", startedMs: Date.parse("2026-11-23T10:00:00Z") };
  expect(watchReplayPath("a1", replay, "2026-11-23T10:01:00Z")).toBe("/errors/replays/a1/r1?t=55000");
  expect(watchReplayPath("a1", replay, "2026-11-23T10:00:02Z")).toBe("/errors/replays/a1/r1?t=0");
  expect(watchReplayPath("a1", { id: "r1", startedMs: null }, "2026-11-23T10:00:02Z")).toBe("/errors/replays/a1/r1");
});

test("clock shows minutes and seconds, and hours past an hour", () => {
  expect(clock(65_400)).toBe("1:05");
  expect(clock(3_725_000)).toBe("1:02:05");
});

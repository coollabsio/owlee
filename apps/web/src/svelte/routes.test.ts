import { expect, test } from "bun:test";
import { match } from "./routes";

test("static pages take precedence over record ids", () => {
  expect(match("/errors/apps/")?.path).toBe("/errors/apps");
  expect(match("/errors/replays")?.path).toBe("/errors/replays");
  expect(match("/traces/services")?.path).toBe("/traces/services");
  expect(match("/errors/42/events/17")?.params).toEqual({ id: "42", eventId: "17" });
  expect(match("/errors/apps/1/extra")).toBeUndefined();
});

test("public status pages and private dashboard use different guards", () => {
  expect(match("/status")?.public).toBe(false);
  expect(match("/status/production")?.public).toBe(true);
  expect(match("/share/sites/demo")?.public).toBe(true);
  expect(match("/")?.public).toBe(false);
  expect(match("/onboarding")?.public).toBe(false);
});

test("service names decode once and identifiers cannot change API paths", () => {
  expect(match("/traces/services/http%2Fapi%20%25")?.params.service).toBe("http/api %");
  for (const id of ["%2F", "%5c", "%2e%2e", "%3F", "%23", "%xx"]) {
    expect(match("/monitors/" + id)).toBeUndefined();
  }
});

test("moving between events of one issue keeps the same page instance", () => {
  const issue = match("/errors/42")!;
  const event = match("/errors/42/events/17")!;
  expect(event.load).toBe(issue.load);
  expect(event.instance?.(event.params)).toBe(issue.instance?.(issue.params));
  const other = match("/errors/43/events/17")!;
  expect(other.instance?.(other.params)).not.toBe(issue.instance?.(issue.params));
});

test("paths match in any case and keep the case of their parameters", () => {
  expect(match("/Monitors")?.path).toBe("/monitors");
  expect(match("/Traces/Services/API")?.params).toEqual({ service: "API" });
});

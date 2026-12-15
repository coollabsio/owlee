import { expect, test } from "bun:test";
import { shouldShowSponsorReminder } from "./sponsor-reminder";

const at = (value: string) => new Date(value);

test("the reminder shows when it was never dismissed or the entry is broken", () => {
  expect(shouldShowSponsorReminder(null, at("2026-11-10T12:00:00"))).toBe(true);
  expect(shouldShowSponsorReminder("soon", at("2026-11-10T12:00:00"))).toBe(true);
});

test("a dismissal holds for the rest of its calendar month", () => {
  const dismissed = String(at("2026-11-01T00:30:00").getTime());
  expect(shouldShowSponsorReminder(dismissed, at("2026-11-30T23:00:00"))).toBe(false);
});

test("the reminder comes back in the next month, also a year later", () => {
  expect(shouldShowSponsorReminder(String(at("2026-11-30T23:00:00").getTime()), at("2026-12-01T08:00:00"))).toBe(true);
  expect(shouldShowSponsorReminder(String(at("2026-12-15T10:00:00").getTime()), at("2027-12-20T10:00:00"))).toBe(true);
});

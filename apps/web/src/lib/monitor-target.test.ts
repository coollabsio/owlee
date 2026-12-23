import { expect, test } from "bun:test";
import { ApiError } from "./api";
import { checkNumbers } from "./monitor-target";

test("text in a number field is an error of that field", () => {
  expect(() => checkNumbers({ timeout_ms: 30_000, expected_status: null })).not.toThrow();
  try {
    checkNumbers({ timeout_ms: 30_000, expected_status: Number("abc"), failure_threshold: Number("x") });
  } catch (error) {
    expect((error as ApiError).fields).toEqual({ expected_status: "Enter a number.", failure_threshold: "Enter a number." });
    return;
  }
  throw new Error("expected an error");
});

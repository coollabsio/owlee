import { expect, test } from "bun:test";
import { actionLabel } from "./activity";

test("known audit actions read as sentences", () => {
  expect(actionLabel("auth.login")).toBe("Signed in");
  expect(actionLabel("seed.created")).toBe("Demo data created");
  expect(actionLabel("api_token.revoked")).toBe("API token revoked");
});

test("an unknown action reads as words, without dots or underscores", () => {
  expect(actionLabel("widget.token_rotated")).toBe("Widget token rotated");
  expect(actionLabel("")).toBe("");
});

import { expect, test } from "bun:test";
import { parseSavedViews } from "./saved-views";

test("saved views read back from their stored JSON", () => {
  expect(parseSavedViews('[{"name":"Mine","query":"status=open"}]')).toEqual([{ name: "Mine", query: "status=open" }]);
});

test("a missing or corrupt entry reads as no saved views", () => {
  expect(parseSavedViews(null)).toEqual([]);
  expect(parseSavedViews("{not json")).toEqual([]);
  expect(parseSavedViews('{"name":"Mine"}')).toEqual([]);
  expect(parseSavedViews("null")).toEqual([]);
});

test("entries without a name and query are dropped", () => {
  expect(parseSavedViews('[null, 3, {"name":"A"}, {"name":"B","query":"q"}]')).toEqual([{ name: "B", query: "q" }]);
});

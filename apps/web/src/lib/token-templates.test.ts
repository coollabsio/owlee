import { beforeAll, expect, test } from "bun:test";

// api.ts reads the page URL and localStorage; these stand in for the browser.
const location = { origin: "https://owlee.test", pathname: "/settings/api", search: "" };
Object.assign(globalThis, { window: { location }, localStorage: { getItem: () => null, setItem: () => {} } });

let API_PRODUCTS: typeof import("./api").API_PRODUCTS;
let templateScopes: typeof import("./token-templates").templateScopes;
let describeScopes: typeof import("./token-templates").describeScopes;
let scopesLabel: typeof import("./token-templates").scopesLabel;
let toggleFeature: typeof import("./token-templates").toggleFeature;
beforeAll(async () => {
  ({ API_PRODUCTS } = await import("./api"));
  ({ describeScopes, scopesLabel, templateScopes, toggleFeature } = await import("./token-templates"));
});

const accesses = (template: "read" | "write" | "full") => new Set(templateScopes(template, API_PRODUCTS, ["all"]).map((scope) => scope.split(":")[1]));

test("each template stops at its highest access", () => {
  expect(accesses("read")).toEqual(new Set(["read"]));
  expect(accesses("write")).toEqual(new Set(["read", "write"]));
  expect(accesses("full")).toEqual(new Set(["read", "write", "delete", "admin"]));
});

test("no template grants instance admin", () => {
  for (const template of ["read", "write", "full", "sourcemaps"] as const) {
    expect(templateScopes(template, API_PRODUCTS, ["all"]).filter((scope) => scope.startsWith("admin:"))).toEqual([]);
  }
});

test("a template grants only the products of the chosen features", () => {
  expect(templateScopes("read", API_PRODUCTS, ["Errors", "Logs and traces"])).toEqual(["errors:read", "replays:read", "privacy:read", "telemetry:read", "sources:read"]);
});

test("removing the last feature does not widen the token to all features", () => {
  expect(toggleFeature(["all"], "Errors")).toEqual(["Errors"]);
  expect(toggleFeature(["Errors", "Analytics"], "Errors")).toEqual(["Analytics"]);
  expect(toggleFeature(["Analytics"], "Analytics")).toEqual(["Analytics"]);
  expect(toggleFeature(["Analytics"], "all")).toEqual(["all"]);
});

test("the summary names the products of each access and the risky grants", () => {
  expect(describeScopes(["errors:read", "sourcemaps:write"])).toEqual({
    lines: [{ label: "Can read", products: "Errors" }, { label: "Can change", products: "Source maps" }],
    warnings: [],
    readOnly: false,
  });
  const full = describeScopes(templateScopes("full", API_PRODUCTS, ["all"]));
  expect(full.lines.map((line) => line.products)).toEqual(["all products", "all products", "all products", "Errors, Agents, Insights, Sources"]);
  expect(full.warnings).toEqual(["Can delete projects, members, and this workspace.", "Can invite people and change their roles."]);
});

test("a stored token is named after its template, also without the scopes its limit left out", () => {
  expect(scopesLabel(templateScopes("full", API_PRODUCTS, ["all"]), false)).toBe("Full access");
  expect(scopesLabel(templateScopes("read", API_PRODUCTS, ["Errors", "Analytics"]), false)).toBe("Read only: Errors, Analytics");
  expect(scopesLabel(["sourcemaps:write"], false)).toBe("CI: source maps");
  const withoutDomains = templateScopes("read", API_PRODUCTS, ["Analytics"]).filter((scope) => scope !== "domains:read");
  expect(scopesLabel(withoutDomains, true)).toBe("Read only: Analytics");
  expect(scopesLabel(withoutDomains, false)).toBe("Custom: Insights, Feature flags");
  expect(scopesLabel(["flags:read"], false)).toBe("Custom: Feature flags");
  expect(scopesLabel(["admin:read"], false)).toBe("Custom: Instance admin");
});

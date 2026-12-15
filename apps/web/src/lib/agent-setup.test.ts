import { expect, test } from "bun:test";
import { type AgentCheckDraft, agentSnippet } from "./agent-setup";

const server = "https://status.example.com";
const postgres: AgentCheckDraft = { name: "Main DB", type: "postgres", target: "pg:5432", user: "status", database: "app", password: false };
const http: AgentCheckDraft = { name: "Web", type: "http", target: "http://web/", user: "ignored", database: "ignored", password: true };

test("docker quotes a name with spaces and a single quote for the shell", () => {
  const snippet = agentSnippet("docker", { server, token: "TKN", checks: [{ ...http, name: "Bob's site" }] });
  expect(snippet).toContain(`-e OWLEE_AGENT_CHECK_1_NAME='Bob'\\''s site' \\\n`);
});

test("a postgres check sets user, database and a password placeholder, an http check none of them", () => {
  const snippet = agentSnippet("compose", { server, token: "TKN", checks: [postgres, http] });
  expect(snippet).toContain('OWLEE_AGENT_CHECK_1_USER: "status"');
  expect(snippet).toContain('OWLEE_AGENT_CHECK_1_DATABASE: "app"');
  expect(snippet).toContain('OWLEE_AGENT_CHECK_1_PASSWORD: "<password>"');
  expect(snippet).not.toMatch(/OWLEE_AGENT_CHECK_2_(USER|DATABASE|PASSWORD)/);
});

test("the TOML config names the password variable and never holds a password", () => {
  const snippet = agentSnippet("systemd", { server, token: "TKN", checks: [postgres, http] });
  expect(snippet).toContain('password_env = "CHECK_1_PASSWORD"');
  expect(snippet).not.toMatch(/^password =/m);
  expect(snippet).toContain("\nCHECK_1_PASSWORD=<password>\n");
  expect(snippet).not.toContain("CHECK_2_PASSWORD");
});

test("a redis check without a user leaves the user out", () => {
  const snippet = agentSnippet("docker", { server, token: "TKN", checks: [{ name: "Cache", type: "redis", target: "redis:6379", user: " ", database: "", password: true }] });
  expect(snippet).not.toContain("_USER=");
  expect(snippet).toContain("OWLEE_AGENT_CHECK_1_PASSWORD='<password>'");
});

test("a redis check without a password has no password in any format", () => {
  const checks: AgentCheckDraft[] = [{ name: "Cache", type: "redis", target: "redis:6379", user: "", database: "", password: false }];
  for (const format of ["docker", "compose", "systemd"] as const) {
    expect(agentSnippet(format, { server, token: "TKN", checks })).not.toMatch(/PASSWORD|password_env/);
  }
});

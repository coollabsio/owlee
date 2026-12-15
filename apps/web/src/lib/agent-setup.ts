export type CheckType = "http" | "tcp" | "postgres" | "mysql" | "redis";

export const CHECK_TYPES: Record<CheckType, { label: string; target: string; user: "required" | "optional" | null; database: boolean; password: "required" | "optional" | null }> = {
  http: { label: "HTTP", target: "http://localhost:8080/health", user: null, database: false, password: null },
  tcp: { label: "TCP", target: "localhost:22", user: null, database: false, password: null },
  postgres: { label: "PostgreSQL", target: "localhost:5432", user: "required", database: true, password: "required" },
  mysql: { label: "MySQL", target: "localhost:3306", user: "required", database: true, password: "required" },
  redis: { label: "Redis", target: "localhost:6379", user: "optional", database: false, password: "optional" },
};

/**
 * A check as the dashboard drafts it. The password never enters the dashboard: snippets carry a `<password>` placeholder.
 * `password` says whether a type with an optional password, such as Redis, uses one.
 */
export type AgentCheckDraft = { name: string; type: CheckType; target: string; user: string; database: string; password: boolean };

export function usesPassword(check: AgentCheckDraft): boolean {
  const password = CHECK_TYPES[check.type].password;
  return password === "required" || (password === "optional" && check.password);
}

export type SetupFormat = "docker" | "compose" | "systemd";

const IMAGE = "ghcr.io/coollabsio/owlee:latest";
const PASSWORD = "<password>";

/** The keys of one check in order, with only the keys its type supports and the user filled in. */
function checkKeys(check: AgentCheckDraft): [string, string][] {
  const spec = CHECK_TYPES[check.type];
  const keys: [string, string][] = [["NAME", check.name], ["TYPE", check.type], ["TARGET", check.target]];
  if (spec.user && check.user.trim()) keys.push(["USER", check.user.trim()]);
  if (usesPassword(check)) keys.push(["PASSWORD", PASSWORD]);
  if (spec.database && check.database.trim()) keys.push(["DATABASE", check.database.trim()]);
  return keys;
}

function agentEnv(input: { server: string; token: string; checks: AgentCheckDraft[] }): [string, string][] {
  return [
    ["OWLEE_AGENT_SERVER", input.server],
    ["OWLEE_AGENT_TOKEN", input.token],
    ...input.checks.flatMap((check, index) => checkKeys(check).map(([key, value]): [string, string] => [`OWLEE_AGENT_CHECK_${index + 1}_${key}`, value])),
  ];
}

const shellQuote = (value: string) => `'${value.replaceAll("'", `'\\''`)}'`;

export function agentSnippet(format: SetupFormat, input: { server: string; token: string; checks: AgentCheckDraft[] }): string {
  if (format === "docker") {
    const lines = [
      "docker run -d --name owlee-agent --restart unless-stopped --no-healthcheck --network '<network>'",
      ...agentEnv(input).map(([key, value]) => `  -e ${key}=${shellQuote(value)}`),
      `  ${IMAGE} agent`,
    ];
    return lines.join(" \\\n");
  }
  if (format === "compose") {
    return [
      "  owlee-agent:",
      `    image: ${IMAGE}`,
      "    command: agent",
      "    restart: unless-stopped",
      "    healthcheck:",
      "      disable: true",
      "    environment:",
      ...agentEnv(input).map(([key, value]) => `      ${key}: ${JSON.stringify(value)}`),
    ].join("\n");
  }
  const toml = input.checks.flatMap((check, index) => [
    ...(index > 0 ? [""] : []),
    "[[check]]",
    ...checkKeys(check).map(([key, value]) =>
      key === "PASSWORD" ? `password_env = "CHECK_${index + 1}_PASSWORD"` : `${key.toLowerCase()} = ${JSON.stringify(value)}`,
    ),
  ]);
  const passwords = input.checks.flatMap((check, index) => (usesPassword(check) ? [`CHECK_${index + 1}_PASSWORD=${PASSWORD}`] : []));
  return [
    "base=https://github.com/coollabsio/owlee/releases/latest/download",
    'curl -fsSL -O "$base/owlee-$(uname -m)-linux" -O "$base/SHA256SUMS"',
    'sha256sum -c --ignore-missing SHA256SUMS && mv "owlee-$(uname -m)-linux" /usr/local/bin/owlee && chmod +x /usr/local/bin/owlee',
    "mkdir -p /etc/owlee",
    "cat > /etc/owlee/agent.toml <<'EOF'",
    ...toml,
    "EOF",
    "cat > /etc/owlee/agent.env <<'EOF'",
    `OWLEE_AGENT_SERVER=${input.server}`,
    `OWLEE_AGENT_TOKEN=${input.token}`,
    "OWLEE_AGENT_CONFIG=/etc/owlee/agent.toml",
    ...passwords,
    "EOF",
    "chmod 600 /etc/owlee/agent.env",
    "cat > /etc/systemd/system/owlee-agent.service <<'EOF'",
    "[Unit]",
    "Description=Owlee agent",
    "Wants=network-online.target",
    "After=network-online.target",
    "",
    "[Service]",
    "EnvironmentFile=/etc/owlee/agent.env",
    "ExecStart=/usr/local/bin/owlee agent",
    "Restart=always",
    "DynamicUser=yes",
    "",
    "[Install]",
    "WantedBy=multi-user.target",
    "EOF",
    "systemctl daemon-reload && systemctl enable --now owlee-agent",
  ].join("\n");
}

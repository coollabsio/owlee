import type { ErrorApp } from "@/lib/api";
import type { GuideCode } from "@/lib/platform-guides";
import type { PlatformGuide } from "@/lib/platform-guides";
import type { SourceMapTool } from "@/lib/platform-guides";
export function agentPrompt(app: ErrorApp, guide: PlatformGuide) {
  const block = ({ file, code }: GuideCode) =>
    `${file ? `${file}:\n` : ""}\`\`\`\n${code}\n\`\`\``;
  return [
    `Set up error tracking in this ${guide.label} project. Owlee is a Sentry-compatible server, so use the official Sentry SDK (${guide.sdk}) and point it at the DSN below.`,
    `DSN: ${app.dsn}`,
    `1. Install ${guide.sdk}:\n${block(guide.install)}`,
    `2. Configure it with the DSN. Follow the conventions of this codebase (for example, read the DSN from an environment variable or config file if the project does that):\n${guide.configure(app.dsn).map(block).join("\n\n")}`,
    `3. Tell me how to send a test error, so I can confirm that events arrive in Owlee:\n${block(guide.test ?? { file: "With curl", code: curlTest(app) })}`,
    `Do not change unrelated code. Official reference: ${guide.docs}`,
  ].join("\n\n");
}
export const UPLOAD_STEP = "upload-source-maps";
export const SOURCE_MAP_TOOLS: { value: SourceMapTool; label: string }[] = [
  { value: "vite", label: "Vite plugin" },
  { value: "cli", label: "sentry-cli" },
];
export function publicBase(app: ErrorApp) {
  const dsn = new URL(app.dsn);
  return `${dsn.protocol}//${dsn.host}${dsn.pathname.replace(/\/[^/]*$/, "")}`;
}
export function curlTest(app: ErrorApp) {
  const base = publicBase(app);
  return [
    `curl -X POST '${base}/api/${app.id}/store/' \\`,
    `  -H 'Content-Type: application/json' \\`,
    `  -H 'X-Sentry-Auth: Sentry sentry_key=${app.publicKey}, sentry_version=7' \\`,
    `  -d '{"message":"Owlee test error","level":"error"}'`,
  ].join("\n");
}
export function resetWhen(iso: string) {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "00:00 UTC";
  return `${date.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", timeZone: "UTC" })} UTC`;
}

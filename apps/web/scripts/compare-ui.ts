// Run only against the seeded Vite server. No credentials or page contents go in the report.
import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { routes, match } from "../src/svelte/routes";

const exec = promisify(execFile);
const origin = new URL(process.argv[2] ?? "http://127.0.0.1:43123");
const browser = process.env.AGENT_BROWSER ?? "agent-browser";
const renderers = ["react", "svelte"] as const;
type UI = (typeof renderers)[number];
const sessions = (ui: UI) => "owlee-compare-" + process.pid + "-" + ui;

async function run(ui: UI, ...args: string[]) {
  const { stdout } = await exec(browser, ["--session", sessions(ui), ...args], {
    timeout: 30000,
    maxBuffer: 8 * 1024 * 1024,
  }).catch(() => {
    throw new Error(ui + " " + args[0] + " failed");
  });
  return stdout.trim();
}

async function start(ui: UI) {
  await run(ui, "open", new URL("/login?ui=" + ui, origin).href);
  await run(
    ui,
    "wait",
    "--fn",
    `document.querySelector('script[src^="/src/entry.ts"]') &&
    sessionStorage.getItem('owlee:ui') === '${ui}' &&
    document.querySelector("input[type=password]")?.value.length > 0`,
  );
  await run(ui, "click", "button[type=submit]");
  await run(ui, "wait", "--fn", "location.pathname === '/' && !!document.querySelector('main h1')");
}

async function inspect(ui: UI, path: string) {
  await run(ui, "errors", "--clear");
  const url = new URL(path, origin);
  if (url.origin !== origin.origin) throw new Error("Unexpected route origin");
  await run(ui, "open", url.href);
  await run(ui, "wait", "550");
  await run(
    ui,
    "wait",
    "--fn",
    `document.querySelector('#root')?.innerText.trim().length > 0 &&
    !document.querySelector('[aria-busy="true"],.skeleton') &&
    !/Opening Owlee|Loading members/.test(document.body.innerText)`,
  );
  await run(ui, "wait", "350");
  const result = JSON.parse(
    await run(
      ui,
      "eval",
      `(()=>{
    const root=document.querySelector('main') ?? document.body;
    const clean = text => text.replace(/\\s+/g,' ').trim();
    // Separate logins label different rows as current.
    const allText=clean(root.innerText);
    const statusPath=location.pathname==="/pages" ? Array.from(root.querySelectorAll("tbody tr"))
      .find(row=>row.innerText.includes("Published"))?.cells[1]?.innerText.trim() : null;
    return {
      statusPath,
      path:location.pathname, title:document.title,
      headings:Array.from(root.querySelectorAll('h1,h2,h3'),e=>clean(e.innerText)),
      links:Array.from(root.querySelectorAll("a[href]")).filter(a=>a.origin===location.origin).map(a=>a.pathname),
      controls:Array.from(root.querySelectorAll("input,textarea,button,select"),e=>e.type),
      size:[root.scrollWidth,root.scrollHeight],
      text:location.pathname==="/profile/sessions" ? allText.split(" ").sort().join(" ") : allText
    };
  })()`,
    ),
  );
  if (!result.text || (await run(ui, "errors"))) throw new Error(ui + " produced an empty page or a browser error");
  return result;
}

const discovered = new Set<string>();
let failures = 0;
try {
  await Promise.all(renderers.map(start));
  // Simulate a browser filter on script URLs while keeping the dashboard route accessible.
  await run("svelte", "network", "route", "**/src/svelte/pages/analytics/*", "--abort");
  for (const { path } of [...routes, { path: "/missing-page" }]) {
    const found = [...discovered].find((link) => match(link)?.path === path);
    const target = found ?? path.replace(":kind", "sites").replace(/:[^/]+/g, "missing");
    try {
      const [a, b] = await Promise.all(renderers.map((ui) => inspect(ui, target)));
      for (const link of a.links) discovered.add(link);
      if (a.statusPath?.startsWith("/")) discovered.add("/status" + a.statusPath);
      const differences = Object.keys(a).filter((k) => JSON.stringify(a[k]) !== JSON.stringify(b[k]));
      if (a.path === "/login" && path !== "/login") differences.push("session expired");
      if (differences.length) failures++;
      console.log(path, !found && path.includes(":") ? "(missing record)" : "", differences.join(", ") || "match");
    } catch (error) {
      failures++;
      console.error(
        path,
        error instanceof Error && /^(react|svelte) /.test(error.message) ? error.message : "browser check failed",
      );
    }
  }
  if (failures) process.exitCode = 1;
} finally {
  await Promise.allSettled(
    renderers.map(async (ui) => {
      try {
        await run(
          ui,
          "eval",
          `location.origin===${JSON.stringify(origin.origin)} && fetch("/api/auth/logout",{method:"POST"}).then(r=>r.ok)`,
        );
      } finally {
        await run(ui, "close");
      }
    }),
  );
}

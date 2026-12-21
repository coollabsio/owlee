import { svelte } from "@sveltejs/vite-plugin-svelte";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { createHash } from "node:crypto";
import { fileURLToPath, URL } from "node:url";
import { defineConfig, type Plugin } from "vite";

// Sonner adds its CSS as a runtime <style> tag, which the CSP (`style-src 'self'`) blocks and reports as a console
// error. `src/app/NewVersionNotice.tsx` bundles the same CSS from `sonner/dist/styles.css`.
const sonnerNoRuntimeCss: Plugin = {
  name: "owlee-sonner-no-runtime-css",
  apply: "build",
  transform(code, id) {
    if (!/[\\/]sonner[\\/]dist[\\/]index\.m?js$/.test(id)) return;
    const injector = "function __insertCSS(code) {";
    if (!code.includes(injector)) throw new Error("sonner no longer defines __insertCSS: update owlee-sonner-no-runtime-css");
    return code.replace(injector, `${injector} return;`);
  },
};

// The revision is a hash of the bundle, not the git commit, so open tabs see a new version only when the app changed.
// `NewVersionNotice` reads it from the `owlee-revision` meta tag and compares it with `/owlee-build.json`.
const buildManifest: Plugin = {
  name: "owlee-build-manifest",
  apply: "build",
  generateBundle: {
    order: "post",
    handler(_options, bundle) {
      const index = bundle["index.html"];
      if (index?.type !== "asset") throw new Error("owlee-build-manifest: index.html is not in the bundle");
      const hash = createHash("sha256");
      for (const file of Object.values(bundle).sort((a, b) => a.fileName.localeCompare(b.fileName))) {
        hash.update(file.fileName).update(file.type === "chunk" ? file.code : file.source);
      }
      const revision = hash.digest("hex").slice(0, 16);
      const html = String(index.source);
      if (!html.includes("</head>")) throw new Error("owlee-build-manifest: index.html has no </head>");
      index.source = html.replace("</head>", `  <meta name="owlee-revision" content="${revision}" />\n  </head>`);
      this.emitFile({ type: "asset", fileName: "owlee-build.json", source: `${JSON.stringify({ revision })}\n` });
    },
  },
};

// Keep the normal entry and the replay player unchanged in release builds.
function uiEntry(entry: string): Plugin {
  return {
    name: "owlee-ui-entry",
    transformIndexHtml: {
      order: "pre",
      handler: (html) => html.replace("/src/main.tsx", entry),
    },
  };
}

export default defineConfig(({ mode, command }) => ({
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  plugins: [
    command === "serve" ? uiEntry("/src/entry.ts") : mode === "svelte" && uiEntry("/src/svelte/main.ts"),
    svelte(), react(), tailwindcss(), sonnerNoRuntimeCss, buildManifest,
  ],
  build: {
    rollupOptions: {
      // The replay player is its own page, so rrweb never loads in the main bundle.
      input: {
        main: fileURLToPath(new URL("./index.html", import.meta.url)),
        player: fileURLToPath(new URL("./replay-player.html", import.meta.url)),
      },
    },
  },
  server: {
    proxy: {
      "/api": process.env.VITE_API_PROXY ?? "http://127.0.0.1:43124",
      "/data.js": process.env.VITE_API_PROXY ?? "http://127.0.0.1:43124",
      // Short links answer only on the host of OWLEE_PUBLIC_ORIGIN, so this proxy keeps the browser's Host.
      "/go": { target: process.env.VITE_API_PROXY ?? "http://127.0.0.1:43124", changeOrigin: false },
      "/otlp": process.env.VITE_API_PROXY ?? "http://127.0.0.1:43124",
    },
  },

}));

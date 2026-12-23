import js from "@eslint/js";
import jsxA11y from "eslint-plugin-jsx-a11y";
import reactHooks from "eslint-plugin-react-hooks";
import { defineConfig, globalIgnores } from "eslint/config";
import globals from "globals";
import tseslint from "typescript-eslint";

export default defineConfig([
  globalIgnores(["dist", "dist-svelte", "dist-placeholder"]),
  {
    files: ["**/*.{ts,tsx}"],
    extends: [js.configs.recommended, tseslint.configs.recommended],
    languageOptions: { globals: globals.browser },
  },
  {
    files: ["src/**/*.{ts,tsx}"],
    ignores: ["src/svelte/**"],
    extends: [reactHooks.configs.flat.recommended, jsxA11y.flatConfigs.recommended],
    rules: {
      // Effects here reset or sync state from the URL, the route and loaded data on purpose; the app does not use React Compiler.
      "react-hooks/set-state-in-effect": "off",
      // Flags the deliberate latest-callback ref pattern, and reads of a hook's returned object (menu.open) as ref reads.
      "react-hooks/refs": "off",
      // autoFocus appears only in a dialog, menu or onboarding form the user just opened, where focus belongs in the first field.
      "jsx-a11y/no-autofocus": "off",
      // Switch renders a <button role="switch">, which a wrapping <label> labels.
      "jsx-a11y/label-has-associated-control": ["error", { controlComponents: ["Switch"] }],
    },
  },
]);

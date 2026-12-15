import js from "@eslint/js";
import globals from "globals";
import reactHooks from "eslint-plugin-react-hooks";
import reactRefresh from "eslint-plugin-react-refresh";
import security from "eslint-plugin-security";
import tseslint from "typescript-eslint";

export default tseslint.config(
  { ignores: ["dist", "node_modules", "playwright-report", "test-results", "coverage"] },
  {
    extends: [
      js.configs.recommended,
      ...tseslint.configs.strict,
      ...tseslint.configs.stylistic,
      security.configs.recommended,
    ],
    files: ["**/*.{ts,tsx}"],
    languageOptions: {
      ecmaVersion: 2022,
      globals: globals.browser,
    },
    plugins: {
      "react-hooks": reactHooks,
      "react-refresh": reactRefresh,
    },
    rules: {
      ...reactHooks.configs.recommended.rules,
      "react-refresh/only-export-components": ["warn", { allowConstantExport: true }],
    },
  },
  {
    // Entry modules call createRoot/render at import time and export nothing, so
    // fast refresh has no component exports to preserve for them.
    files: ["src/main.tsx", "prototypes/*/main.tsx"],
    rules: {
      "react-refresh/only-export-components": "off",
    },
  },
  {
    // Off codebase-wide: the rule flags most bracket reads on typed Records and closed unions
    // (status labels, route tables, option maps), where the key comes from the TypeScript type,
    // so it produces high false-positive volume. Server-supplied keys are not covered by this
    // exemption. Every table indexed by a server code, message or enum-like field must read
    // through ownValue in src/lib/ownKey.ts, which returns only own properties.
    files: ["**/*.{ts,tsx}"],
    rules: {
      "security/detect-object-injection": "off",
    },
  },
  {
    // Test code uses empty callbacks as deliberate no-op doubles, non-null assertions after
    // locating an element that must exist (a missing element fails the test either way), and
    // paths or patterns built from fixture literals. Production code keeps these rules.
    files: ["**/*.test.{ts,tsx}", "tests-unit/**", "tests-e2e/**", "playwright.config.ts"],
    rules: {
      "@typescript-eslint/no-empty-function": "off",
      "@typescript-eslint/no-non-null-assertion": "off",
      "security/detect-non-literal-fs-filename": "off",
      "security/detect-non-literal-regexp": "off",
    },
  },
  {
    files: ["*.config.{js,ts}", "eslint.config.js", "playwright.config.ts"],
    languageOptions: {
      globals: globals.node,
    },
  },
);

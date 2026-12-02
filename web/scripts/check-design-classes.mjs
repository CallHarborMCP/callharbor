#!/usr/bin/env node
// Guard: every ch-* class used in application source must be defined in the design
// system CSS. An undefined class renders unstyled, which is how the consent modal and
// the profile forms once shipped without their styles.
//
// Dynamic badge names are template literals (`ch-badge--${status}`), so the scan cannot
// read their values. They are checked against the explicit lists below instead. The
// lists mirror the TypeScript unions (calls/api.ts TechnicalStatus and TaskOutcome, plus
// the "pending" outcome); the Vitest test in tests-unit/designSystem.test.ts asserts they
// still match those unions, so a new status or outcome fails the suite until it is added here.
//
// Exits 0 when every class is defined, 1 and lists the gaps otherwise. Run it with
// `npm run check:design`; `npm run test:coverage` runs it first.

import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative, resolve } from "node:path";

// Paths resolve from the working directory, which is web/ for every npm script. Avoiding
// import.meta.url keeps the module loadable from the Vitest environment.
const srcRoot = resolve(process.cwd(), "src");
const stylesheetPath = join(srcRoot, "design", "design-system.css");

/** Every value the template-literal badge classes can take at runtime. */
export const DYNAMIC_VARIANTS = Object.freeze({
  // ch-badge--${status}: TechnicalStatus in src/calls/api.ts.
  "ch-badge--": ["queued", "initiating", "ringing", "active", "ending", "ended", "failed"],
  // ch-badge--outcome-${variant}: TaskOutcome plus "pending", from CallStatus.tsx OutcomeBadge.
  "ch-badge--outcome-": ["success", "partial", "failed", "unknown", "pending"],
});

/** The stylesheet with /* ... *\/ comments removed, so a class named only in a comment does not count as defined. */
export function stripComments(stylesheet) {
  return stylesheet.replace(/\/\*[\s\S]*?\*\//g, "");
}

/** Class names that appear as a selector token (`.ch-...`) in the stylesheet, comments excluded. */
export function definedClasses(stylesheet) {
  return new Set(Array.from(stripComments(stylesheet).matchAll(/\.(ch-[a-zA-Z0-9_-]+)/g), (match) => match[1]));
}

/**
 * ch-* tokens used in source text. A token ending in "-" is a template-literal prefix such as
 * `ch-badge--outcome-${status}`; it is replaced by its explicit variants, so each one is checked.
 */
export function usedClasses(files, variants = DYNAMIC_VARIANTS) {
  const used = new Map();
  const add = (name, location) => {
    const where = used.get(name) ?? [];
    if (!where.includes(location)) where.push(location);
    used.set(name, where);
  };
  for (const [location, text] of files) {
    for (const match of text.matchAll(/ch-[a-zA-Z0-9_-]+/g)) {
      const name = match[0];
      if (!name.endsWith("-")) {
        add(name, location);
        continue;
      }
      for (const variant of variants[name] ?? []) {
        add(`${name}${variant}`, location);
      }
    }
  }
  return used;
}

/** Used classes with no selector in the stylesheet, each with the files that use it, sorted. */
export function missingClasses(stylesheet, files, variants = DYNAMIC_VARIANTS) {
  const defined = definedClasses(stylesheet);
  return [...usedClasses(files, variants).entries()]
    .filter(([name]) => !defined.has(name))
    .map(([name, where]) => `${name} (${where.join(", ")})`)
    .sort();
}

/** Non-test .ts and .tsx files under a directory, recursively. */
export function sourceFiles(dir) {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) return sourceFiles(path);
    if (/\.test\.tsx?$/.test(name) || !/\.tsx?$/.test(name)) return [];
    return [path];
  });
}

function main() {
  const stylesheet = readFileSync(stylesheetPath, "utf8");
  const files = new Map(
    sourceFiles(srcRoot).map((file) => [relative(srcRoot, file), readFileSync(file, "utf8")]),
  );
  const missing = missingClasses(stylesheet, files);
  if (missing.length > 0) {
    process.stderr.write(
      `ch-* classes used in src/ but not defined in src/design/design-system.css:\n${missing.map((line) => `  ${line}`).join("\n")}\n`,
    );
    process.exit(1);
  }
  process.stdout.write(`design classes: every ch-* class used in src/ is defined (${files.size} files checked)\n`);
}

// Run as a script only. Importing the module (as the Vitest test does) must not scan the tree.
if (process.argv[1] !== undefined && resolve(process.argv[1]).endsWith("check-design-classes.mjs")) {
  main();
}

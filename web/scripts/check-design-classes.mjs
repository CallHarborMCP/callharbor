#!/usr/bin/env node
// Guard: every ch-* class used in application source must be defined in the design
// system CSS. An undefined class renders unstyled, which is how the consent modal and
// the profile forms once shipped without their styles.
//
// Exits 0 when every class is defined, 1 and lists the gaps otherwise. The Vitest guard
// in src/design/designSystem.test.ts runs this script, so the check is part of `npm run test`.

import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative, resolve } from "node:path";

// Paths resolve from the working directory, which is web/ for every npm script. Avoiding
// import.meta.url keeps the module loadable from the Vitest environment.
const srcRoot = resolve(process.cwd(), "src");
const stylesheetPath = join(srcRoot, "design", "design-system.css");

/** Class names that appear as a selector token (`.ch-...`) anywhere in the stylesheet. */
export function definedClasses(stylesheet) {
  return new Set(Array.from(stylesheet.matchAll(/\.(ch-[a-zA-Z0-9_-]+)/g), (match) => match[1]));
}

/**
 * ch-* tokens used in source text. A token ending in "-" is a template-literal prefix such as
 * `ch-badge--outcome-${status}`; its complete names are defined in the CSS, so the prefix is skipped.
 */
export function usedClasses(files) {
  const used = new Map();
  for (const [location, text] of files) {
    for (const match of text.matchAll(/ch-[a-zA-Z0-9_-]+/g)) {
      const name = match[0];
      if (name.endsWith("-")) continue;
      const where = used.get(name) ?? [];
      if (!where.includes(location)) where.push(location);
      used.set(name, where);
    }
  }
  return used;
}

/** Used classes with no selector in the stylesheet, each with the files that use it, sorted. */
export function missingClasses(stylesheet, files) {
  const defined = definedClasses(stylesheet);
  return [...usedClasses(files).entries()]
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

// Run as a script only. Importing the module (as the Vitest guard does) must not scan the tree.
if (process.argv[1] !== undefined && resolve(process.argv[1]).endsWith("check-design-classes.mjs")) {
  main();
}

import { describe, expect, it } from "vitest";
// The guard logic lives in scripts/check-design-classes.mjs. It is a plain Node script, run by
// `npm run check:design` and chained into `npm run test:coverage`, so a missing class fails the suite.
// The app TypeScript project has no Node types, so this test checks the matching rules and the
// variant lists only. The real stylesheet is read by the script itself, not here: Vitest serves
// CSS imports as empty, so a ?raw import of design-system.css would silently check nothing.
// @ts-expect-error -- plain ESM script with no type declarations; its exports are typed below.
import * as guard from "../scripts/check-design-classes.mjs";

interface Guard {
  missingClasses: (stylesheet: string, files: ReadonlyMap<string, string>) => string[];
  stripComments: (stylesheet: string) => string;
  definedClasses: (stylesheet: string) => Set<string>;
  DYNAMIC_VARIANTS: Readonly<Record<string, readonly string[]>>;
}

const { missingClasses, stripComments, definedClasses, DYNAMIC_VARIANTS } = guard as Guard;

describe("ch-* class guard", () => {
  it("reports a class used in source with no CSS selector, and accepts one that is defined", () => {
    const css = ".ch-form { display: grid; }\n.ch-modal h3 { margin: 0; }";
    const files = new Map([
      ["identity/A.tsx", '<div className="ch-form ch-missing-thing" />'],
      ["identity/B.tsx", '<div className="ch-modal" />'],
    ]);
    expect(missingClasses(css, files)).toEqual(["ch-missing-thing (identity/A.tsx)"]);
  });

  it("does not count a class named only inside a CSS comment as defined", () => {
    const css = "/* .ch-ghost is described here but never styled */\n.ch-real { color: red; }";
    expect(definedClasses(css).has("ch-ghost")).toBe(false);
    expect(definedClasses(css).has("ch-real")).toBe(true);
    const files = new Map([["identity/E.tsx", '<span className="ch-ghost" />']]);
    expect(missingClasses(css, files)).toEqual(["ch-ghost (identity/E.tsx)"]);
  });

  it("strips multi-line comments, including ones that contain selector-like text", () => {
    const css = "/*\n * .ch-old-name { }\n */\n.ch-new { margin: 0; }";
    expect(stripComments(css)).not.toContain("ch-old-name");
    expect(definedClasses(css)).toEqual(new Set(["ch-new"]));
  });

  it("expands each dynamic badge prefix into its explicit variants, and checks every one", () => {
    const files = new Map([["calls/CallStatus.tsx", "`ch-badge ch-badge--${status}` `ch-badge--outcome-${variant}`"]]);
    // Only the explicit variants are used: the prefix itself is never reported.
    const css = [
      ".ch-badge--queued{}",
      ".ch-badge--initiating{}",
      ".ch-badge--ringing{}",
      ".ch-badge--active{}",
      ".ch-badge--ending{}",
      ".ch-badge--ended{}",
      ".ch-badge--failed{}",
      ".ch-badge--outcome-success{}",
      ".ch-badge--outcome-partial{}",
      ".ch-badge--outcome-failed{}",
      ".ch-badge--outcome-unknown{}",
      ".ch-badge--outcome-pending{}",
      ".ch-badge{}",
    ].join("\n");
    expect(missingClasses(css, files)).toEqual([]);
    // Remove one variant: the guard reports it, so an undefined status or outcome cannot ship unnoticed.
    expect(missingClasses(css.replace(".ch-badge--ringing{}", ""), files)).toEqual([
      "ch-badge--ringing (calls/CallStatus.tsx)",
    ]);
  });

  it("lists every TechnicalStatus and every TaskOutcome, plus pending, as dynamic variants", () => {
    // Read from the TypeScript sources so a new union member makes this test fail until the list is updated.
    const apiSource = readTypeSource("../src/calls/api.ts");
    const statusUnion = unionMembers(apiSource, "TechnicalStatus");
    const outcomeUnion = unionMembers(apiSource, "TaskOutcome");
    expect([...DYNAMIC_VARIANTS["ch-badge--"]].sort()).toEqual([...statusUnion].sort());
    expect([...DYNAMIC_VARIANTS["ch-badge--outcome-"]].sort()).toEqual([...outcomeUnion, "pending"].sort());
  });

});

describe("admin screen classes", () => {
  // The classes the administration screens use. Each must be defined in the stylesheet, not just used.
  const ADMIN_CLASSES = ["ch-diagnostics", "ch-diagnostics-panels", "ch-content-access", "ch-subnav", "ch-badge--outcome-denied"];

  it("defines every administration class the screens use", () => {
    const css = stylesheetText();
    // Guard against an empty raw read, which would make every class look missing.
    expect(css.length).toBeGreaterThan(1000);
    const defined = guard.definedClasses(css) as Set<string>;
    for (const className of ADMIN_CLASSES) {
      expect(defined.has(className), `${className} is not defined in design-system.css`).toBe(true);
    }
  });
});

// Vitest serves CSS imports as empty, so the stylesheet is read from disk. The npm test scripts run
// from web/, which is the base for this relative path. The app TypeScript project has no Node types.
// @ts-expect-error -- node:fs has no declarations in the app project (see the guard import above)
import { readFileSync } from "node:fs";

function stylesheetText(): string {
  return readFileSync("src/design/design-system.css", "utf8") as string;
}

/** The text of a TypeScript source file, read through Vite's raw import map (see readTypeSource). */
const typeSources = import.meta.glob("../src/calls/api.ts", { query: "?raw", import: "default", eager: true }) as Record<
  string,
  string
>;

function readTypeSource(path: string): string {
  const text = typeSources[path];
  if (text === undefined) {
    throw new Error(`type source ${path} is not in the raw import map`);
  }
  return text;
}

/** The string members of `export type <name> = "a" | "b" ...;` in a TypeScript source. */
function unionMembers(source: string, name: string): string[] {
  const match = new RegExp(`export type ${name} =([^;]+);`).exec(source);
  if (match === null) {
    throw new Error(`no union named ${name}`);
  }
  return Array.from(match[1].matchAll(/"([^"]+)"/g), (member) => member[1]);
}

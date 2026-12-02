import { describe, expect, it } from "vitest";
// The guard logic lives in scripts/check-design-classes.mjs. It is a plain Node script, run by
// `npm run check:design` and chained into `npm run test:coverage`, so a missing class fails the suite.
// The app TypeScript project has no Node types, so this test checks the matching rules only.
// @ts-expect-error -- plain ESM script with no type declarations; its export is typed below.
import * as guard from "../scripts/check-design-classes.mjs";

const { missingClasses } = guard as {
  missingClasses: (stylesheet: string, files: ReadonlyMap<string, string>) => string[];
};

describe("ch-* class guard", () => {
  it("reports a class used in source with no CSS selector, and accepts one that is defined", () => {
    const css = ".ch-form { display: grid; }\n.ch-modal h3 { margin: 0; }";
    const files = new Map([
      ["identity/A.tsx", '<div className="ch-form ch-missing-thing" />'],
      ["identity/B.tsx", '<div className="ch-modal" />'],
    ]);
    expect(missingClasses(css, files)).toEqual(["ch-missing-thing (identity/A.tsx)"]);
  });

  it("skips template-literal prefixes that end in a dash", () => {
    const files = new Map([["identity/C.tsx", "`ch-badge--outcome-${status}`"]]);
    expect(missingClasses("", files)).toEqual([]);
  });

  it("counts a class as defined when any selector in the stylesheet names it", () => {
    const css = ".ch-profile-facts > div { display: grid; }";
    const files = new Map([["identity/D.tsx", '<dl className="ch-profile-facts" />']]);
    expect(missingClasses(css, files)).toEqual([]);
  });
});

// Pure helpers for the call guardrail forms. Numeric fields are kept as text while
// the administrator types, so an empty field can mean "inherit" and nothing is
// coerced silently. The server stays authoritative for every range.

import type { CallPolicyOverrides } from "./policies";

export type LimitField = "max_concurrent_calls" | "max_calls_per_hour" | "max_duration_seconds" | "max_cost_amount";

/** The form state for one set of overrides: text per field, prefix lists as one prefix per line. */
export interface PolicyFormState {
  readonly max_concurrent_calls: string;
  readonly max_calls_per_hour: string;
  readonly max_duration_seconds: string;
  readonly max_cost_amount: string;
  readonly allow_prefixes: string;
  readonly deny_prefixes: string;
}

/** Client-side ranges for the numeric fields. These mirror the OpenAPI bounds; the server still decides. */
export const LIMIT_RANGES: Readonly<Record<Exclude<LimitField, "max_cost_amount">, { readonly min: number; readonly max: number }>> = {
  max_concurrent_calls: { min: 1, max: 1000 },
  max_calls_per_hour: { min: 1, max: 10000 },
  max_duration_seconds: { min: 30, max: 7200 },
};

// Fixed literals with bounded quantifiers: no catastrophic backtracking is possible.
// eslint-disable-next-line security/detect-unsafe-regex -- bounded literal pattern, reviewed
const COST_PATTERN = /^[0-9]{1,12}(\.[0-9]{1,6})?$/;
const PREFIX_PATTERN = /^\+[1-9][0-9]{0,14}$/;

export interface FieldProblem { readonly field: LimitField | "allow_prefixes" | "deny_prefixes"; readonly message: string }

/** The state for overrides from the server. Null inherits, so it becomes an empty field. */
export function formFromOverrides(overrides: CallPolicyOverrides): PolicyFormState {
  return {
    max_concurrent_calls: numberText(overrides.max_concurrent_calls),
    max_calls_per_hour: numberText(overrides.max_calls_per_hour),
    max_duration_seconds: numberText(overrides.max_duration_seconds),
    max_cost_amount: overrides.max_cost_amount ?? "",
    allow_prefixes: (overrides.allow_prefixes ?? []).join("\n"),
    deny_prefixes: (overrides.deny_prefixes ?? []).join("\n"),
  };
}

function numberText(value: number | null | undefined): string {
  return value === null || value === undefined ? "" : String(value);
}

/** Splits the prefix textarea into a clean list: one prefix per line, blank lines dropped. */
export function parsePrefixes(text: string): string[] {
  return text
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line !== "");
}

/**
 * The overrides body for a save. Empty numeric fields become null (inherit). Prefix lists are
 * complete lists. Returns problems instead of a body when any value is invalid.
 */
export function overridesFromForm(state: PolicyFormState): { readonly body: CallPolicyOverrides } | { readonly problems: readonly FieldProblem[] } {
  const problems: FieldProblem[] = [];
  const body: {
    max_concurrent_calls: number | null;
    max_calls_per_hour: number | null;
    max_duration_seconds: number | null;
    max_cost_amount: string | null;
    allow_prefixes: string[];
    deny_prefixes: string[];
  } = {
    max_concurrent_calls: integerField("max_concurrent_calls", state.max_concurrent_calls, problems),
    max_calls_per_hour: integerField("max_calls_per_hour", state.max_calls_per_hour, problems),
    max_duration_seconds: integerField("max_duration_seconds", state.max_duration_seconds, problems),
    max_cost_amount: costField(state.max_cost_amount, problems),
    allow_prefixes: prefixList("allow_prefixes", state.allow_prefixes, problems),
    deny_prefixes: prefixList("deny_prefixes", state.deny_prefixes, problems),
  };
  return problems.length > 0 ? { problems } : { body };
}

function integerField(field: Exclude<LimitField, "max_cost_amount">, raw: string, problems: FieldProblem[]): number | null {
  const text = raw.trim();
  if (text === "") return null;
  const range = LIMIT_RANGES[field];
  const value = Number(text);
  if (!/^[0-9]+$/.test(text) || !Number.isInteger(value) || value < range.min || value > range.max) {
    problems.push({ field, message: `Enter a number from ${range.min} to ${range.max.toLocaleString("en")}.` });
    return null;
  }
  return value;
}

function costField(raw: string, problems: FieldProblem[]): string | null {
  const text = raw.trim();
  if (text === "") return null;
  if (!COST_PATTERN.test(text)) {
    problems.push({ field: "max_cost_amount", message: "Enter an amount with up to 6 decimal places, for example 2.50." });
    return null;
  }
  return text;
}

function prefixList(field: "allow_prefixes" | "deny_prefixes", raw: string, problems: FieldProblem[]): string[] {
  const prefixes = parsePrefixes(raw);
  const bad = prefixes.find((prefix) => !PREFIX_PATTERN.test(prefix));
  if (bad !== undefined) {
    problems.push({ field, message: `"${bad}" is not a valid prefix. Start with + and a country code, for example +1415.` });
  }
  return prefixes;
}

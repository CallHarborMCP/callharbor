// Filter state for the calls list, kept in the URL query string so reload and
// back/forward restore it. Pure functions; no DOM access.

import { CALL_QUERY_MAX_RUNES, type OutcomeFilter, type TechnicalStatus } from "./api";
import { OUTCOME_FILTERS, TECHNICAL_STATUSES } from "./format";

export interface CallsFilters {
  readonly q: string;
  readonly status: TechnicalStatus | "";
  readonly outcome: OutcomeFilter | "";
}

export const EMPTY_FILTERS: CallsFilters = { q: "", status: "", outcome: "" };

/** Reads filters from a query string. Unknown or invalid values are dropped, not passed on. */
export function filtersFromSearch(search: string): CallsFilters {
  const params = new URLSearchParams(search);
  const q = (params.get("q") ?? "").slice(0, 400);
  const rawStatus = params.get("status") ?? "";
  const rawOutcome = params.get("outcome") ?? "";
  const status = (TECHNICAL_STATUSES as readonly string[]).includes(rawStatus) ? (rawStatus as TechnicalStatus) : "";
  const outcome = (OUTCOME_FILTERS as readonly string[]).includes(rawOutcome) ? (rawOutcome as OutcomeFilter) : "";
  return { q: [...q].slice(0, CALL_QUERY_MAX_RUNES).join(""), status, outcome };
}

/** Builds the query string for the current filters. Empty values are omitted. */
export function searchFromFilters(filters: CallsFilters): string {
  const params = new URLSearchParams();
  const q = filters.q.trim();
  if (q !== "") params.set("q", q);
  if (filters.status !== "") params.set("status", filters.status);
  if (filters.outcome !== "") params.set("outcome", filters.outcome);
  return params.toString();
}

export function hasFilters(filters: CallsFilters): boolean {
  return searchFromFilters(filters) !== "";
}

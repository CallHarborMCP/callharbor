// Pure presentation helpers for call history. Nothing here reads the DOM or the
// clock, so every label and figure can be unit tested. English only.

import { ownValue } from "../lib/ownKey";
import type { CallCost, OutcomeFilter, TaskOutcome, TaskOutcomeCounts, TechnicalStatus } from "./api";

/** Technical statuses in lifecycle order, for filter controls. */
export const TECHNICAL_STATUSES: readonly TechnicalStatus[] = ["queued", "initiating", "ringing", "active", "ending", "ended", "failed"];

/** Task outcomes in reporting order, with pending last. */
export const OUTCOME_FILTERS: readonly OutcomeFilter[] = ["success", "partial", "failed", "unknown", "pending"];

const TERMINAL: ReadonlySet<TechnicalStatus> = new Set<TechnicalStatus>(["ended", "failed"]);

const TECHNICAL_LABELS: Record<TechnicalStatus, string> = {
  queued: "Queued",
  initiating: "Starting",
  ringing: "Ringing",
  active: "Active",
  ending: "Ending",
  ended: "Ended",
  failed: "Failed",
};

const OUTCOME_LABELS: Record<TaskOutcome, string> = {
  success: "Success",
  partial: "Partial success",
  failed: "Failed",
  unknown: "Unknown",
};

/** True once the call has stopped: ended or failed. */
export function isTerminal(status: TechnicalStatus): boolean {
  return TERMINAL.has(status);
}

/** The technical state of the call. It says nothing about whether the task succeeded. */
export function technicalStatusLabel(status: TechnicalStatus): string {
  return ownValue(TECHNICAL_LABELS, status) ?? "Unknown status";
}

/** The task result. A null outcome means no assessment has been recorded yet. */
export function taskOutcomeLabel(outcome: TaskOutcome | null): string {
  return outcome === null ? "Pending assessment" : (ownValue(OUTCOME_LABELS, outcome) ?? OUTCOME_LABELS.unknown);
}

/** Label for a filter option, where "pending" means no outcome recorded yet. */
export function outcomeFilterLabel(filter: OutcomeFilter): string {
  return filter === "pending" ? "Pending assessment" : (ownValue(OUTCOME_LABELS, filter) ?? OUTCOME_LABELS.unknown);
}

/**
 * Connected talk time as a short English label. Whole seconds only; zero parts
 * are dropped, so 161 is "2 min 41 s", 120 is "2 min", and 3720 is "1 h 2 min".
 *
 * A null duration means either "Not connected" (the call stopped without being
 * answered) or "In progress" (the call has not stopped yet). Negative or
 * non-finite input is treated as zero, since the server never sends it.
 */
export function durationLabel(seconds: number | null, status: TechnicalStatus): string {
  if (seconds === null) {
    return isTerminal(status) ? "Not connected" : "In progress";
  }
  const total = Number.isFinite(seconds) && seconds > 0 ? Math.floor(seconds) : 0;
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const rest = total % 60;
  if (hours > 0) {
    return minutes > 0 ? `${hours} h ${minutes} min` : `${hours} h`;
  }
  if (minutes > 0) {
    return rest > 0 ? `${minutes} min ${rest} s` : `${minutes} min`;
  }
  return `${rest} s`;
}

export interface FormattedTime {
  /** Human text in en-US, in the viewer's local time zone. */
  readonly text: string;
  /** The date part alone, for example "Nov 30, 2026". Tables show it on its own line. */
  readonly date: string;
  /** The time part alone, for example "10:03 AM". Tables show it on its own line. */
  readonly time: string;
  /** UTC ISO 8601 string for the datetime attribute of a time element. */
  readonly iso: string;
}

const timeFormatter = new Intl.DateTimeFormat("en-US", {
  year: "numeric",
  month: "short",
  day: "numeric",
  hour: "numeric",
  minute: "2-digit",
});
const dateFormatter = new Intl.DateTimeFormat("en-US", { year: "numeric", month: "short", day: "numeric" });
const clockFormatter = new Intl.DateTimeFormat("en-US", { hour: "numeric", minute: "2-digit" });

/**
 * Formats a server timestamp for display. Returns null when the value is
 * missing or not a valid date, so the caller can show a fallback instead.
 */
export function formatTimestamp(value: string | null | undefined): FormattedTime | null {
  if (!value) return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return null;
  return {
    text: timeFormatter.format(date),
    date: dateFormatter.format(date),
    time: clockFormatter.format(date),
    iso: date.toISOString(),
  };
}

/**
 * Label for a call's cost. Only a provider-reported amount is "Confirmed"; an
 * operator estimate is "Estimated"; anything else, including an estimate
 * with no amount, is "Unavailable". Amounts keep the server's decimal string.
 */
export function costLabel(cost: CallCost): string {
  if (cost.status === "unavailable" || cost.amount === null || cost.currency === null) {
    return "Unavailable";
  }
  if (cost.status === "known") {
    return `Confirmed ${cost.currency} ${cost.amount}`;
  }
  return `Estimated ${cost.currency} ${cost.amount}`;
}

/** True when a cost has an amount and currency to show. "Unavailable" is not shown in compact lists. */
export function costVisible(cost: CallCost): boolean {
  return costLabel(cost) !== "Unavailable";
}

export interface SuccessRate {
  /** Calls with a success outcome. */
  readonly successes: number;
  /** Assessed calls: success, partial, failed and unknown. Pending is excluded. */
  readonly assessed: number;
  /** successes / assessed as a fraction, or null when nothing is assessed yet. */
  readonly rate: number | null;
}

/**
 * Success rate over assessed calls only. Pending calls are not in the
 * denominator, so an unassessed call never counts as a failure or a success.
 */
export function successRate(counts: TaskOutcomeCounts): SuccessRate {
  const successes = nonNegative(counts.success);
  const assessed = successes + nonNegative(counts.partial) + nonNegative(counts.failed) + nonNegative(counts.unknown);
  return { successes, assessed, rate: assessed === 0 ? null : successes / assessed };
}

/** A rate as a whole percentage such as "67%", or "—" when there is no denominator. */
export function formatRate(rate: number | null): string {
  if (rate === null || !Number.isFinite(rate)) return "—";
  return `${Math.round(rate * 100)}%`;
}

function nonNegative(value: number): number {
  return Number.isFinite(value) && value > 0 ? value : 0;
}

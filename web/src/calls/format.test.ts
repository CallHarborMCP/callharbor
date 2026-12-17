import { describe, expect, it } from "vitest";
import {
  costLabel,
  costVisible,
  durationLabel,
  formatRate,
  formatTimestamp,
  isTerminal,
  outcomeFilterLabel,
  successRate,
  taskOutcomeLabel,
  technicalStatusLabel,
} from "./format";

describe("durationLabel", () => {
  it("formats minutes and seconds, dropping zero parts", () => {
    expect(durationLabel(161, "ended")).toBe("2 min 41 s");
    expect(durationLabel(120, "ended")).toBe("2 min");
    expect(durationLabel(45, "ended")).toBe("45 s");
    expect(durationLabel(60, "ended")).toBe("1 min");
  });

  it("formats hours, dropping zero minutes", () => {
    expect(durationLabel(3720, "ended")).toBe("1 h 2 min");
    expect(durationLabel(7200, "ended")).toBe("2 h");
  });

  it("shows zero seconds for a zero-length connection", () => {
    expect(durationLabel(0, "ended")).toBe("0 s");
  });

  it("returns Not connected for a null duration on a terminal call", () => {
    expect(durationLabel(null, "ended")).toBe("Not connected");
    expect(durationLabel(null, "failed")).toBe("Not connected");
  });

  it("returns In progress for a null duration on a live call", () => {
    for (const status of ["queued", "initiating", "ringing", "active", "ending"] as const) {
      expect(durationLabel(null, status)).toBe("In progress");
    }
  });

  it("treats a negative or non-finite duration as zero rather than showing it", () => {
    expect(durationLabel(-5, "ended")).toBe("0 s");
    expect(durationLabel(Number.NaN, "ended")).toBe("0 s");
    expect(durationLabel(Number.POSITIVE_INFINITY, "ended")).toBe("0 s");
  });

  it("floors fractional seconds", () => {
    expect(durationLabel(45.9, "ended")).toBe("45 s");
  });
});

describe("isTerminal", () => {
  it("is true only for ended and failed", () => {
    expect(isTerminal("ended")).toBe(true);
    expect(isTerminal("failed")).toBe(true);
    expect(isTerminal("active")).toBe(false);
    expect(isTerminal("queued")).toBe(false);
  });
});

describe("status and outcome labels", () => {
  it("labels technical statuses", () => {
    expect(technicalStatusLabel("initiating")).toBe("Starting");
    expect(technicalStatusLabel("ended")).toBe("Ended");
  });

  it("shows a null outcome as Pending assessment, never as failure", () => {
    expect(taskOutcomeLabel(null)).toBe("Pending assessment");
    expect(taskOutcomeLabel("success")).toBe("Success");
    expect(taskOutcomeLabel("partial")).toBe("Partial success");
    expect(outcomeFilterLabel("pending")).toBe("Pending assessment");
    expect(outcomeFilterLabel("unknown")).toBe("Unknown");
  });
});

describe("formatTimestamp", () => {
  it("returns text and a UTC ISO string for a valid timestamp", () => {
    const formatted = formatTimestamp("2026-11-30T10:03:00Z");

    expect(formatted).not.toBeNull();
    expect(formatted?.iso).toBe("2026-11-30T10:03:00.000Z");
    expect(formatted?.text).toMatch(/Nov 30, 2026/);
  });

  it("returns null for missing or invalid input", () => {
    expect(formatTimestamp(null)).toBeNull();
    expect(formatTimestamp(undefined)).toBeNull();
    expect(formatTimestamp("")).toBeNull();
    expect(formatTimestamp("not a date")).toBeNull();
  });
});

describe("costLabel", () => {
  it("labels a provider-reported amount as Confirmed", () => {
    expect(costLabel({ status: "known", amount: "0.0123", currency: "USD", source: "provider" })).toBe("Confirmed USD 0.0123");
  });

  it("labels an operator estimate as Estimated", () => {
    expect(costLabel({ status: "estimated", amount: "0.05", currency: "USD", source: "estimate" })).toBe("Estimated USD 0.05");
  });

  it("shows a cost in compact lists only when it has an amount and currency", () => {
    expect(costVisible({ status: "known", amount: "0.01", currency: "USD", source: "provider" })).toBe(true);
    expect(costVisible({ status: "estimated", amount: "0.05", currency: "USD", source: "estimate" })).toBe(true);
    expect(costVisible({ status: "unavailable", amount: null, currency: null, source: null })).toBe(false);
  });

  it("labels unavailable cost as Unavailable", () => {
    expect(costLabel({ status: "unavailable", amount: null, currency: null, source: null })).toBe("Unavailable");
  });

  it("never shows an estimate without an amount as a figure", () => {
    expect(costLabel({ status: "estimated", amount: null, currency: "USD", source: "estimate" })).toBe("Unavailable");
    expect(costLabel({ status: "known", amount: "0.01", currency: null, source: "provider" })).toBe("Unavailable");
  });
});

describe("successRate", () => {
  it("computes success over assessed calls and excludes pending", () => {
    const rate = successRate({ success: 8, partial: 3, failed: 5, unknown: 3, pending: 4 });

    expect(rate).toEqual({ successes: 8, assessed: 19, rate: 8 / 19 });
    expect(formatRate(rate.rate)).toBe("42%");
  });

  it("returns null and a dash when nothing is assessed, even with pending calls", () => {
    const rate = successRate({ success: 0, partial: 0, failed: 0, unknown: 0, pending: 7 });

    expect(rate).toEqual({ successes: 0, assessed: 0, rate: null });
    expect(formatRate(rate.rate)).toBe("—");
  });

  it("returns 0% when calls are assessed but none succeeded", () => {
    const rate = successRate({ success: 0, partial: 2, failed: 2, unknown: 0, pending: 0 });

    expect(rate.rate).toBe(0);
    expect(formatRate(rate.rate)).toBe("0%");
  });

  it("does not count partial success as success", () => {
    expect(successRate({ success: 0, partial: 5, failed: 0, unknown: 0, pending: 0 }).rate).toBe(0);
  });

  it("rounds a rate to a whole percentage", () => {
    expect(formatRate(2 / 3)).toBe("67%");
    expect(formatRate(1)).toBe("100%");
  });

  it("treats negative or non-finite counts as zero", () => {
    const rate = successRate({ success: -1, partial: Number.NaN, failed: 1, unknown: 0, pending: 0 });

    expect(rate).toEqual({ successes: 0, assessed: 1, rate: 0 });
  });

  it("formats a missing rate as a dash", () => {
    expect(formatRate(Number.NaN)).toBe("—");
  });
});

describe("status and outcome labels with server-supplied values", () => {
  // The server sends these as strings. An inherited key must not be rendered as a label.
  it.each(["constructor", "__proto__"])("gives a readable label, not a function or object, for the inherited status %s", (value) => {
    expect(technicalStatusLabel(value as Parameters<typeof technicalStatusLabel>[0])).toBe("Unknown status");
  });

  it.each(["constructor", "__proto__"])("gives a readable label, not a function or object, for the inherited outcome %s", (value) => {
    expect(taskOutcomeLabel(value as Parameters<typeof taskOutcomeLabel>[0])).toBe("Unknown");
  });
});

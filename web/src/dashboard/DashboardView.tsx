import { useEffect, useState } from "react";
import { CallsApiError, getCallStats, listCalls, type Call, type CallStats, type CostTotal } from "../calls/api";
import { OutcomeBadge, TechnicalStatusBadge } from "../calls/CallStatus";
import {
  durationLabel,
  formatRate,
  formatTimestamp,
  OUTCOME_FILTERS,
  outcomeFilterLabel,
  successRate,
  TECHNICAL_STATUSES,
  technicalStatusLabel,
} from "../calls/format";
import { AppLink } from "../shell/AppLink";
import { ownValue } from "../lib/ownKey";
import { callDetailPath, callsPath } from "../shell/routes";

type Window = "7" | "30" | "all";

const WINDOWS: readonly { readonly value: Window; readonly label: string }[] = [
  { value: "7", label: "Last 7 days" },
  { value: "30", label: "Last 30 days" },
  { value: "all", label: "All time" },
];

const messages: Record<string, string> = {
  network: "The server could not be reached. Check your connection and try again.",
  unauthenticated: "Your session has ended. Sign in again.",
  invalid_input: "The selected window is not valid.",
};

function describeError(error: unknown): string {
  const code = error instanceof CallsApiError ? error.code : "internal";
  return ownValue(messages, code) ?? "Something went wrong. Try again.";
}

type StatsState =
  | { readonly kind: "loading" }
  | { readonly kind: "error"; readonly message: string }
  | { readonly kind: "ready"; readonly stats: CallStats };

type RecentState =
  | { readonly kind: "loading" }
  | { readonly kind: "error"; readonly message: string }
  | { readonly kind: "ready"; readonly calls: readonly Call[] };

export function DashboardView() {
  const [windowChoice, setWindowChoice] = useState<Window>("7");
  const [stats, setStats] = useState<StatsState>({ kind: "loading" });
  const [recent, setRecent] = useState<RecentState>({ kind: "loading" });

  // The window change and retry both bump requestKey. Loading is shown by
  // resetting state in the handler, not inside the effect body.
  const [requestKey, setRequestKey] = useState(0);
  function selectWindow(next: Window) {
    if (next === windowChoice) return;
    setWindowChoice(next);
    setStats({ kind: "loading" });
    setRequestKey((key) => key + 1);
  }
  function retry() {
    setStats({ kind: "loading" });
    setRecent({ kind: "loading" });
    setRequestKey((key) => key + 1);
  }

  useEffect(() => {
    const controller = new AbortController();
    getCallStats(windowChoice === "all" ? undefined : Number(windowChoice), controller.signal)
      .then((loaded) => setStats({ kind: "ready", stats: loaded }))
      .catch((caught: unknown) => {
        if (!controller.signal.aborted) setStats({ kind: "error", message: describeError(caught) });
      });
    return () => controller.abort();
  }, [windowChoice, requestKey]);

  useEffect(() => {
    const controller = new AbortController();
    listCalls({ limit: 5 }, controller.signal)
      .then((page) => setRecent({ kind: "ready", calls: page.calls }))
      .catch((caught: unknown) => {
        if (!controller.signal.aborted) setRecent({ kind: "error", message: describeError(caught) });
      });
    return () => controller.abort();
  }, [requestKey]);

  return (
    <div className="ch-dashboard">
      <div className="ch-toolbar">
        <div className="ch-segmented" role="group" aria-label="Time window">
          {WINDOWS.map((option) => (
            <button
              key={option.value}
              type="button"
              aria-pressed={windowChoice === option.value}
              onClick={() => selectWindow(option.value)}
            >
              {option.label}
            </button>
          ))}
        </div>
      </div>

      {stats.kind === "loading" ? (
        <p aria-busy="true" className="ch-muted" role="status">Loading statistics…</p>
      ) : null}
      {stats.kind === "error" ? (
        <ErrorNotice message={stats.message} onRetry={retry} />
      ) : null}
      {stats.kind === "ready" ? <StatsPanels stats={stats.stats} /> : null}

      <section aria-labelledby="recent-heading" className="ch-panel">
        <div className="ch-section-head">
          <h2 id="recent-heading">Recent calls</h2>
          <AppLink href={callsPath()}>View all calls</AppLink>
        </div>
        {recent.kind === "loading" ? <p className="ch-muted" role="status">Loading recent calls…</p> : null}
        {recent.kind === "error" ? (
          <ErrorNotice message={recent.message} onRetry={retry} />
        ) : null}
        {recent.kind === "ready" && recent.calls.length === 0 ? (
          <p className="ch-muted">No calls yet. Calls placed through MCP or the API appear here.</p>
        ) : null}
        {recent.kind === "ready" && recent.calls.length > 0 ? (
          <ul className="ch-recent-list">
            {recent.calls.map((call) => (
              <RecentItem key={call.call_id} call={call} />
            ))}
          </ul>
        ) : null}
      </section>
    </div>
  );
}

function ErrorNotice({ message, onRetry }: { readonly message: string; readonly onRetry: () => void }) {
  return (
    <div className="ch-error" role="alert">
      <p>{message}</p>
      <button type="button" onClick={onRetry}>Retry</button>
    </div>
  );
}

function StatsPanels({ stats }: { readonly stats: CallStats }) {
  const rate = successRate(stats.task_outcome);
  const assessedText = rate.assessed === 0 ? "No assessed calls yet" : `${rate.successes} of ${rate.assessed} assessed calls`;

  return (
    <>
      <div className="ch-stat-grid">
        <div className="ch-stat">
          <span className="ch-stat-label">Total calls</span>
          <span className="ch-stat-value">{stats.total_calls}</span>
        </div>
        <div className="ch-stat">
          <span className="ch-stat-label">Connected calls</span>
          <span className="ch-stat-value">{stats.connected_calls}</span>
          <span className="ch-stat-note">Reached the recipient — not the same as task success</span>
        </div>
        <div className="ch-stat">
          <span className="ch-stat-label">Success rate</span>
          <span className="ch-stat-value">{formatRate(rate.rate)}</span>
          <span className="ch-stat-note">{assessedText}</span>
        </div>
      </div>

      <section aria-labelledby="outcomes-heading" className="ch-panel">
        <h2 id="outcomes-heading">Task outcomes</h2>
        <dl className="ch-counts">
          {OUTCOME_FILTERS.map((outcome) => (
            <div key={outcome}>
              <dt>{outcomeFilterLabel(outcome)}</dt>
              <dd>{stats.task_outcome[outcome]}</dd>
            </div>
          ))}
        </dl>
      </section>

      <section aria-labelledby="technical-heading" className="ch-panel">
        <h2 id="technical-heading">Technical status</h2>
        <dl className="ch-counts">
          {TECHNICAL_STATUSES.map((status) => (
            <div key={status}>
              <dt>{technicalStatusLabel(status)}</dt>
              <dd>{stats.technical_status[status]}</dd>
            </div>
          ))}
        </dl>
      </section>

      <section aria-labelledby="cost-heading" className="ch-panel">
        <h2 id="cost-heading">Cost</h2>
        <CostGroup title="Confirmed (provider-reported)" totals={stats.cost.confirmed} empty="No confirmed costs in this period." />
        <CostGroup title="Estimated" totals={stats.cost.estimated} empty="No estimated costs in this period." />
        <p className="ch-muted">
          {stats.cost.unavailable_calls === 1
            ? "1 call without cost data"
            : `${stats.cost.unavailable_calls} calls without cost data`}
        </p>
      </section>
    </>
  );
}

function CostGroup({
  title,
  totals,
  empty,
}: {
  readonly title: string;
  readonly totals: readonly CostTotal[];
  readonly empty: string;
}) {
  return (
    <div className="ch-cost-group">
      <h3>{title}</h3>
      {totals.length === 0 ? (
        <p className="ch-muted">{empty}</p>
      ) : (
        <ul className="ch-cost-list">
          {totals.map((total) => (
            <li key={total.currency}>
              <span>{total.currency}</span>
              <span>{total.amount}</span>
              <span className="ch-muted">{total.calls === 1 ? "1 call" : `${total.calls} calls`}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function RecentItem({ call }: { readonly call: Call }) {
  const started = formatTimestamp(call.created_at);
  return (
    <li className="ch-recent-item">
      <AppLink href={callDetailPath(call.call_id)} className="ch-recent-link">
        <span className="ch-recent-name">{call.recipient ?? "No recipient recorded"}</span>
        <span className="ch-muted">
          {started ? <time dateTime={started.iso}>{started.text}</time> : "Time unknown"} ·{" "}
          {durationLabel(call.duration_seconds, call.technical_status)}
        </span>
      </AppLink>
      <span className="ch-badges">
        <TechnicalStatusBadge status={call.technical_status} />
        <OutcomeBadge outcome={call.task_outcome} />
      </span>
    </li>
  );
}

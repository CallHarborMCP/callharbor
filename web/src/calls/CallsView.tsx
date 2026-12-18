import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { CALL_QUERY_MAX_RUNES, CallsApiError, listCalls, type Call, type OutcomeFilter, type TechnicalStatus } from "./api";
import { OutcomeBadge, TechnicalStatusBadge } from "./CallStatus";
import {
  costLabel,
  costVisible,
  durationLabel,
  formatTimestamp,
  OUTCOME_FILTERS,
  outcomeFilterLabel,
  TECHNICAL_STATUSES,
  technicalStatusLabel,
} from "./format";
import { EMPTY_FILTERS, filtersFromSearch, hasFilters, searchFromFilters, type CallsFilters } from "./callsQuery";
import { AppLink } from "../shell/AppLink";
import { replaceLocation } from "../shell/navigation";
import { PHONE_QUERY, useMediaQuery } from "../shell/useMediaQuery";
import { ownValue } from "../lib/ownKey";
import { callDetailPath, callsPath } from "../shell/routes";

const PAGE_SIZE = 20;

type ListState =
  | { readonly kind: "loading" }
  | { readonly kind: "error"; readonly code: string; readonly message: string }
  | {
      readonly kind: "ready";
      readonly calls: readonly Call[];
      readonly nextCursor: string;
      readonly loadingMore: boolean;
      readonly announcement: string;
    };

const errorMessages: Record<string, string> = {
  network: "The server could not be reached. Check your connection and try again.",
  unauthenticated: "Your session has ended. Sign in again.",
  invalid_input: "These filters could not be used. Clear the filters and try again.",
  internal: "Something went wrong. Try again.",
  not_found: "Something went wrong. Try again.",
};

function describeError(error: unknown): { code: string; message: string } {
  const code = error instanceof CallsApiError ? error.code : "internal";
  return { code, message: ownValue(errorMessages, code) ?? errorMessages.internal };
}

/** Identifies one filter set, so a response can be matched to the filters it was made for. */
function filterKey(filters: CallsFilters): string {
  return JSON.stringify([filters.q, filters.status, filters.outcome]);
}

export interface CallsViewProps {
  /** The filter query string from the URL, read by the parent route. */
  readonly search: string;
}

export function CallsView({ search }: CallsViewProps) {
  const initial = filtersFromSearch(search);
  // Draft inputs and the applied filters are separate, so typing does not
  // reload the list until the user submits.
  const [draft, setDraft] = useState<CallsFilters>(initial);
  const [applied, setApplied] = useState<CallsFilters>(initial);
  const [state, setState] = useState<ListState>({ kind: "loading" });
  const [retryKey, setRetryKey] = useState(0);
  const searchId = useId();
  const hintId = useId();
  const statusId = useId();
  const outcomeId = useId();

  // A Load more in flight belongs to the filters it started with. Changing the
  // filters, retrying, or unmounting aborts it, and its result is dropped if the
  // filters changed before it resolved.
  const loadMoreRef = useRef<AbortController | null>(null);
  const appliedKeyRef = useRef(filterKey(applied));

  function abortLoadMore() {
    loadMoreRef.current?.abort();
    loadMoreRef.current = null;
  }

  // The applied key is written in an effect, never during render. A response
  // is checked against it only after its await, so the effect has always run.
  useEffect(() => {
    appliedKeyRef.current = filterKey(applied);
  }, [applied]);

  useEffect(() => abortLoadMore, []);

  // Load the first page whenever the applied filters or a retry changes.
  // Applying filters and retry both set the loading state in their handlers,
  // so this effect only reads the result.
  useEffect(() => {
    const controller = new AbortController();
    listCalls(
      {
        limit: PAGE_SIZE,
        q: applied.q,
        status: applied.status === "" ? undefined : applied.status,
        outcome: applied.outcome === "" ? undefined : applied.outcome,
      },
      controller.signal,
    )
      .then((page) => {
        setState({
          kind: "ready",
          calls: page.calls,
          nextCursor: page.next_cursor,
          loadingMore: false,
          announcement: `Showing ${page.calls.length} ${page.calls.length === 1 ? "call" : "calls"}`,
        });
      })
      .catch((caught: unknown) => {
        if (controller.signal.aborted) return;
        const described = describeError(caught);
        setState({ kind: "error", ...described });
      });
    return () => {
      controller.abort();
      abortLoadMore();
    };
  }, [applied, retryKey]);

  function applyFilters(next: CallsFilters) {
    abortLoadMore();
    setState({ kind: "loading" });
    setApplied(next);
    replaceLocation(callsPath(searchFromFilters(next)));
  }

  function retry() {
    abortLoadMore();
    setState({ kind: "loading" });
    setRetryKey((key) => key + 1);
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    applyFilters({ ...draft, q: draft.q.trim() });
  }

  function clearFilters() {
    setDraft(EMPTY_FILTERS);
    applyFilters(EMPTY_FILTERS);
  }

  async function loadMore() {
    if (state.kind !== "ready" || state.loadingMore || state.nextCursor === "") return;
    const cursor = state.nextCursor;
    const key = filterKey(applied);
    abortLoadMore();
    const controller = new AbortController();
    loadMoreRef.current = controller;
    setState((current) => (current.kind === "ready" ? { ...current, loadingMore: true } : current));
    try {
      const page = await listCalls(
        {
          cursor,
          limit: PAGE_SIZE,
          q: applied.q,
          status: applied.status === "" ? undefined : applied.status,
          outcome: applied.outcome === "" ? undefined : applied.outcome,
        },
        controller.signal,
      );
      // A response for filters that are no longer applied must not touch the list.
      if (controller.signal.aborted || appliedKeyRef.current !== key) return;
      loadMoreRef.current = null;
      setState((current) => {
        if (current.kind !== "ready") return current;
        const added = page.calls.length;
        return {
          kind: "ready",
          calls: [...current.calls, ...page.calls],
          nextCursor: page.next_cursor,
          loadingMore: false,
          announcement: `${added} more ${added === 1 ? "call" : "calls"} loaded`,
        };
      });
    } catch (caught: unknown) {
      if (controller.signal.aborted || appliedKeyRef.current !== key) return;
      loadMoreRef.current = null;
      const described = describeError(caught);
      setState((current) =>
        current.kind === "ready" ? { ...current, loadingMore: false, announcement: described.message } : current,
      );
    }
  }

  const filtered = hasFilters(applied);
  const phone = useMediaQuery(PHONE_QUERY);
  const ready = state.kind === "ready" ? state : null;
  const rows = ready?.calls ?? [];

  return (
    <div className="ch-calls">
      <form className="ch-filters" role="search" onSubmit={handleSubmit}>
        <div className="ch-field ch-field--search">
          <label htmlFor={searchId}>Search by recipient or number</label>
          <div className="ch-search-row">
            <input
              id={searchId}
              type="search"
              maxLength={CALL_QUERY_MAX_RUNES}
              value={draft.q}
              onChange={(event) => setDraft({ ...draft, q: event.target.value })}
              aria-describedby={hintId}
              autoComplete="off"
            />
            <button type="submit">Search</button>
          </div>
          <p id={hintId} className="ch-field-hint">Up to {CALL_QUERY_MAX_RUNES} characters. Spaces and dashes in numbers are ignored.</p>
        </div>
        <div className="ch-field">
          <label htmlFor={statusId}>Status</label>
          <select
            id={statusId}
            value={draft.status}
            onChange={(event) => {
              const next = { ...draft, status: event.target.value as TechnicalStatus | "" };
              setDraft(next);
              applyFilters({ ...next, q: next.q.trim() });
            }}
          >
            <option value="">All statuses</option>
            {TECHNICAL_STATUSES.map((status) => (
              <option key={status} value={status}>{technicalStatusLabel(status)}</option>
            ))}
          </select>
        </div>
        <div className="ch-field">
          <label htmlFor={outcomeId}>Outcome</label>
          <select
            id={outcomeId}
            value={draft.outcome}
            onChange={(event) => {
              const next = { ...draft, outcome: event.target.value as OutcomeFilter | "" };
              setDraft(next);
              applyFilters({ ...next, q: next.q.trim() });
            }}
          >
            <option value="">All outcomes</option>
            {OUTCOME_FILTERS.map((outcome) => (
              <option key={outcome} value={outcome}>{outcomeFilterLabel(outcome)}</option>
            ))}
          </select>
        </div>
        {filtered ? (
          <button type="button" className="ch-link-button" onClick={clearFilters}>Clear filters</button>
        ) : null}
      </form>

      <p role="status" aria-live="polite" className="sr-only">
        {ready?.announcement ?? ""}
      </p>

      {state.kind === "loading" ? (
        <p className="ch-muted" aria-busy="true" role="status">Loading calls…</p>
      ) : null}

      {state.kind === "error" ? (
        <div className="ch-error" role="alert">
          <p>{state.message}</p>
          <button type="button" onClick={retry}>Retry</button>
        </div>
      ) : null}

      {ready && rows.length === 0 ? (
        filtered ? (
          <div className="ch-empty">
            <p>No calls match these filters.</p>
            <div>
              <button type="button" className="ch-link-button" onClick={clearFilters}>Show all calls</button>
            </div>
          </div>
        ) : (
          <div className="ch-empty">
            <p>No calls yet.</p>
            <p className="ch-muted">Calls placed through MCP or the API appear here.</p>
          </div>
        )
      ) : null}

      {ready && rows.length > 0 ? (
        <>
          {phone ? <CallsCards calls={rows} /> : <CallsTable calls={rows} />}
          {ready.nextCursor !== "" ? (
            <div className="ch-load-more">
              <button type="button" onClick={() => void loadMore()} disabled={ready.loadingMore} aria-busy={ready.loadingMore}>
                {ready.loadingMore ? "Loading more calls…" : "Load more"}
              </button>
            </div>
          ) : null}
        </>
      ) : null}
    </div>
  );
}

function CallsTable({ calls }: { readonly calls: readonly Call[] }) {
  return (
    <div className="ch-table-wrap" role="region" aria-label="Your calls. Scroll sideways to see more." tabIndex={0}>
      <table>
        <caption className="sr-only">Your calls, newest first</caption>
        <thead>
          <tr>
            <th scope="col">Recipient</th>
            <th scope="col">Started</th>
            <th scope="col">Duration</th>
            <th scope="col">Status</th>
            <th scope="col">Outcome</th>
            <th scope="col">Cost</th>
          </tr>
        </thead>
        <tbody>
          {calls.map((call) => {
            const started = formatTimestamp(call.created_at);
            return (
              <tr key={call.call_id}>
                <td className="ch-recipient-cell">
                  <AppLink href={callDetailPath(call.call_id)} className="ch-row-link">
                    {call.recipient ?? "No recipient recorded"}
                  </AppLink>
                  <span className="ch-row-number ch-nums">{call.to_number}</span>
                </td>
                <td className="ch-started-cell">
                  {started ? (
                    <time dateTime={started.iso} title={started.text}>
                      <span className="ch-started-date">{started.date}</span>{" "}
                      <span className="ch-started-time">{started.time}</span>
                    </time>
                  ) : (
                    "Time unknown"
                  )}
                </td>
                <td className="ch-duration-cell">{durationLabel(call.duration_seconds, call.technical_status)}</td>
                <td><TechnicalStatusBadge status={call.technical_status} /></td>
                <td><OutcomeBadge outcome={call.task_outcome} /></td>
                <td className="ch-cost-cell">{costLabel(call.details.cost)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function CallsCards({ calls }: { readonly calls: readonly Call[] }) {
  return (
    <ul className="ch-cards">
      {calls.map((call) => {
        const started = formatTimestamp(call.created_at);
        return (
          <li key={call.call_id} className="ch-card">
            <AppLink href={callDetailPath(call.call_id)} className="ch-card-link">
              <span className="ch-card-head">
                <span className="ch-card-title">{call.recipient ?? "No recipient recorded"}</span>
                <span className="ch-card-number ch-nums">{call.to_number}</span>
              </span>
              <span className="ch-card-meta ch-muted">
                {started ? <time dateTime={started.iso}>{started.text}</time> : "Time unknown"} · {durationLabel(call.duration_seconds, call.technical_status)}
              </span>
              <span className="ch-card-foot">
                <span className="ch-badges">
                  <TechnicalStatusBadge status={call.technical_status} />
                  <OutcomeBadge outcome={call.task_outcome} />
                </span>
                {costVisible(call.details.cost) ? <span className="ch-card-cost ch-nums">{costLabel(call.details.cost)}</span> : null}
              </span>
            </AppLink>
          </li>
        );
      })}
    </ul>
  );
}

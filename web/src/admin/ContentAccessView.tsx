// Administrator content access. The reason is held in React state only: never in the URL,
// history or storage (D3). Nothing loads until the reason is submitted. Every read sends the
// reason, and the server records it in the audit log.
//
// The address chooses the first screen only: /admin/content opens the user step, and
// /admin/content/calls/{id} opens the reason step for that call. Moving between the list and
// a call is in-app navigation, so the access in memory is kept. A reload has no access in
// memory, so the reason is asked again first.

import { useEffect, useId, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { listUserCalls, type Call, type CallsPage } from "./content";
import { adminErrorMessage, reasonProblem, REASON_MAX_CHARS, REASON_MIN_CHARS } from "./adminClient";
import { listUsers, type ManagedUser } from "../identity/users";
import { OutcomeBadge, TechnicalStatusBadge } from "../calls/CallStatus";
import {
  costLabel,
  durationLabel,
  formatTimestamp,
  OUTCOME_FILTERS,
  outcomeFilterLabel,
  TECHNICAL_STATUSES,
  technicalStatusLabel,
} from "../calls/format";
import { CALL_QUERY_MAX_RUNES, type OutcomeFilter, type TechnicalStatus } from "../calls/api";
import { AppLink } from "../shell/AppLink";
import { adminCallPath } from "../shell/routes";
import { PHONE_QUERY, useMediaQuery } from "../shell/useMediaQuery";
import { usePagedSection } from "../calls/sectionHooks";
import { adminCallDetailSource, CallDetailSourceProvider } from "../calls/CallDetailSource";
import { CallDetailView } from "../calls/CallDetailView";

export const CONTENT_PAGE_SIZE = 20;

/** The notice shown on every content screen: the user step, the call list and call detail. */
export const CONTENT_NOTICE = "This access is recorded in the audit log.";

/** Spec 8.2 and 8.5 copy for a content read failure. Forbidden has its own sentence; others use the shared messages. */
export function contentErrorMessage(code: string): string {
  return code === "forbidden" ? "Only administrators can read call content." : adminErrorMessage(code);
}

/** The chosen user and the reason. Held in React state only. */
export interface ContentAccess {
  readonly user: ManagedUser;
  readonly reason: string;
}

export interface ContentAccessViewProps {
  /** The call id when opened at /admin/content/calls/{id}, otherwise null. */
  readonly callId: string | null;
}

export function ContentAccessView({ callId }: ContentAccessViewProps) {
  const [access, setAccess] = useState<ContentAccess | null>(null);
  // Set when "Change user" returns to the gate, so focus moves to its heading and is not lost.
  const [gateFocus, setGateFocus] = useState(false);

  // Memoised: CallDetailView refetches whenever its source identity changes.
  const source = useMemo(
    () => (access === null ? null : adminCallDetailSource(access.reason, access.user.username)),
    [access],
  );

  if (access === null || source === null) {
    return (
      <ContentShell>
        <ReasonGate
          callId={callId}
          focusOnMount={gateFocus}
          onSubmit={(next) => {
            setGateFocus(false);
            setAccess(next);
          }}
        />
      </ContentShell>
    );
  }

  if (callId !== null) {
    return (
      <ContentShell>
        <CallDetailSourceProvider source={source}>
          <CallDetailView key={callId} callId={callId} />
        </CallDetailSourceProvider>
      </ContentShell>
    );
  }

  return (
    <ContentShell>
      <ContentCallsSection
        access={access}
        onChangeUser={() => {
          setGateFocus(true);
          setAccess(null);
        }}
      />
    </ContentShell>
  );
}

function ContentShell({ children }: { readonly children: ReactNode }) {
  return (
    <div className="ch-content-access">
      <p className="ch-banner" role="note">{CONTENT_NOTICE}</p>
      {children}
    </div>
  );
}

/** The step before any content loads: a user, a reason, and the View calls button. */
export function ReasonGate({
  callId,
  focusOnMount,
  onSubmit,
}: {
  readonly callId: string | null;
  readonly focusOnMount: boolean;
  readonly onSubmit: (access: ContentAccess) => void;
}) {
  const [users, setUsers] = useState<readonly ManagedUser[] | null>(null);
  const [usersError, setUsersError] = useState(false);
  const [usersAttempt, setUsersAttempt] = useState(0);
  const [userId, setUserId] = useState("");
  const [reason, setReason] = useState("");
  const headingRef = useRef<HTMLHeadingElement>(null);
  const formId = useId();
  const userSelectId = `${formId}-user`;
  const reasonId = `${formId}-reason`;
  const hintId = `${formId}-hint`;
  const counterId = `${formId}-counter`;
  const reasonErrorId = `${formId}-reason-error`;

  useEffect(() => {
    if (focusOnMount) headingRef.current?.focus();
  }, [focusOnMount]);

  useEffect(() => {
    const controller = new AbortController();
    listUsers()
      .then((list) => {
        if (controller.signal.aborted) return;
        setUsers(list);
        setUsersError(false);
      })
      .catch(() => {
        if (!controller.signal.aborted) setUsersError(true);
      });
    return () => controller.abort();
  }, [usersAttempt]);

  const problem = reasonProblem(reason);
  const reasonLength = [...reason.trim()].length;
  // The error appears once something is typed. The button stays disabled until both fields are valid.
  const reasonMessage =
    problem === null || reason === ""
      ? null
      : problem === "control"
        ? "Remove line breaks and control characters from the reason."
        : `Enter a reason of ${REASON_MIN_CHARS} to ${REASON_MAX_CHARS} characters.`;
  const selectedUser = (users ?? []).find((candidate) => candidate.id === userId) ?? null;
  const canSubmit = selectedUser !== null && problem === null;

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (selectedUser === null || problem !== null) return;
    onSubmit({ user: selectedUser, reason: reason.trim() });
  }

  const describedBy = [hintId, counterId, reasonMessage !== null ? reasonErrorId : null].filter(Boolean).join(" ");

  return (
    <section aria-labelledby={`${formId}-step`} className="ch-panel">
      <h2 id={`${formId}-step`} ref={headingRef} tabIndex={-1}>
        {callId !== null ? "Enter a reason to open this call" : "Open a user's calls"}
      </h2>
      {callId !== null ? <p className="ch-muted">Enter a reason to read this call.</p> : null}

      <form className="ch-form" onSubmit={handleSubmit} noValidate>
        <div className="ch-field">
          <label htmlFor={userSelectId}>User</label>
          <select id={userSelectId} value={userId} onChange={(event) => setUserId(event.target.value)} disabled={users === null}>
            <option value="">Choose a user</option>
            {(users ?? []).map((user) => (
              <option key={user.id} value={user.id}>{user.username}</option>
            ))}
          </select>
          {usersError ? (
            <div className="ch-error" role="alert">
              <p>Users could not be loaded.</p>
              <button type="button" onClick={() => setUsersAttempt((count) => count + 1)}>Try again</button>
            </div>
          ) : null}
        </div>

        <div className="ch-field">
          <label htmlFor={reasonId}>Reason for access</label>
          <p id={hintId} className="ch-field-hint">Required. 3 to 200 characters. It is stored in the audit log with each read.</p>
          <textarea
            id={reasonId}
            rows={3}
            value={reason}
            onChange={(event) => setReason(event.target.value)}
            aria-describedby={describedBy}
            aria-invalid={reasonMessage !== null ? true : undefined}
          />
          <p id={counterId} className="ch-field-hint">{`${reasonLength} of ${REASON_MAX_CHARS}`}</p>
          {reasonMessage !== null ? <p id={reasonErrorId} className="ch-field-error">{reasonMessage}</p> : null}
        </div>

        <div className="ch-form-actions">
          <button type="submit" className="ch-button-primary" disabled={!canSubmit}>
            View calls
          </button>
        </div>
      </form>
    </section>
  );
}

/** The call list for one user. It loads only after the reason is submitted. */
function ContentCallsSection({ access, onChangeUser }: { readonly access: ContentAccess; readonly onChangeUser: () => void }) {
  const [status, setStatus] = useState<TechnicalStatus | "">("");
  const [outcome, setOutcome] = useState<OutcomeFilter | "">("");
  const [q, setQ] = useState("");
  const [applied, setApplied] = useState({ status: "" as TechnicalStatus | "", outcome: "" as OutcomeFilter | "", q: "" });
  const formId = useId();
  const phone = useMediaQuery(PHONE_QUERY);
  const headingRef = useRef<HTMLHeadingElement>(null);

  // The list is a new step after the reason is submitted, so focus its heading.
  useEffect(() => {
    headingRef.current?.focus();
  }, []);

  const paged = usePagedSection(
    JSON.stringify({ userId: access.user.id, ...applied }),
    (cursor, signal) =>
      listUserCalls(
        access.user.id,
        access.reason,
        {
          cursor,
          limit: CONTENT_PAGE_SIZE,
          status: applied.status === "" ? undefined : applied.status,
          outcome: applied.outcome === "" ? undefined : applied.outcome,
          q: applied.q === "" ? undefined : applied.q,
        },
        signal,
      ),
    (page: CallsPage) => page.next_cursor ?? "",
  );
  const { state } = paged;
  const calls = state.kind === "ready" ? state.pages.flatMap((page) => page.calls) : [];
  const filtered = applied.status !== "" || applied.outcome !== "" || applied.q !== "";

  function applyFilters(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setApplied({ status, outcome, q: q.trim() });
  }

  return (
    <section aria-labelledby={`${formId}-list`} className="ch-panel">
      <h2 id={`${formId}-list`} ref={headingRef} tabIndex={-1}>{`Calls for ${access.user.username}`}</h2>
      <p>
        <button type="button" className="ch-link-button" onClick={onChangeUser}>Change user</button>
      </p>

      <form className="ch-filters" role="search" onSubmit={applyFilters}>
        <div className="ch-field">
          <label htmlFor={`${formId}-status`}>Status</label>
          <select id={`${formId}-status`} value={status} onChange={(event) => setStatus(event.target.value as TechnicalStatus | "")}>
            <option value="">All statuses</option>
            {TECHNICAL_STATUSES.map((value) => (
              <option key={value} value={value}>{technicalStatusLabel(value)}</option>
            ))}
          </select>
        </div>
        <div className="ch-field">
          <label htmlFor={`${formId}-outcome`}>Outcome</label>
          <select id={`${formId}-outcome`} value={outcome} onChange={(event) => setOutcome(event.target.value as OutcomeFilter | "")}>
            <option value="">All outcomes</option>
            {OUTCOME_FILTERS.map((value) => (
              <option key={value} value={value}>{outcomeFilterLabel(value)}</option>
            ))}
          </select>
        </div>
        <div className="ch-field ch-field--search">
          <label htmlFor={`${formId}-q`}>Search</label>
          <input
            id={`${formId}-q`}
            type="search"
            maxLength={CALL_QUERY_MAX_RUNES}
            value={q}
            onChange={(event) => setQ(event.target.value)}
            aria-describedby={`${formId}-q-hint`}
            autoComplete="off"
          />
          <p id={`${formId}-q-hint`} className="ch-field-hint">Number or recipient</p>
        </div>
        <div className="ch-form-actions">
          <button type="submit">Apply filters</button>
        </div>
      </form>

      {state.kind === "loading" ? <p className="ch-muted" role="status">Loading calls…</p> : null}

      {state.kind === "error" ? (
        <div className="ch-error" role="alert">
          <p>{contentErrorMessage(state.code)}</p>
          <button type="button" onClick={paged.retry}>Retry</button>
        </div>
      ) : null}

      {state.kind === "ready" && calls.length === 0 ? (
        <p className="ch-empty">{filtered ? "No calls match these filters." : `${access.user.username} has no calls.`}</p>
      ) : null}

      {state.kind === "ready" && calls.length > 0 ? (
        phone ? <ContentCards calls={calls} /> : <ContentTable calls={calls} />
      ) : null}

      {state.kind === "ready" && state.moreError !== null ? (
        <div className="ch-error" role="alert">
          <p>More calls could not be loaded.</p>
          <button type="button" onClick={paged.loadMore}>Try again</button>
        </div>
      ) : null}

      {state.kind === "ready" && calls.length > 0 ? (
        <div className="ch-load-more">
          {state.nextCursor === "" ? null : (
            <button type="button" onClick={paged.loadMore} disabled={state.loadingMore} aria-busy={state.loadingMore}>
              Load more calls
            </button>
          )}
          <p className="ch-status" role="status">
            {state.loadingMore
              ? "Loading more calls"
              : state.nextCursor === ""
                ? "All matching calls are shown."
                : `${calls.length} calls shown.`}
          </p>
        </div>
      ) : null}
    </section>
  );
}

/**
 * Each recipient is an in-app link. It keeps the access in memory, so the reason is not asked again.
 */
function ContentTable({ calls }: { readonly calls: readonly Call[] }) {
  return (
    <div className="ch-table-wrap" role="region" tabIndex={0} aria-label="Calls. Scroll sideways to see more.">
      <table>
        <caption className="sr-only">Calls</caption>
        <thead>
          <tr>
            <th scope="col">Recipient</th>
            <th scope="col">Number</th>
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
                <td>
                  <AppLink href={adminCallPath(call.call_id)} className="ch-row-link">
                    {call.recipient ?? "No recipient recorded"}
                  </AppLink>
                </td>
                <td className="ch-nums">{call.to_number}</td>
                <td>{started ? <time dateTime={started.iso}>{started.text}</time> : "Time unknown"}</td>
                <td>{durationLabel(call.duration_seconds, call.technical_status)}</td>
                <td><TechnicalStatusBadge status={call.technical_status} /></td>
                <td><OutcomeBadge outcome={call.task_outcome} /></td>
                <td>{costLabel(call.details.cost)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function ContentCards({ calls }: { readonly calls: readonly Call[] }) {
  return (
    <ul className="ch-cards">
      {calls.map((call) => {
        const started = formatTimestamp(call.created_at);
        return (
          <li key={call.call_id} className="ch-card">
            <AppLink href={adminCallPath(call.call_id)} className="ch-card-link">
              <span className="ch-card-title">{call.recipient ?? "No recipient recorded"}</span>
              <span className="ch-muted">{call.to_number}</span>
              <span className="ch-muted">
                {started ? <time dateTime={started.iso}>{started.text}</time> : "Time unknown"} · {durationLabel(call.duration_seconds, call.technical_status)}
              </span>
              <span className="ch-badges">
                <TechnicalStatusBadge status={call.technical_status} />
                <OutcomeBadge outcome={call.task_outcome} />
              </span>
              <span className="ch-muted">{costLabel(call.details.cost)}</span>
            </AppLink>
          </li>
        );
      })}
    </ul>
  );
}

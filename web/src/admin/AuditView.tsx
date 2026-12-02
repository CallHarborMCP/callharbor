// The audit log: filters in the URL query, then cursor-paged events. A filter change
// restarts the list. Each event's details are key/value text, never HTML.

import { useEffect, useId, useState, type FormEvent } from "react";
import { adminErrorMessage } from "./adminClient";
import { listAuditEvents, type AuditEvent, type AuditEventsPage, type AuditFilters, type AuditOutcome } from "./audit";
import { listUsers, type ManagedUser } from "../identity/users";
import { replaceLocation } from "../shell/navigation";
import { adminPath } from "../shell/routes";
import { formatTimestamp } from "../calls/format";
import { PHONE_QUERY, useMediaQuery } from "../shell/useMediaQuery";
import { usePagedSection } from "../calls/sectionHooks";

export const AUDIT_PAGE_SIZE = 50;
const ACTION_MAX_CHARS = 128;

export interface AuditFormFields {
  readonly actor: string;
  readonly target: string;
  readonly action: string;
  readonly outcome: AuditOutcome | "";
  /** datetime-local value, for example 2026-11-30T14:05. Empty means no bound. */
  readonly from: string;
  readonly to: string;
}

export const EMPTY_AUDIT_FIELDS: AuditFormFields = { actor: "", target: "", action: "", outcome: "", from: "", to: "" };

const OUTCOMES: readonly AuditOutcome[] = ["success", "denied", "failed"];
const OUTCOME_LABELS: Readonly<Record<AuditOutcome, string>> = { success: "Success", denied: "Denied", failed: "Failed" };

/** Reads the filter fields from a URL query string. Unknown or invalid values fall back to empty. */
export function auditFieldsFromSearch(search: string): AuditFormFields {
  const params = new URLSearchParams(search);
  const outcome = params.get("outcome") ?? "";
  return {
    actor: params.get("actor") ?? "",
    target: params.get("target") ?? "",
    action: params.get("action") ?? "",
    outcome: (OUTCOMES as readonly string[]).includes(outcome) ? (outcome as AuditOutcome) : "",
    from: params.get("from") ?? "",
    to: params.get("to") ?? "",
  };
}

/** The URL query for the filter fields. Empty fields are left out, so the URL stays short. */
export function searchFromAuditFields(fields: AuditFormFields): string {
  const params = new URLSearchParams();
  const entries: [string, string][] = [
    ["actor", fields.actor],
    ["target", fields.target],
    ["action", fields.action],
    ["outcome", fields.outcome],
    ["from", fields.from],
    ["to", fields.to],
  ];
  for (const [key, value] of entries) {
    if (value !== "") params.set(key, value);
  }
  return params.toString();
}

/**
 * Converts a datetime-local value to an RFC 3339 instant in UTC. The form is in the viewer's
 * local time. Returns null for an empty or unparseable value.
 */
export function localToRfc3339(value: string): string | null {
  if (value === "") return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return null;
  return date.toISOString();
}

/** The end time must not be before the start time. Returns the field error, or null. */
export function auditRangeError(fields: AuditFormFields): string | null {
  const since = localToRfc3339(fields.from);
  const until = localToRfc3339(fields.to);
  if (since !== null && until !== null && until < since) return "The end time must be after the start time.";
  return null;
}

/** Turns the form fields into the API filters. The caller checks auditRangeError first. */
export function auditFiltersFromFields(fields: AuditFormFields): AuditFilters {
  const action = fields.action.trim();
  return {
    actorUserId: fields.actor === "" ? undefined : fields.actor,
    targetUserId: fields.target === "" ? undefined : fields.target,
    action: action === "" ? undefined : action,
    outcome: fields.outcome === "" ? undefined : fields.outcome,
    since: localToRfc3339(fields.from) ?? undefined,
    until: localToRfc3339(fields.to) ?? undefined,
    limit: AUDIT_PAGE_SIZE,
  };
}

interface FieldError {
  readonly field: "to" | "action";
  readonly message: string;
}

export function AuditView({ search }: { readonly search: string }) {
  const initial = auditFieldsFromSearch(search);
  const [draft, setDraft] = useState<AuditFormFields>(initial);
  const [applied, setApplied] = useState<AuditFormFields>(initial);
  const [fieldError, setFieldError] = useState<FieldError | null>(null);
  const [users, setUsers] = useState<readonly ManagedUser[] | null>(null);
  const [usersError, setUsersError] = useState(false);
  const formId = useId();
  const phone = useMediaQuery(PHONE_QUERY);

  useEffect(() => {
    const controller = new AbortController();
    listUsers()
      .then((list) => {
        if (!controller.signal.aborted) setUsers(list);
      })
      .catch(() => {
        if (!controller.signal.aborted) setUsersError(true);
      });
    return () => controller.abort();
  }, []);

  const paged = usePagedSection(
    JSON.stringify(applied),
    (cursor, signal) => listAuditEvents({ ...auditFiltersFromFields(applied), cursor }, signal),
    (page: AuditEventsPage) => page.next_cursor ?? "",
  );
  const { state } = paged;
  const events = state.kind === "ready" ? state.pages.flatMap((page) => page.items) : [];
  const filtered = searchFromAuditFields(applied) !== "";

  function apply(next: AuditFormFields) {
    const rangeError = auditRangeError(next);
    if (rangeError !== null) {
      setFieldError({ field: "to", message: rangeError });
      return;
    }
    if (next.action.trim().length > ACTION_MAX_CHARS) {
      setFieldError({ field: "action", message: `Use ${ACTION_MAX_CHARS} characters or fewer.` });
      return;
    }
    setFieldError(null);
    setApplied(next);
    const query = searchFromAuditFields(next);
    replaceLocation(query === "" ? adminPath("audit") : `${adminPath("audit")}?${query}`);
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    apply(draft);
  }

  function clearFilters() {
    setDraft(EMPTY_AUDIT_FIELDS);
    apply(EMPTY_AUDIT_FIELDS);
  }

  return (
    <>
      <section aria-labelledby={`${formId}-filters`} className="ch-panel">
        <h2 id={`${formId}-filters`}>Filter events</h2>
        <form className="ch-filters" onSubmit={handleSubmit} noValidate>
          <UserSelect
            id={`${formId}-actor`}
            label="Actor"
            value={draft.actor}
            onChange={(actor) => setDraft({ ...draft, actor })}
            users={users}
            usersError={usersError}
          />
          <UserSelect
            id={`${formId}-target`}
            label="Target"
            value={draft.target}
            onChange={(target) => setDraft({ ...draft, target })}
            users={users}
            usersError={usersError}
          />
          <div className="ch-field">
            <label htmlFor={`${formId}-action`}>Action</label>
            <input
              id={`${formId}-action`}
              type="text"
              value={draft.action}
              onChange={(event) => setDraft({ ...draft, action: event.target.value })}
              aria-describedby={`${formId}-action-hint${fieldError?.field === "action" ? ` ${formId}-action-error` : ""}`}
              aria-invalid={fieldError?.field === "action" ? true : undefined}
              autoComplete="off"
            />
            <p id={`${formId}-action-hint`} className="ch-field-hint">Exact action name, for example user.sessions_revoked.</p>
            {fieldError?.field === "action" ? (
              <p id={`${formId}-action-error`} className="ch-field-error">{fieldError.message}</p>
            ) : null}
          </div>
          <div className="ch-field">
            <label htmlFor={`${formId}-outcome`}>Outcome</label>
            <select
              id={`${formId}-outcome`}
              value={draft.outcome}
              onChange={(event) => setDraft({ ...draft, outcome: event.target.value as AuditOutcome | "" })}
            >
              <option value="">All outcomes</option>
              {OUTCOMES.map((outcome) => (
                <option key={outcome} value={outcome}>{OUTCOME_LABELS[outcome]}</option>
              ))}
            </select>
          </div>
          <div className="ch-field">
            <label htmlFor={`${formId}-from`}>From</label>
            <input id={`${formId}-from`} type="datetime-local" value={draft.from} onChange={(event) => setDraft({ ...draft, from: event.target.value })} />
          </div>
          <div className="ch-field">
            <label htmlFor={`${formId}-to`}>To</label>
            <input
              id={`${formId}-to`}
              type="datetime-local"
              value={draft.to}
              onChange={(event) => setDraft({ ...draft, to: event.target.value })}
              aria-describedby={fieldError?.field === "to" ? `${formId}-to-error` : undefined}
              aria-invalid={fieldError?.field === "to" ? true : undefined}
            />
            {fieldError?.field === "to" ? <p id={`${formId}-to-error`} className="ch-field-error">{fieldError.message}</p> : null}
          </div>
          <div className="ch-form-actions">
            <button type="submit" className="ch-button-primary">Apply filters</button>
            {filtered ? (
              <button type="button" className="ch-link-button" onClick={clearFilters}>Clear filters</button>
            ) : null}
          </div>
        </form>
      </section>

      <section aria-labelledby={`${formId}-events`} className="ch-panel">
        <h2 id={`${formId}-events`}>Events</h2>

        {state.kind === "loading" ? <p className="ch-muted" role="status">Loading audit events…</p> : null}

        {state.kind === "error" ? (
          <div className="ch-error" role="alert">
            <p>The audit log could not be loaded.</p>
            <p>{adminErrorMessage(state.code)}</p>
            <button type="button" onClick={paged.retry}>Try again</button>
          </div>
        ) : null}

        {state.kind === "ready" && events.length === 0 ? (
          <p className="ch-empty">No audit events match these filters.</p>
        ) : null}

        {state.kind === "ready" && events.length > 0 ? (
          phone ? <AuditCards events={events} /> : <AuditTable events={events} />
        ) : null}

        {state.kind === "ready" && state.moreError !== null ? (
          <div className="ch-error" role="alert">
            <p>More events could not be loaded.</p>
            <button type="button" onClick={paged.loadMore}>Try again</button>
          </div>
        ) : null}

        {state.kind === "ready" && events.length > 0 ? (
          <div className="ch-load-more">
            {state.nextCursor === "" ? null : (
              <button type="button" onClick={paged.loadMore} disabled={state.loadingMore} aria-busy={state.loadingMore}>
                Load more events
              </button>
            )}
            <p className="ch-status" role="status">
              {state.loadingMore
                ? "Loading more events"
                : state.nextCursor === ""
                  ? "All matching events are shown."
                  : `${events.length} events shown.`}
            </p>
          </div>
        ) : null}
      </section>
    </>
  );
}

function UserSelect({
  id,
  label,
  value,
  onChange,
  users,
  usersError,
}: {
  readonly id: string;
  readonly label: string;
  readonly value: string;
  readonly onChange: (value: string) => void;
  readonly users: readonly ManagedUser[] | null;
  readonly usersError: boolean;
}) {
  return (
    <div className="ch-field">
      <label htmlFor={id}>{label}</label>
      <select id={id} value={value} onChange={(event) => onChange(event.target.value)} disabled={users === null}>
        <option value="">All users</option>
        {(users ?? []).map((user) => (
          <option key={user.id} value={user.id}>{user.username}</option>
        ))}
      </select>
      {usersError ? <p className="ch-field-error">Users could not be loaded. Filter by user is unavailable.</p> : null}
    </div>
  );
}

function AuditTable({ events }: { readonly events: readonly AuditEvent[] }) {
  return (
    <div className="ch-table-wrap" role="region" tabIndex={0} aria-label="Audit events. Scroll sideways to see more.">
      <table>
        <caption className="sr-only">Audit events</caption>
        <thead>
          <tr>
            <th scope="col">When</th>
            <th scope="col">Actor</th>
            <th scope="col">Target</th>
            <th scope="col">Action</th>
            <th scope="col">Resource</th>
            <th scope="col">Outcome</th>
            <th scope="col">Details</th>
          </tr>
        </thead>
        <tbody>
          {events.map((event) => (
            <AuditRow key={event.id} event={event} />
          ))}
        </tbody>
      </table>
    </div>
  );
}

function AuditRow({ event }: { readonly event: AuditEvent }) {
  return (
    <tr>
      <td><WhenText value={event.occurred_at} /></td>
      <td>{actorLabel(event)}</td>
      <td>{targetLabel(event)}</td>
      <td><code>{event.action}</code></td>
      <td>{resourceLabel(event)}</td>
      <td><OutcomeBadge outcome={event.outcome} /></td>
      <td><AuditDetails event={event} /></td>
    </tr>
  );
}

/** Phones: one card per event, with the same fields and the same details disclosure. */
function AuditCards({ events }: { readonly events: readonly AuditEvent[] }) {
  return (
    <ul className="ch-profile-list" aria-label="Audit events">
      {events.map((event) => (
        <li key={event.id} className="ch-profile">
          <div className="ch-profile-main">
            <p className="ch-profile-name"><code>{event.action}</code></p>
            <p className="ch-muted"><WhenText value={event.occurred_at} /></p>
            <dl className="ch-profile-facts">
              <div><dt>Actor</dt><dd>{actorLabel(event)}</dd></div>
              <div><dt>Target</dt><dd>{targetLabel(event)}</dd></div>
              <div><dt>Resource</dt><dd>{resourceLabel(event)}</dd></div>
              <div><dt>Outcome</dt><dd><OutcomeBadge outcome={event.outcome} /></dd></div>
            </dl>
            <AuditDetails event={event} />
          </div>
        </li>
      ))}
    </ul>
  );
}

function WhenText({ value }: { readonly value: string }) {
  const when = formatTimestamp(value);
  return when ? <time dateTime={when.iso}>{when.text}</time> : <>Time unknown</>;
}

function OutcomeBadge({ outcome }: { readonly outcome: AuditOutcome }) {
  return <span className={`ch-badge ch-badge--outcome-${outcome}`}>{OUTCOME_LABELS[outcome]}</span>;
}

/** The actor's name. System events and blank names have their own labels. */
export function actorLabel(event: AuditEvent): string {
  if (event.actor_role === "system") return "System";
  return event.actor_username === "" ? "Unknown user" : event.actor_username;
}

function targetLabel(event: AuditEvent): string {
  return event.target_username === "" ? "—" : event.target_username;
}

/** Resource in "type id" form, or "—" when the event has none. */
export function resourceLabel(event: AuditEvent): string {
  if (event.resource_type === "" && event.resource_id === "") return "—";
  return [event.resource_type, event.resource_id].filter((part) => part !== "").join(" ");
}

/**
 * Disclosure for the event's detail. The panel stays in the DOM so aria-controls always
 * points at it. Keys and values are rendered as text only.
 */
function AuditDetails({ event }: { readonly event: AuditEvent }) {
  const [open, setOpen] = useState(false);
  const panelId = useId();
  const entries = Object.entries(event.detail);
  return (
    <div>
      <button type="button" aria-expanded={open} aria-controls={panelId} className="ch-link-button" onClick={() => setOpen((value) => !value)}>
        {open ? "Hide details" : "Show details"}
      </button>
      <div id={panelId} hidden={!open}>
        {entries.length === 0 ? (
          <p className="ch-muted">No extra details.</p>
        ) : (
          <dl className="ch-facts">
            {entries.map(([key, value]) => (
              <div key={key}>
                <dt><code>{key}</code></dt>
                <dd><code>{displayValue(value)}</code></dd>
              </div>
            ))}
          </dl>
        )}
      </div>
    </div>
  );
}

/** Nested values become JSON text, so they render as text and never as markup. */
export function displayValue(value: unknown): string {
  if (typeof value === "string") return value;
  if (value === null || value === undefined) return "—";
  return JSON.stringify(value);
}

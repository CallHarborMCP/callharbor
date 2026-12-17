// Call timeline from the sanitized event log. Each event shows a human label, the
// raw kind, its time, state and reason, and its non-content detail fields. Errors
// and failures carry a text marker, so they never depend on colour alone.

import type { CallEvent, CallEventsPage } from "./detailApi";
import { useCallDetailSource } from "./callDetailContext";
import { causeLabel, eventLabel, flagLabel, isProblemEvent, reasonLabel } from "./detailFormat";
import { formatTimestamp, technicalStatusLabel, TECHNICAL_STATUSES } from "./format";
import type { TechnicalStatus } from "./api";
import { SectionError } from "./SectionError";
import { sectionErrorMessage, usePagedSection } from "./sectionHooks";

function isTechnicalStatus(value: string): value is TechnicalStatus {
  return (TECHNICAL_STATUSES as readonly string[]).includes(value);
}

export function EventTimeline({ callId }: { readonly callId: string }) {
  const source = useCallDetailSource();
  const paged = usePagedSection(callId, (cursor, signal) => source.getCallEvents(callId, cursor, signal), (page: CallEventsPage) => page.next_cursor);
  const { state } = paged;

  return (
    <section aria-labelledby="timeline-heading" className="ch-panel ch-detail-section ch-disclosure">
      <details>
        <summary>
          <h2 id="timeline-heading">Timeline</h2>
        </summary>
        {state.kind === "loading" ? <p className="ch-muted" role="status">Loading timeline…</p> : null}
        {state.kind === "error" ? <SectionError message={sectionErrorMessage(state.code)} onRetry={paged.retry} /> : null}
        {state.kind === "ready" ? (
          <>
            {state.pages.flatMap((page) => page.events).length === 0 ? (
              <p className="ch-muted">No events were recorded for this call.</p>
            ) : (
              <ol className="ch-timeline">
                {state.pages.flatMap((page) => page.events).map((event) => (
                  <TimelineItem key={event.seq} event={event} />
                ))}
              </ol>
            )}
            {state.moreError !== null ? <SectionError message={sectionErrorMessage(state.moreError)} onRetry={paged.loadMore} /> : null}
            {state.nextCursor !== "" ? (
              <div className="ch-load-more">
                <button type="button" onClick={paged.loadMore} disabled={state.loadingMore} aria-describedby="timeline-more-status">
                  {state.loadingMore ? "Loading…" : "Load more events"}
                </button>
                <span id="timeline-more-status" className="sr-only" role="status">
                  {state.loadingMore ? "Loading more events" : ""}
                </span>
              </div>
            ) : null}
          </>
        ) : null}
      </details>
    </section>
  );
}

function TimelineItem({ event }: { readonly event: CallEvent }) {
  const problem = isProblemEvent(event);
  const when = formatTimestamp(event.occurred_at);
  const details = detailPairs(event);
  return (
    <li className={problem ? "ch-timeline-item ch-timeline-item--problem" : "ch-timeline-item"}>
      <div className="ch-timeline-head">
        <span className="ch-timeline-label">
          {problem ? <span className="ch-problem-mark">Problem: </span> : null}
          {eventLabel(event.kind)}
        </span>
        {when ? <time dateTime={when.iso} className="ch-timeline-time">{when.text}</time> : <span>Unknown time</span>}
      </div>
      {event.state !== null ? (
        <p className="ch-timeline-reason">State: {isTechnicalStatus(event.state) ? technicalStatusLabel(event.state) : event.state}</p>
      ) : null}
      {event.reason_code !== null && event.reason_code !== "" ? (
        <p className="ch-timeline-reason">Reason: {reasonLabel(event.reason_code)}</p>
      ) : null}
      {event.provider !== null ? <p className="ch-muted ch-timeline-reason">Provider: {event.provider}</p> : null}
      <details className="ch-event-technical">
        <summary>Technical</summary>
        <dl className="ch-facts ch-event-facts">
          <div>
            <dt>Event kind</dt>
            <dd>
              <code>{event.kind}</code>
            </dd>
          </div>
          <div>
            <dt>Sequence</dt>
            <dd>{event.seq}</dd>
          </div>
          {event.state !== null ? (
            <div>
              <dt>State code</dt>
              <dd>
                <code>{event.state}</code>
              </dd>
            </div>
          ) : null}
          {event.reason_code !== null && event.reason_code !== "" ? (
            <div>
              <dt>Reason code</dt>
              <dd>
                <code>{event.reason_code}</code>
              </dd>
            </div>
          ) : null}
          {details.map(([key, value]) => (
            <div key={key}>
              <dt>{key}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
      </details>
    </li>
  );
}

/** Non-content detail fields as key/value pairs, in a fixed order. Absent keys are skipped. */
function detailPairs(event: CallEvent): readonly (readonly [string, string])[] {
  const d = event.detail;
  const pairs: [string, string][] = [];
  if (d.code !== undefined) pairs.push(["Code", d.code]);
  if (d.reason !== undefined) pairs.push(["Detail reason", d.reason]);
  if (d.status !== undefined) pairs.push(["Status", d.status]);
  if (d.audible !== undefined) pairs.push(["Audible", d.audible ? "yes" : "no"]);
  if (d.played_ms !== undefined) pairs.push(["Played", `${d.played_ms} ms`]);
  if (d.sent_ms !== undefined) pairs.push(["Sent", `${d.sent_ms} ms`]);
  if (d.caused_by !== undefined) pairs.push(["Caused by", causeLabel(d.caused_by)]);
  if (d.turn_seq !== undefined) pairs.push(["Turn", String(d.turn_seq)]);
  if (d.quality_flags !== undefined && d.quality_flags.length > 0) {
    pairs.push(["Quality", d.quality_flags.map(flagLabel).join("; ")]);
  }
  if (d.invalid === true) pairs.push(["Invalid", "yes"]);
  return pairs;
}

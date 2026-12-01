// Summary facts for one call. Language comes from the brief, so it reads as
// loading or unavailable until the brief has arrived.

import type { Call } from "./api";
import { OutcomeBadge, TechnicalStatusBadge } from "./CallStatus";
import { costLabel, durationLabel, formatTimestamp, technicalStatusLabel } from "./format";
import { reasonLabel } from "./detailFormat";
import type { CallBrief } from "./detailApi";
import type { SectionState } from "./sectionHooks";

export interface CallFactsProps {
  readonly call: Call;
  readonly brief: SectionState<CallBrief>;
}

export function CallFacts({ call, brief }: CallFactsProps) {
  const created = formatTimestamp(call.created_at);
  const answered = formatTimestamp(call.answered_at);
  const ended = formatTimestamp(call.ended_at);
  // The technical reason is the call's cause (busy, hangup, media_failed). It is
  // not the task outcome's reason, so it sits in the technical status row.
  const technicalReason = call.details.outcome_reason_code;

  return (
    <section aria-labelledby="facts-heading" className="ch-panel">
      <h2 id="facts-heading" className="sr-only">
        Call facts
      </h2>
      <dl className="ch-facts">
        <div>
          <dt>Recipient</dt>
          <dd>{call.recipient ?? "No recipient recorded"}</dd>
        </div>
        <div>
          <dt>Number</dt>
          <dd className="ch-nums">{call.to_number}</dd>
        </div>
        <div>
          <dt>Language</dt>
          <dd>{languageText(brief)}</dd>
        </div>
        <div>
          <dt>Created</dt>
          <dd>{created ? <time dateTime={created.iso}>{created.text}</time> : "Unknown"}</dd>
        </div>
        <div>
          <dt>Answered</dt>
          <dd>{answered ? <time dateTime={answered.iso}>{answered.text}</time> : "Not answered"}</dd>
        </div>
        <div>
          <dt>Ended</dt>
          <dd>{ended ? <time dateTime={ended.iso}>{ended.text}</time> : "Not ended yet"}</dd>
        </div>
        <div>
          <dt>Connected time</dt>
          <dd>{durationLabel(call.duration_seconds, call.technical_status)}</dd>
        </div>
        <div>
          <dt>Technical status</dt>
          <dd>
            <TechnicalStatusBadge status={call.technical_status} />
            <span className="ch-muted ch-inline-note"> {technicalStatusLabel(call.technical_status)} is the call's state, not its result.</span>
            {technicalReason ? (
              <span className="ch-muted ch-inline-note">
                {" "}
                Technical reason: {reasonLabel(technicalReason)} (<code>{technicalReason}</code>)
              </span>
            ) : null}
          </dd>
        </div>
        <div>
          <dt>Task outcome</dt>
          <dd>
            <OutcomeBadge outcome={call.task_outcome} />
          </dd>
        </div>
        <div>
          <dt>Cost</dt>
          <dd>{costLabel(call.details.cost)}</dd>
        </div>
      </dl>
      <p className="ch-muted ch-hint">
        A connected call reached the recipient. Only the task outcome shows whether the goal was met.
      </p>
    </section>
  );
}

function languageText(brief: SectionState<CallBrief>): string {
  if (brief.kind === "loading") return "Loading…";
  if (brief.kind === "error") return "Unavailable";
  if (!brief.value.available || brief.value.brief === null) return "Not recorded";
  return brief.value.brief.language || "Not recorded";
}


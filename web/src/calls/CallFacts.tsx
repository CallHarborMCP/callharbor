// Summary header for one call: the recipient as the title, status and outcome badges, and the
// key facts. The status-versus-outcome note appears here once. Raw codes live in TechnicalDetails.

import type { Call } from "./api";
import { OutcomeBadge, TechnicalStatusBadge } from "./CallStatus";
import { costLabel, durationLabel, formatTimestamp } from "./format";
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

  return (
    <section aria-labelledby="facts-heading" className="ch-panel ch-call-header">
      <h2 id="facts-heading" className="sr-only">
        Call facts
      </h2>
      <p className="ch-call-recipient">{call.recipient ?? "No recipient recorded"}</p>
      <p className="ch-nums ch-muted ch-call-number">{call.to_number}</p>
      <p className="ch-badges">
        <TechnicalStatusBadge status={call.technical_status} />
        <OutcomeBadge outcome={call.task_outcome} />
      </p>
      <dl className="ch-facts ch-call-facts">
        <div>
          <dt>Date</dt>
          <dd>{created ? <time dateTime={created.iso}>{created.text}</time> : "Unknown"}</dd>
        </div>
        <div>
          <dt>Connected time</dt>
          <dd>{durationLabel(call.duration_seconds, call.technical_status)}</dd>
        </div>
        <div>
          <dt>Cost</dt>
          <dd>{costLabel(call.details.cost)}</dd>
        </div>
        <div>
          <dt>Language</dt>
          <dd>{languageText(brief)}</dd>
        </div>
        <div>
          <dt>Answered</dt>
          <dd>{answered ? <time dateTime={answered.iso}>{answered.text}</time> : "Not answered"}</dd>
        </div>
        <div>
          <dt>Ended</dt>
          <dd>{ended ? <time dateTime={ended.iso}>{ended.text}</time> : "Not ended yet"}</dd>
        </div>
      </dl>
      <p className="ch-muted ch-hint">
        The status shows how the call ran. A connected call reached the recipient. Only the outcome shows whether the task was met.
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

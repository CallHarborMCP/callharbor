// The task outcome, separate from the technical status. A connected or ended call
// can still have failed its task, and a pending call has no outcome yet.

import type { MouseEvent } from "react";
import type { Call, TaskEvidence } from "./api";
import { OutcomeBadge } from "./CallStatus";
import { formatTimestamp } from "./format";
import { reasonLabel } from "./detailFormat";

export interface OutcomePanelProps {
  readonly call: Call;
  /** Success criteria from the brief, in order. Null while the brief is unavailable. */
  readonly criteria: readonly string[] | null;
}

export function OutcomePanel({ call, criteria }: OutcomePanelProps) {
  const assessment = call.details.task_assessment;
  return (
    <section aria-labelledby="outcome-heading" className="ch-panel ch-detail-section">
      <h2 id="outcome-heading">Task outcome</h2>
      <p className="ch-outcome-summary">
        <OutcomeBadge outcome={call.task_outcome} /> <span>{outcomeSentence(call.task_outcome)}</span>
      </p>
      <p className="ch-muted ch-hint">The technical status only says how the call ran. It does not say whether the task was done.</p>

      {assessment === null ? null : (
        <>
          <dl className="ch-facts ch-outcome-facts">
            <div>
              <dt>Source</dt>
              <dd>{assessment.source === "voice_session" ? "Voice session report" : "Technical"}</dd>
            </div>
            <div>
              <dt>Assessed</dt>
              <dd>
                <AssessedTime value={assessment.assessed_at} />
              </dd>
            </div>
          </dl>

          {assessment.reason_codes.length > 0 ? (
            <div className="ch-outcome-block">
              <h3>Reasons</h3>
              <ul className="ch-reason-list">
                {assessment.reason_codes.map((code) => (
                  <li key={code}>
                    <span>{reasonLabel(code)}</span> <code>{code}</code>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}

          <EvidenceList evidence={assessment.evidence} criteria={criteria} />
        </>
      )}
    </section>
  );
}

function outcomeSentence(outcome: Call["task_outcome"]): string {
  switch (outcome) {
    case null:
      return "Not assessed yet. The outcome appears here once the call has been reviewed.";
    case "success":
      return "The call met its success criteria.";
    case "partial":
      return "Some success criteria were met, but not all of them.";
    case "failed":
      return "The call did not meet its success criteria.";
    case "unknown":
      return "There was not enough evidence to decide the outcome.";
  }
}

function AssessedTime({ value }: { readonly value: string }) {
  const formatted = formatTimestamp(value);
  return formatted ? <time dateTime={formatted.iso}>{formatted.text}</time> : <span>Unknown time</span>;
}

function EvidenceList({ evidence, criteria }: { readonly evidence: readonly TaskEvidence[]; readonly criteria: readonly string[] | null }) {
  if (evidence.length === 0) {
    return <p className="ch-muted">No evidence was recorded for this outcome.</p>;
  }
  return (
    <div className="ch-outcome-block">
      <h3>Evidence</h3>
      <ul className="ch-evidence-list">
        {evidence.map((item) => (
          <li key={`${item.kind}-${item.seq}-${item.criterion ?? ""}`} className="ch-evidence-item">
            <EvidenceLine item={item} criteria={criteria} />
          </li>
        ))}
      </ul>
    </div>
  );
}

function EvidenceLine({ item, criteria }: { readonly item: TaskEvidence; readonly criteria: readonly string[] | null }) {
  if (item.kind === "call_event") {
    return (
      <>
        <span>Call event</span> <code>{item.code ?? "no code"}</code> <span className="ch-muted">at event {item.seq}</span>
      </>
    );
  }
  const criterionText = item.criterion !== undefined ? criteria?.[item.criterion - 1] : undefined;
  return (
    <>
      <span>
        {item.criterion !== undefined ? `Criterion ${item.criterion}` : "Transcript quote"}
        {criterionText !== undefined ? <span className="ch-muted">: {criterionText}</span> : null}
      </span>{" "}
      <MetBadge met={item.met} />{" "}
      <TurnLink seq={item.seq} />
    </>
  );
}

function MetBadge({ met }: { readonly met: boolean | null | undefined }) {
  if (met === true) return <span className="ch-badge ch-badge--outcome-success">Met</span>;
  if (met === false) return <span className="ch-badge ch-badge--outcome-failed">Not met</span>;
  return <span className="ch-badge ch-badge--outcome-pending">Not reported</span>;
}

/**
 * Scrolls to and focuses the transcript turn with this seq. The hash is not
 * written to the URL, so Back and Forward keep the call page as it was.
 */
function TurnLink({ seq }: { readonly seq: number }) {
  function jump(event: MouseEvent<HTMLAnchorElement>) {
    // Always handled here, so the browser never rewrites the hash of this page.
    event.preventDefault();
    const target = document.getElementById(`turn-${seq}`);
    if (!target) return;
    target.scrollIntoView?.({ block: "center" });
    target.focus({ preventScroll: true });
  }
  return (
    <a href={`#turn-${seq}`} onClick={jump}>
      Transcript turn {seq}
    </a>
  );
}

// The task outcome, in human words. Raw reason and event codes are in TechnicalDetails, so this
// panel never repeats the technical status. A pending call has no outcome yet.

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
      <h2 id="outcome-heading">Outcome</h2>
      <p className="ch-outcome-summary">
        <OutcomeBadge outcome={call.task_outcome} /> <span>{outcomeSentence(call.task_outcome)}</span>
      </p>

      {assessment === null ? null : (
        <>
          <p className="ch-muted ch-hint">
            Reported by {assessment.source === "voice_session" ? "the voice session" : "the technical record"}
            {" · "}
            <AssessedTime value={assessment.assessed_at} />
          </p>

          {assessment.reason_codes.length > 0 ? (
            <div className="ch-outcome-block">
              <h3>Why</h3>
              <ul className="ch-reason-list">
                {assessment.reason_codes.map((code) => (
                  <li key={code}>{reasonLabel(code)}</li>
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
  // Call events are not transcript evidence; their codes are in Technical details.
  const turns = evidence.filter((item) => item.kind !== "call_event");
  if (turns.length === 0) {
    return <p className="ch-muted">No transcript evidence was recorded for this outcome.</p>;
  }
  return (
    <div className="ch-outcome-block">
      <h3>Evidence</h3>
      <ul className="ch-evidence-list">
        {turns.map((item) => (
          <li key={`${item.kind}-${item.seq}-${item.criterion ?? ""}`} className="ch-evidence-item">
            <EvidenceLine item={item} criteria={criteria} />
          </li>
        ))}
      </ul>
    </div>
  );
}

function EvidenceLine({ item, criteria }: { readonly item: TaskEvidence; readonly criteria: readonly string[] | null }) {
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
 * written to the URL, so Back and Forward keep the call page as it was. The
 * transcript is always rendered, so the target exists whichever disclosure is open.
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

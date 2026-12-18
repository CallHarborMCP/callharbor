// Raw identifiers and codes for one call, behind a collapsed disclosure. Nothing is removed from
// the page: the same values the main view used to show now sit here, as code, with their labels.

import type { Call, TaskAssessment } from "./api";
import { reasonLabel } from "./detailFormat";
import type { CallBrief } from "./detailApi";
import type { SectionState } from "./sectionHooks";

export interface TechnicalDetailsProps {
  readonly call: Call;
  readonly brief: SectionState<CallBrief>;
}

export function TechnicalDetails({ call, brief }: TechnicalDetailsProps) {
  const assessment: TaskAssessment | null = call.details.task_assessment;
  const technicalReason = call.details.outcome_reason_code;
  return (
    <section aria-labelledby="technical-details-heading" className="ch-panel ch-detail-section ch-disclosure">
      <details>
        <summary>
          <h2 id="technical-details-heading">Technical details</h2>
        </summary>
        <dl className="ch-facts ch-technical-facts">
          <div>
            <dt>Technical status code</dt>
            <dd>
              <code>{call.technical_status}</code>
            </dd>
          </div>
          <div>
            <dt>Technical reason</dt>
            <dd>
              {technicalReason ? (
                <>
                  {reasonLabel(technicalReason)} <code>{technicalReason}</code>
                </>
              ) : (
                "None recorded"
              )}
            </dd>
          </div>
          <div>
            <dt>Task outcome code</dt>
            <dd>
              <code>{call.task_outcome ?? "pending"}</code>
            </dd>
          </div>
          {assessment !== null ? (
            <div>
              <dt>Assessment source</dt>
              <dd>{assessment.source === "voice_session" ? "voice_session" : "technical"}</dd>
            </div>
          ) : null}
        </dl>

        {assessment !== null && assessment.reason_codes.length > 0 ? (
          <div className="ch-technical-block">
            <h3>Outcome reason codes</h3>
            <ul className="ch-code-list">
              {assessment.reason_codes.map((code) => (
                <li key={code}>
                  <code>{code}</code> <span className="ch-muted">{reasonLabel(code)}</span>
                </li>
              ))}
            </ul>
          </div>
        ) : null}

        {assessment !== null && assessment.evidence.length > 0 ? (
          <div className="ch-technical-block">
            <h3>Evidence references</h3>
            <ul className="ch-code-list">
              {assessment.evidence.map((item) => (
                <li key={`${item.kind}-${item.seq}-${item.criterion ?? ""}`}>
                  <code>{item.kind}</code> <span className="ch-muted">seq {item.seq}</span>
                  {item.kind === "call_event" && item.code ? (
                    <>
                      {" "}
                      <code>{item.code}</code>
                    </>
                  ) : null}
                </li>
              ))}
            </ul>
          </div>
        ) : null}

        <BriefRecord state={brief} />
      </details>
    </section>
  );
}

function BriefRecord({ state }: { readonly state: SectionState<CallBrief> }) {
  if (state.kind !== "ready" || state.value.version === null || state.value.sha256 === null) {
    return null;
  }
  return (
    <div className="ch-technical-block">
      <h3>Brief record</h3>
      <p className="ch-immutable">
        Immutable record · version {state.value.version} · sha256 <code className="ch-hash">{state.value.sha256}</code>
      </p>
    </div>
  );
}

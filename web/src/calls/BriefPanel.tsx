// The immutable brief the call was made with. Shown in full, never truncated.
// Success criteria are numbered from 1, because evidence refers to them by index.

import type { CallBrief } from "./detailApi";
import { SectionError } from "./SectionError";
import { sectionErrorMessage, type SectionState } from "./sectionHooks";

export interface BriefPanelProps {
  /** Loaded by the parent view, which also feeds the facts and the evidence list. */
  readonly state: SectionState<CallBrief>;
  readonly onRetry: () => void;
}

export function BriefPanel({ state, onRetry }: BriefPanelProps) {
  return (
    <section aria-labelledby="brief-heading" className="ch-panel ch-detail-section">
      <h2 id="brief-heading">Brief</h2>
      {state.kind === "loading" ? <p className="ch-muted" role="status">Loading brief…</p> : null}
      {state.kind === "error" ? <SectionError message={sectionErrorMessage(state.code)} onRetry={onRetry} /> : null}
      {state.kind === "ready" ? <BriefBody brief={state.value} /> : null}
    </section>
  );
}

function BriefBody({ brief }: { readonly brief: CallBrief }) {
  if (!brief.available || brief.brief === null) {
    return <p className="ch-muted">This call's brief was removed by retention.</p>;
  }
  const content = brief.brief;
  return (
    <div className="ch-brief">
      <dl className="ch-brief-meta">
        <div>
          <dt>Recipient</dt>
          <dd>{content.recipient || "Not recorded"}</dd>
        </div>
        <div>
          <dt>Language</dt>
          <dd>{content.language || "Not recorded"}</dd>
        </div>
      </dl>
      <BriefText label="Objective" text={content.objective} />
      <BriefText label="Context" text={content.context} />
      <BriefText label="Instructions" text={content.instructions} />
      <BriefList label="Constraints" items={content.constraints} />
      <BriefList label="Fallbacks" items={content.fallbacks} />
      <BriefCriteria items={content.success_criteria} />
      <ImmutableRecord brief={brief} />
    </div>
  );
}

function BriefText({ label, text }: { readonly label: string; readonly text: string }) {
  if (text === "") return null;
  return (
    <div className="ch-brief-block">
      <h3>{label}</h3>
      <p className="ch-brief-text">{text}</p>
    </div>
  );
}

function BriefList({ label, items }: { readonly label: string; readonly items: readonly string[] }) {
  if (items.length === 0) return null;
  return (
    <div className="ch-brief-block">
      <h3>{label}</h3>
      <ul className="ch-brief-list">
        {items.map((item, index) => (
          <li key={`${index}-${item.length}`} className="ch-brief-text">
            {item}
          </li>
        ))}
      </ul>
    </div>
  );
}

function BriefCriteria({ items }: { readonly items: readonly string[] }) {
  if (items.length === 0) return null;
  return (
    <div className="ch-brief-block">
      <h3>Success criteria</h3>
      <ol className="ch-brief-list ch-criteria" aria-label="Success criteria, numbered from 1">
        {items.map((item, index) => (
          <li key={`${index}-${item.length}`} className="ch-brief-text">
            {item}
          </li>
        ))}
      </ol>
    </div>
  );
}

function ImmutableRecord({ brief }: { readonly brief: CallBrief }) {
  if (brief.version === null && brief.sha256 === null) return null;
  return (
    <p className="ch-muted ch-immutable">
      Immutable record
      {brief.version !== null ? ` · version ${brief.version}` : ""}
      {brief.sha256 !== null ? (
        <>
          {" · sha256 "}
          <code className="ch-hash">{brief.sha256}</code>
        </>
      ) : null}
    </p>
  );
}


// Text badges for technical status and task outcome. Each badge carries its
// label as text, so meaning never depends on color alone.

import type { TaskOutcome, TechnicalStatus } from "./api";
import { taskOutcomeLabel, technicalStatusLabel } from "./format";

export function TechnicalStatusBadge({ status }: { readonly status: TechnicalStatus }) {
  return <span className={`ch-badge ch-badge--${status}`}>{technicalStatusLabel(status)}</span>;
}

export function OutcomeBadge({ outcome }: { readonly outcome: TaskOutcome | null }) {
  const variant = outcome ?? "pending";
  return <span className={`ch-badge ch-badge--outcome-${variant}`}>{taskOutcomeLabel(outcome)}</span>;
}

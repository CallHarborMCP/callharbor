// Shared constants and copy for the administrator content screens. Kept apart from
// ContentAccessView.tsx so the component module exports only components (react-refresh).

import { adminErrorMessage, reasonProblem, REASON_MAX_CHARS, REASON_MIN_CHARS } from "./adminClient";

export const CONTENT_PAGE_SIZE = 20;

/** The notice shown on every content screen: the user step, the call list and call detail. */
export const CONTENT_NOTICE = "This access is recorded in the audit log.";

/** Spec 8.2 and 8.5 copy for a content read failure. Forbidden has its own sentence; others use the shared messages. */
export function contentErrorMessage(code: string): string {
  return code === "forbidden" ? "Only administrators can read call content." : adminErrorMessage(code);
}

/** The field message for a rejected reason, or null when the reason is valid or still empty. */
export function reasonMessageFor(raw: string): string | null {
  const problem = reasonProblem(raw);
  if (problem === null || raw === "") return null;
  return problem === "control"
    ? "Remove line breaks and control characters from the reason."
    : `Enter a reason of ${REASON_MIN_CHARS} to ${REASON_MAX_CHARS} characters.`;
}

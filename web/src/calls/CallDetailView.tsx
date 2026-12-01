// Call detail stub. Transcript, recording and timeline belong to issue #85 and
// are deliberately not shown here.

import { useEffect, useState } from "react";
import { CallsApiError, getCall, type Call } from "./api";
import { OutcomeBadge, TechnicalStatusBadge } from "./CallStatus";
import { costLabel, durationLabel, formatTimestamp, technicalStatusLabel } from "./format";
import { AppLink } from "../shell/AppLink";
import { callsPath } from "../shell/routes";

export interface CallDetailViewProps {
  readonly callId: string;
}

type DetailState =
  | { readonly kind: "loading" }
  | { readonly kind: "not-found" }
  | { readonly kind: "error"; readonly message: string }
  | { readonly kind: "ready"; readonly call: Call };

const errorMessages: Record<string, string> = {
  network: "The server could not be reached. Check your connection and try again.",
  unauthenticated: "Your session has ended. Sign in again.",
  internal: "Something went wrong. Try again.",
};

export function CallDetailView({ callId }: CallDetailViewProps) {
  const [state, setState] = useState<DetailState>({ kind: "loading" });
  const [retryKey, setRetryKey] = useState(0);

  // Each call id mounts a fresh view (see AppShell), so loading is the initial
  // state. Retry resets it in its handler, not in the effect body.
  useEffect(() => {
    const controller = new AbortController();
    getCall(callId, controller.signal)
      .then((call) => setState({ kind: "ready", call }))
      .catch((caught: unknown) => {
        if (controller.signal.aborted) return;
        if (caught instanceof CallsApiError && caught.code === "not_found") {
          // Another user's call and a missing call look the same on purpose.
          setState({ kind: "not-found" });
          return;
        }
        const code = caught instanceof CallsApiError ? caught.code : "internal";
        setState({ kind: "error", message: errorMessages[code] ?? errorMessages.internal });
      });
    return () => controller.abort();
  }, [callId, retryKey]);

  return (
    <div className="ch-call-detail">
      <p className="ch-back">
        <AppLink href={callsPath()}>Back to calls</AppLink>
      </p>

      {state.kind === "loading" ? <p className="ch-muted" aria-busy="true" role="status">Loading call…</p> : null}

      {state.kind === "not-found" ? (
        <div className="ch-empty">
          <p>Call not found.</p>
          <p className="ch-muted">It may have been removed, or the link is not for one of your calls.</p>
        </div>
      ) : null}

      {state.kind === "error" ? (
        <div className="ch-error" role="alert">
          <p>{state.message}</p>
          <button
            type="button"
            onClick={() => {
              setState({ kind: "loading" });
              setRetryKey((key) => key + 1);
            }}
          >
            Retry
          </button>
        </div>
      ) : null}

      {state.kind === "ready" ? <CallFacts call={state.call} /> : null}
    </div>
  );
}

function CallFacts({ call }: { readonly call: Call }) {
  const created = formatTimestamp(call.created_at);
  const answered = formatTimestamp(call.answered_at);
  const ended = formatTimestamp(call.ended_at);
  const reason = call.details.outcome_reason_code;

  return (
    <section aria-label="Call facts" className="ch-panel">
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
          </dd>
        </div>
        <div>
          <dt>Task outcome</dt>
          <dd>
            <OutcomeBadge outcome={call.task_outcome} />
            {reason ? <span className="ch-muted ch-inline-note"> Reason: <code>{reason}</code></span> : null}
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

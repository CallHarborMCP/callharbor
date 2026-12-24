// Call detail page. The call record is required for the page to render. Brief,
// timeline, transcript and recording each load on their own, so one failing
// section shows its own error and Retry, and the rest of the page still works.

import { useCallback, useEffect, useRef, useState } from "react";
import { CallsApiError, type Call } from "./api";
import { CallFacts } from "./CallFacts";
import { BriefPanel } from "./BriefPanel";
import { OutcomePanel } from "./OutcomePanel";
import { EventTimeline } from "./EventTimeline";
import { TranscriptPanel } from "./TranscriptPanel";
import { RecordingPlayer } from "./RecordingPlayer";
import { TechnicalDetails } from "./TechnicalDetails";
import type { CallBrief, TranscriptPage } from "./detailApi";
import { CallDetailSourceProvider } from "./CallDetailSource";
import { useCallDetailSource } from "./callDetailContext";
import type { CallDetailSource } from "./callDetailSources";
import { sectionErrorMessage, usePagedSection, useSectionLoad, type SectionState } from "./sectionHooks";
import { AppLink } from "../shell/AppLink";

export interface CallDetailViewProps {
  readonly callId: string;
  /** Where the sections read their data. Defaults to the owner source. */
  readonly source?: CallDetailSource;
}

type DetailState =
  | { readonly kind: "loading" }
  | { readonly kind: "not-found" }
  | { readonly kind: "error"; readonly message: string }
  | { readonly kind: "ready"; readonly call: Call };

export function CallDetailView({ callId, source }: CallDetailViewProps) {
  const [state, setState] = useState<DetailState>({ kind: "loading" });
  const [retryKey, setRetryKey] = useState(0);
  const inherited = useCallDetailSource();
  const active = source ?? inherited;

  // Each call id mounts a fresh view (see AppShell), so loading is the initial
  // state. Retry resets it in its handler, not in the effect body.
  useEffect(() => {
    const controller = new AbortController();
    active
      .getCall(callId, controller.signal)
      .then((call) => setState({ kind: "ready", call }))
      .catch((caught: unknown) => {
        if (controller.signal.aborted) return;
        if (caught instanceof CallsApiError && caught.code === "not_found") {
          // Another user's call and a missing call look the same on purpose.
          setState({ kind: "not-found" });
          return;
        }
        const code = caught instanceof CallsApiError ? caught.code : "internal";
        setState({ kind: "error", message: sectionErrorMessage(code) });
      });
    return () => controller.abort();
  }, [active, callId, retryKey]);

  return (
    <CallDetailSourceProvider source={active}>
    <div className="ch-call-detail">
      <p className="ch-back">
        <AppLink href={active.back.href}>{active.back.label}</AppLink>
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

      {state.kind === "ready" ? <CallBody call={state.call} /> : null}
    </div>
    </CallDetailSourceProvider>
  );
}

function CallBody({ call }: { readonly call: Call }) {
  const source = useCallDetailSource();
  const brief = useSectionLoad<CallBrief>(call.call_id, (signal) => source.getCallBrief(call.call_id, signal));
  const briefState: SectionState<CallBrief> = brief.state;
  // Lifted here so the Outcome section can explain an evidence link to a turn that is not loaded yet.
  const transcript = usePagedSection(
    call.call_id,
    (cursor, signal) => source.getTranscript(call.call_id, cursor, signal),
    (page: TranscriptPage) => page.next_cursor,
  );

  // The recording player reports whether audio can play, and the transcript then
  // offers seeking. The audio element is reached through a ref owned here.
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const [playable, setPlayable] = useState(false);
  const onPlayableChange = useCallback((value: boolean) => setPlayable(value), []);
  const seek = useCallback((seconds: number) => {
    const audio = audioRef.current;
    if (!audio) return;
    audio.currentTime = seconds;
    // Autoplay can be refused. The seek still applies, and the user can press play.
    const playing = audio.play() as Promise<void> | undefined;
    playing?.catch(() => undefined);
  }, []);

  const criteria = briefState.kind === "ready" && briefState.value.brief !== null ? briefState.value.brief.success_criteria : null;

  // Primary reading order: who and what, the outcome, then the recording beside the conversation.
  // Brief, timeline and technical details are secondary and collapsed, so the page stays short.
  return (
    <div className="ch-detail-layout">
      <div className="ch-detail-main">
        <CallFacts call={call} brief={briefState} />
        <OutcomePanel call={call} criteria={criteria} transcript={transcript.state} />
        <RecordingPlayer
          callId={call.call_id}
          recordEffective={call.details.record_effective}
          onPlayableChange={onPlayableChange}
          audioRef={audioRef}
        />
        <TranscriptPanel transcript={transcript} canSeek={playable} onSeek={seek} />
      </div>
      <aside className="ch-detail-side" aria-label="More about this call">
        <BriefPanel state={briefState} onRetry={brief.retry} />
        <EventTimeline callId={call.call_id} />
        <TechnicalDetails call={call} brief={briefState} />
      </aside>
    </div>
  );
}

// Timed transcript. Turns keep their server text in full, with uncertainty shown
// as text (fidelity notes, estimated times, partial badges) and not by colour
// alone. When a recording can play, a turn's start time seeks the player.

import type { Fidelity, TranscriptPage, TranscriptTurn } from "./detailApi";
import { useCallDetailSource } from "./callDetailContext";
import { clock, fidelityLabel, fidelityNeedsNote, flagLabel } from "./detailFormat";
import { SectionError } from "./SectionError";
import { ownValue } from "../lib/ownKey";
import { sectionErrorMessage, usePagedSection } from "./sectionHooks";

export interface TranscriptPanelProps {
  readonly callId: string;
  /** True when the recording player is available, so start times can seek it. */
  readonly canSeek: boolean;
  readonly onSeek: (seconds: number) => void;
}

const SPEAKER_LABELS: Readonly<Record<string, string>> = {
  assistant: "Assistant",
  callee: "Recipient",
  system: "System",
};

export function TranscriptPanel({ callId, canSeek, onSeek }: TranscriptPanelProps) {
  const source = useCallDetailSource();
  const paged = usePagedSection(callId, (cursor, signal) => source.getTranscript(callId, cursor, signal), (page: TranscriptPage) => page.next_cursor);
  const { state } = paged;

  return (
    <section aria-labelledby="transcript-heading" className="ch-panel ch-detail-section">
      <h2 id="transcript-heading">Transcript</h2>
      {state.kind === "loading" ? <p className="ch-muted" role="status">Loading transcript…</p> : null}
      {state.kind === "error" ? <SectionError message={sectionErrorMessage(state.code)} onRetry={paged.retry} /> : null}
      {state.kind === "ready" ? (
        <TranscriptBody
          pages={state.pages}
          nextCursor={state.nextCursor}
          loadingMore={state.loadingMore}
          moreError={state.moreError}
          onLoadMore={paged.loadMore}
          canSeek={canSeek}
          onSeek={onSeek}
        />
      ) : null}
    </section>
  );
}

interface TranscriptBodyProps {
  readonly pages: readonly TranscriptPage[];
  readonly nextCursor: string;
  readonly loadingMore: boolean;
  readonly moreError: string | null;
  readonly onLoadMore: () => void;
  readonly canSeek: boolean;
  readonly onSeek: (seconds: number) => void;
}

function TranscriptBody({ pages, nextCursor, loadingMore, moreError, onLoadMore, canSeek, onSeek }: TranscriptBodyProps) {
  const first = pages[0];
  const turns = pages.flatMap((page) => page.turns);
  const finalized = first?.finalized ?? false;
  // Flags are whole-call values. The last page carries the complete set.
  const flags = pages.length > 0 ? pages[pages.length - 1].quality_flags : [];

  return (
    <>
      {!finalized ? (
        <p className="ch-banner" role="note">
          Transcript in progress. Turns can still change until the call has finished.
        </p>
      ) : null}
      {flags.length > 0 ? (
        <div className="ch-banner ch-banner--flags" role="note">
          <p>Transcript notes for this call:</p>
          <ul>
            {flags.map((flag) => (
              <li key={flag}>
                {flagLabel(flag)} <code>{flag}</code>
              </li>
            ))}
          </ul>
        </div>
      ) : null}

      {turns.length === 0 && nextCursor === "" ? (
        <p className="ch-muted">No transcript was recorded for this call.</p>
      ) : (
        <ol className="ch-turns">
          {turns.map((turn) => (
            <TurnItem key={turn.seq} turn={turn} canSeek={canSeek} onSeek={onSeek} />
          ))}
        </ol>
      )}

      {moreError !== null ? <SectionError message={sectionErrorMessage(moreError)} onRetry={onLoadMore} /> : null}
      {nextCursor !== "" ? (
        <div className="ch-load-more">
          <button type="button" onClick={onLoadMore} disabled={loadingMore} aria-describedby="transcript-more-status">
            {loadingMore ? "Loading…" : "Load more turns"}
          </button>
          <span id="transcript-more-status" className="sr-only" role="status">
            {loadingMore ? "Loading more turns" : ""}
          </span>
        </div>
      ) : null}
    </>
  );
}

function TurnItem({ turn, canSeek, onSeek }: { readonly turn: TranscriptTurn; readonly canSeek: boolean; readonly onSeek: (seconds: number) => void }) {
  const speaker = ownValue(SPEAKER_LABELS, turn.speaker) ?? "Speaker";
  const start = clock(turn.started_ms);
  const end = turn.ended_ms !== null ? clock(turn.ended_ms) : null;
  const range = end !== null ? `${start}–${end}` : start;
  const id = `turn-${turn.seq}`;
  return (
    <li id={id} tabIndex={-1} className="ch-turn">
      <div className="ch-turn-head">
        <span className="ch-turn-speaker">{speaker}</span>
        {canSeek ? (
          <button
            type="button"
            className="ch-seek"
            onClick={() => onSeek(turn.started_ms / 1000)}
            aria-label={`Play recording from ${start}, ${speaker.toLowerCase()} turn ${turn.seq}`}
          >
            {start}
          </button>
        ) : null}
        <span className="ch-turn-time">{canSeek ? (end !== null ? `–${end}` : "") : range}</span>
        {turn.finality === "partial" ? <span className="ch-badge ch-badge--partial">Partial</span> : null}
      </div>
      <p className="ch-turn-text">{turn.text}</p>
      <TurnNotes turn={turn} />
    </li>
  );
}

function TurnNotes({ turn }: { readonly turn: TranscriptTurn }) {
  const uncertain = fidelityNeedsNote(turn.fidelity);
  return (
    <div className="ch-turn-notes">
      <p className="ch-turn-note">
        {uncertain ? (
          <>
            <span className="ch-fidelity">{fidelityLabel(turn.fidelity)}</span>
            <span className="ch-muted"> — {ownValue(FIDELITY_EXPLANATION, turn.fidelity) ?? FIDELITY_EXPLANATION.unavailable}</span>
          </>
        ) : (
          <span className="ch-muted">Played</span>
        )}
      </p>
      {turn.played_ms !== null ? <PlayedTime ms={turn.played_ms} estimate={turn.played_is_estimate} /> : null}
      {turn.quality_flags.length > 0 ? (
        <ul className="ch-turn-flags" aria-label="Turn notes">
          {turn.quality_flags.map((flag) => (
            <li key={flag}>{flagLabel(flag)}</li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}

/** A short sentence after the fidelity label. The label already says what happened. */
const FIDELITY_EXPLANATION: Readonly<Record<Fidelity, string>> = {
  played: "heard as written",
  interrupted_text_includes_unplayed: "the text was cut off, and some of it was never heard",
  playout_unconfirmed: "playback could not be confirmed",
  not_played: "the text was generated but never played",
  provider_asr_approximate: "the words were recognised automatically and may not be exact",
  unavailable: "no record of what was played",
};

function PlayedTime({ ms, estimate }: { readonly ms: number; readonly estimate: boolean }) {
  return estimate ? (
    <p className="ch-turn-note ch-muted">
      Played time estimated: {clock(ms)}
    </p>
  ) : (
    <p className="ch-turn-note ch-muted">Played to {clock(ms)}</p>
  );
}

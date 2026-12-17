// Recording section. Metadata decides what is shown: nothing is requested when
// recording was off, a player when audio is complete or partial, a note while the
// recording is in progress, and a clear message when none is available. The
// audio element belongs to the parent through audioRef, so transcript times can seek it.

import { useEffect, useState, type ReactNode, type RefObject } from "react";
import { CallsApiError } from "./api";
import type { RecordingMetadata } from "./detailApi";
import { useCallDetailSource } from "./callDetailContext";
import type { CallDetailSource } from "./callDetailSources";
import { channelNote, clock, flagLabel, isPlayable, recordingStatusLabel, sizeLabel } from "./detailFormat";
import { SectionError } from "./SectionError";
import { errorCodeOf, sectionErrorMessage } from "./sectionHooks";

export interface RecordingPlayerProps {
  readonly callId: string;
  /** False when recording was off for the call. Nothing is requested then. */
  readonly recordEffective: boolean;
  /** Reports whether the audio can play, so the transcript can offer seeking. */
  readonly onPlayableChange: (playable: boolean) => void;
  readonly audioRef: RefObject<HTMLAudioElement | null>;
}

type Loaded =
  | { readonly kind: "ready"; readonly recording: RecordingMetadata }
  | { readonly kind: "none"; readonly message: string }
  | { readonly kind: "error"; readonly code: string };

export function RecordingPlayer({ callId, recordEffective, onPlayableChange, audioRef }: RecordingPlayerProps) {
  // null means the metadata request is in flight.
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const [attempt, setAttempt] = useState(0);
  const source = useCallDetailSource();

  useEffect(() => {
    if (!recordEffective) return;
    const controller = new AbortController();
    source
      .getRecording(callId, controller.signal)
      .then((recording) => {
        if (controller.signal.aborted) return;
        setLoaded({ kind: "ready", recording });
        onPlayableChange(isPlayable(recording));
      })
      .catch((caught: unknown) => {
        if (controller.signal.aborted) return;
        onPlayableChange(false);
        if (caught instanceof CallsApiError && caught.code === "not_found") {
          setLoaded({ kind: "none", message: "No recording is available for this call." });
        } else if (caught instanceof CallsApiError && caught.code === "unavailable") {
          setLoaded({ kind: "none", message: "Recordings are not available on this server." });
        } else {
          setLoaded({ kind: "error", code: errorCodeOf(caught) });
        }
      });
    return () => controller.abort();
  }, [callId, recordEffective, attempt, onPlayableChange, source]);

  function retry() {
    setLoaded(null);
    setAttempt((count) => count + 1);
  }

  let body: ReactNode;
  if (!recordEffective) {
    body = <p className="ch-muted">Recording was off for this call.</p>;
  } else if (loaded === null) {
    body = <p className="ch-muted" role="status">Loading recording…</p>;
  } else if (loaded.kind === "error") {
    body = <SectionError message={sectionErrorMessage(loaded.code)} onRetry={retry} />;
  } else if (loaded.kind === "none") {
    body = <p className="ch-muted">{loaded.message}</p>;
  } else {
    body = <RecordingBody recording={loaded.recording} audioRef={audioRef} source={source} />;
  }

  return (
    <section aria-labelledby="recording-heading" className="ch-panel ch-detail-section">
      <h2 id="recording-heading">Recording</h2>
      {body}
    </section>
  );
}

function RecordingBody({
  recording,
  audioRef,
  source,
}: {
  readonly recording: RecordingMetadata;
  readonly audioRef: RefObject<HTMLAudioElement | null>;
  readonly source: CallDetailSource;
}) {
  if (recording.status === "recording") {
    return <p className="ch-muted">Recording in progress. It can be played once the call has finished.</p>;
  }
  if (recording.status === "failed" || recording.status === "deleted") {
    return <p className="ch-muted">No recording is available for this call.</p>;
  }
  if (!isPlayable(recording)) {
    return <p className="ch-muted">No audio was saved for this call.</p>;
  }
  return (
    <div className="ch-recording">
      {recording.status === "partial" ? (
        <div className="ch-banner ch-banner--flags" role="note">
          <p>
            <strong>Partial recording.</strong> Parts of the call may be missing, or may differ from what was heard.
          </p>
          {recording.quality_flags.length > 0 ? (
            <>
              <ul>
                {recording.quality_flags.map((flag) => (
                  <li key={flag}>{flagLabel(flag)}</li>
                ))}
              </ul>
              <details className="ch-event-technical">
                <summary>Technical codes</summary>
                <ul className="ch-code-list">
                  {recording.quality_flags.map((flag) => (
                    <li key={flag}>
                      <code>{flag}</code>
                    </li>
                  ))}
                </ul>
              </details>
            </>
          ) : null}
        </div>
      ) : null}
      <dl className="ch-facts ch-recording-facts">
        <div>
          <dt>Status</dt>
          <dd>{recordingStatusLabel(recording.status)}</dd>
        </div>
        <div>
          <dt>Duration</dt>
          <dd>{clock(recording.duration_ms)}</dd>
        </div>
        <div>
          <dt>Size</dt>
          <dd>{sizeLabel(recording.byte_count)}</dd>
        </div>
      </dl>
      <audio
        ref={audioRef}
        controls
        preload="metadata"
        src={source.audioUrl(recording)}
        aria-label="Call recording"
        aria-describedby="recording-channels"
        className="ch-audio"
      >
        Your browser cannot play this recording. Use the download link instead.
      </audio>
      <p id="recording-channels" className="ch-muted ch-hint">
        {channelNote(recording.channel_layout)}
      </p>
      <p className="ch-recording-download">
        <a href={source.downloadUrl(recording)} download>
          Download recording
        </a>
      </p>
    </div>
  );
}

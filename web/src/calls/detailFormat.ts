// Pure wording and time helpers for the call detail sections. Nothing here reads
// the DOM or the clock. Unknown kinds, codes and flags fall back to readable text
// built from the raw value, so new server values are never hidden.

import type { Fidelity, RecordingChannel, RecordingStatus } from "./detailApi";

const EVENT_LABELS: Readonly<Record<string, string>> = {
  "call.queued": "Call queued",
  "call.initiating": "Starting the call",
  "call.dial_accepted": "Dial accepted by the carrier",
  ringing: "Ringing the recipient",
  answered: "Recipient answered",
  hangup: "Call hung up",
  "call.ending": "Ending the call",
  "call.failed": "Call failed",
  "call.reconciled": "Call state reconciled",
  "call.cost": "Cost recorded",
  "transcript.started": "Transcript started",
  "transcript.finalized": "Transcript finalized",
  "assessment.reported": "Assistant reported the task result",
  "media.barge_in_cut": "Recipient interrupted the assistant",
  "provider.error": "Voice provider error",
  "provider.event": "Voice provider event",
  "provider.response_done": "Voice provider finished a response",
  "provider.caller_transcript_failed": "Recipient speech could not be transcribed",
};

/** Looks up a server-supplied key in a label table. Inherited keys such as "constructor" are not labels. */
function ownLabel(labels: Readonly<Record<string, string>>, key: string): string | undefined {
  return Object.hasOwn(labels, key) ? labels[key] : undefined;
}

/** Human label for a known event kind, or a generic label built from the kind. */
export function eventLabel(kind: string): string {
  const known = ownLabel(EVENT_LABELS, kind);
  if (known) return known;
  const words = kind.replace(/[._]+/g, " ").trim();
  return words === "" ? "Event" : words.charAt(0).toUpperCase() + words.slice(1);
}

/**
 * True when an event should be visibly flagged as a problem. Each signal is
 * also shown as text by the caller, so this never drives meaning on its own.
 */
export function isProblemEvent(event: { readonly kind: string; readonly state: string | null; readonly reason_code: string | null }): boolean {
  if (event.state === "failed") return true;
  if (event.kind.includes("error") || event.kind.includes("failed")) return true;
  const reason = event.reason_code ?? "";
  return reason !== "" && !NORMAL_END_REASONS.has(reason);
}

/** Reasons that end a call as expected. Any other reason code is flagged. */
const NORMAL_END_REASONS: ReadonlySet<string> = new Set(["hangup", "hangup_requested", "local_hangup"]);

const REASON_LABELS: Readonly<Record<string, string>> = {
  alternative_accepted: "An alternative was accepted",
  callee_refused: "The recipient refused",
  callee_unable: "The recipient was unable to help",
  voicemail: "Voicemail",
  wrong_party: "Wrong person or number",
  no_answer: "No answer",
  busy: "Line busy",
  rejected: "Call rejected",
  canceled: "Call canceled",
  hangup: "Call ended normally",
  time_limit: "Time limit reached",
  local_hangup: "Ended by CallHarbor",
  voicemail_reported: "The voice model reported voicemail",
  media_failed: "Audio stream failed",
  unknown: "Unknown cause",
  call_failed: "Call failed",
  criteria_unmet: "Success criteria not met",
  partially_fulfilled: "Only part of the goal was met",
  transcript_incomplete: "The transcript was incomplete",
  transcript_unavailable: "No transcript was available",
  evidence_missing: "No evidence supported the result",
  assessment_missing: "No assessment was reported",
  assessment_invalid: "The assessment was invalid",
  assessment_conflicting: "The assessment conflicted with the call record",
  assessment_contradictory: "The assessment contradicted the evidence",
  assessment_unsupported: "The assessment type is not supported",
  constraint_violated: "A constraint was violated",
  constraint_unreported: "A constraint was not reported",
  evaluation_bound_exceeded: "The call was too large to evaluate",
  evaluation_input_invalid: "The evaluation input was invalid",
};

/** Human sentence for a reason code. The raw code is always shown beside it by the caller. */
export function reasonLabel(code: string): string {
  return ownLabel(REASON_LABELS, code) ?? "Reason recorded";
}

const FIDELITY_LABELS: Readonly<Record<Fidelity, string>> = {
  played: "Played",
  interrupted_text_includes_unplayed: "Includes text that was not played",
  playout_unconfirmed: "Playout unconfirmed",
  not_played: "Not played",
  provider_asr_approximate: "Approximate (speech recognition)",
  unavailable: "Provenance unavailable",
};

/** Label for a turn's fidelity. Unknown future values are shown as "Provenance unavailable". */
export function fidelityLabel(fidelity: string): string {
  return isFidelity(fidelity) ? FIDELITY_LABELS[fidelity] : FIDELITY_LABELS.unavailable;
}

/** Only "played" is free of an uncertainty note. Every other fidelity is shown as text. */
export function fidelityNeedsNote(fidelity: string): boolean {
  return fidelity !== "played";
}

function isFidelity(value: string): value is Fidelity {
  return Object.prototype.hasOwnProperty.call(FIDELITY_LABELS, value);
}

const FLAG_LABELS: Readonly<Record<string, string>> = {
  caller_gap_filled: "Gaps in the recipient's audio were filled",
  caller_frames_dropped: "Some of the recipient's audio was dropped",
  agent_playout_estimated: "The assistant's playback time is estimated",
  agent_interrupted: "The assistant was interrupted",
  agent_playout_unconfirmed: "The assistant's playback could not be confirmed",
  write_failed: "Part of the recording could not be written",
  backpressure: "The system was overloaded for part of the call",
  recovered_after_restart: "Recovered after a restart",
  agent_overlap_dropped: "Overlapping assistant audio was dropped",
  stream_reconnected_not_recorded: "The audio stream reconnected; a gap was not recorded",
  recording_damaged: "The recording is damaged",
  caller_transcript_unavailable: "Recipient speech was not available",
  two_party_incomplete: "The conversation is incomplete on one side",
  agent_text_includes_unplayed: "Assistant text includes words that were not played",
  playout_unconfirmed: "Playback could not be confirmed",
  agent_text_not_played: "Assistant text was not played",
  agent_transcript_missing: "Assistant transcript is missing",
  events_dropped: "Some events were dropped",
  turns_grouped_locally: "Turns were grouped locally",
  timing_local_receive: "Timing is from when CallHarbor received the event",
  provider_turn_incomplete: "The provider did not finish this turn",
  out_of_order_fragments: "Fragments arrived out of order",
  corrected: "Corrected by a later revision",
  unexpected_caller_transcription_ignored: "Unexpected recipient transcription was ignored",
  text_truncated: "Text was truncated by the source",
  playout_attribution_local: "Playback was attributed locally",
  playout_updated: "Playback time was updated",
  provider_id_invalid: "Provider identifier was invalid",
  caller_transcript_pending: "Recipient speech is still being transcribed",
  caller_text_model_derived: "Recipient text was derived from the voice model",
  caller_transcript_failed: "Recipient speech could not be transcribed",
  caller_transcript_unresolved: "Recipient speech could not be matched",
  caller_text_empty: "Recipient speech was empty",
};

const CALLER_TURN_CAUSE = /^caller_turn:([1-9][0-9]*)$/;

/**
 * Readable label for a cause reference: "Recipient started speaking" for the
 * provider speech start, "Recipient turn N" for a local caller turn. Any other
 * value is returned unchanged, so the server's raw text is never hidden.
 */
export function causeLabel(cause: string): string {
  if (cause === "provider_speech_start") return "Recipient started speaking";
  const turn = CALLER_TURN_CAUSE.exec(cause);
  if (turn) return `Recipient turn ${turn[1]}`;
  return cause;
}

/** Readable sentence for a quality flag. Unknown flags keep their raw text, so nothing is hidden. */
export function flagLabel(flag: string): string {
  return ownLabel(FLAG_LABELS, flag) ?? flag.replace(/_/g, " ");
}

const RECORDING_FLAG_SET: ReadonlySet<string> = new Set(Object.keys(FLAG_LABELS));

/** True when a flag is one the recording or transcript writers define. */
export function isKnownFlag(flag: string): boolean {
  return RECORDING_FLAG_SET.has(flag);
}

const RECORDING_STATUS_LABELS: Readonly<Record<RecordingStatus, string>> = {
  recording: "Recording in progress",
  complete: "Complete",
  partial: "Partial",
  failed: "Failed",
  deleted: "Deleted",
};

export function recordingStatusLabel(status: RecordingStatus): string {
  return RECORDING_STATUS_LABELS[status];
}

const CHANNEL_NAMES: Readonly<Record<RecordingChannel, string>> = {
  remote_party: "recipient",
  agent: "assistant",
};

/** "Left channel: recipient · Right channel: assistant", from the server's layout order. */
export function channelNote(layout: readonly RecordingChannel[]): string {
  const left = CHANNEL_NAMES[layout[0] ?? "remote_party"];
  const right = CHANNEL_NAMES[layout[1] ?? "agent"];
  return `Left channel: ${left} · Right channel: ${right}`;
}

/** Transcript and recording time as m:ss. Negative or non-finite input reads as 0:00. */
export function clock(ms: number): string {
  const total = Number.isFinite(ms) && ms > 0 ? Math.floor(ms / 1000) : 0;
  const minutes = Math.floor(total / 60);
  const seconds = total % 60;
  return `${minutes}:${String(seconds).padStart(2, "0")}`;
}

/** Seconds for the audio element's currentTime, from a turn's started_ms. */
export function seekSeconds(startedMs: number): number {
  return Number.isFinite(startedMs) && startedMs > 0 ? startedMs / 1000 : 0;
}

/** Whether a recording can play: complete or partial, with audio written. */
export function isPlayable(recording: { readonly status: RecordingStatus; readonly byte_count: number }): boolean {
  return (recording.status === "complete" || recording.status === "partial") && recording.byte_count > 0;
}

/** The Download link target: the server's authenticated download_path with ?download=1. */
export function downloadHref(downloadPath: string): string {
  return `${downloadPath}${downloadPath.includes("?") ? "&" : "?"}download=1`;
}

/** Byte count as a short human size, such as "412 KB". */
export function sizeLabel(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

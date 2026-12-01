// Typed client and runtime guards for the call detail sections: brief, events,
// transcript and recording metadata. Shapes mirror api/openapi.json. Each guard
// accepts only what the server documents; unknown enum values are kept as
// strings where the contract says clients must tolerate them.

import { getJSON } from "./api";

export type Speaker = "assistant" | "callee" | "system";
export type Finality = "partial" | "final";
export type Fidelity =
  | "played"
  | "interrupted_text_includes_unplayed"
  | "playout_unconfirmed"
  | "not_played"
  | "provider_asr_approximate"
  | "unavailable";

export interface Brief {
  readonly recipient: string;
  readonly language: string;
  readonly objective: string;
  readonly context: string;
  readonly instructions: string;
  readonly constraints: readonly string[];
  readonly fallbacks: readonly string[];
  readonly success_criteria: readonly string[];
}

export interface CallBrief {
  readonly call_id: string;
  /** False when the brief was purged by retention. The call still exists. */
  readonly available: boolean;
  readonly version: number | null;
  readonly sha256: string | null;
  readonly brief: Brief | null;
}

export interface CallEventDetail {
  readonly code?: string;
  readonly reason?: string;
  readonly status?: string;
  readonly audible?: boolean;
  readonly played_ms?: number;
  readonly sent_ms?: number;
  readonly caused_by?: string;
  readonly turn_seq?: number;
  readonly quality_flags?: readonly string[];
  readonly invalid?: boolean;
}

export interface CallEvent {
  readonly seq: number;
  readonly kind: string;
  readonly state: string | null;
  readonly reason_code: string | null;
  readonly provider: string | null;
  readonly correlation_id: string | null;
  readonly occurred_at: string;
  readonly detail: CallEventDetail;
}

export interface CallEventsPage {
  readonly call_id: string;
  readonly events: readonly CallEvent[];
  /** Empty on the last page. */
  readonly next_cursor: string;
}

export interface TranscriptTurn {
  readonly seq: number;
  readonly revision: number;
  readonly speaker: Speaker;
  readonly finality: Finality;
  readonly started_ms: number;
  readonly ended_ms: number | null;
  readonly text: string;
  readonly fidelity: Fidelity;
  readonly timing_source: "provider" | "local_receive";
  readonly played_ms: number | null;
  readonly played_is_estimate: boolean;
  readonly quality_flags: readonly string[];
}

export interface TranscriptPage {
  readonly call_id: string;
  readonly turns: readonly TranscriptTurn[];
  /** Sorted, deduplicated flags for the whole call. Unknown values are shown as text. */
  readonly quality_flags: readonly string[];
  readonly finalized: boolean;
  /** Empty on the last page. */
  readonly next_cursor: string;
}

export type RecordingStatus = "recording" | "complete" | "partial" | "failed" | "deleted";
export type RecordingChannel = "remote_party" | "agent";

export interface RecordingMetadata {
  readonly call_id: string;
  readonly status: RecordingStatus;
  readonly content_type: "audio/wav";
  readonly duration_ms: number;
  readonly byte_count: number;
  readonly download_path: string;
  readonly sample_rate: number;
  readonly channels: 2;
  readonly channel_layout: readonly RecordingChannel[];
  readonly quality_flags: readonly string[];
  readonly partial: boolean;
  readonly created_at: string;
  readonly finalized_at: string | null;
}

/** GET /api/v1/calls/{id}/brief. */
export function getCallBrief(id: string, signal?: AbortSignal): Promise<CallBrief> {
  return getJSON(`/api/v1/calls/${encodeURIComponent(id)}/brief`, isCallBrief, signal);
}

/** GET /api/v1/calls/{id}/events. Omit cursor for the first page. */
export function getCallEvents(id: string, cursor?: string, signal?: AbortSignal): Promise<CallEventsPage> {
  return getJSON(`/api/v1/calls/${encodeURIComponent(id)}/events${cursorQuery(cursor)}`, isCallEventsPage, signal);
}

/** GET /api/v1/calls/{id}/transcript. Omit cursor for the first page. */
export function getTranscript(id: string, cursor?: string, signal?: AbortSignal): Promise<TranscriptPage> {
  return getJSON(`/api/v1/calls/${encodeURIComponent(id)}/transcript${cursorQuery(cursor)}`, isTranscriptPage, signal);
}

/** GET /api/v1/calls/{id}/recording. 404 means no usable recording; 503 means recordings are off on the server. */
export function getRecording(id: string, signal?: AbortSignal): Promise<RecordingMetadata> {
  return getJSON(`/api/v1/calls/${encodeURIComponent(id)}/recording`, isRecordingMetadata, signal);
}

function cursorQuery(cursor: string | undefined): string {
  return cursor ? `?cursor=${encodeURIComponent(cursor)}` : "";
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isStringArray(value: unknown): value is string[] {
  return Array.isArray(value) && value.every((item) => typeof item === "string");
}

function isNullableString(value: unknown): value is string | null {
  return value === null || typeof value === "string";
}

function isNullableNumber(value: unknown): value is number | null {
  return value === null || typeof value === "number";
}

const SPEAKERS: readonly string[] = ["assistant", "callee", "system"];
const FINALITIES: readonly string[] = ["partial", "final"];
const RECORDING_STATUSES: readonly string[] = ["recording", "complete", "partial", "failed", "deleted"];

export function isBrief(value: unknown): value is Brief {
  return (
    isRecord(value) &&
    typeof value.recipient === "string" &&
    typeof value.language === "string" &&
    typeof value.objective === "string" &&
    typeof value.context === "string" &&
    typeof value.instructions === "string" &&
    isStringArray(value.constraints) &&
    isStringArray(value.fallbacks) &&
    isStringArray(value.success_criteria)
  );
}

export function isCallBrief(value: unknown): value is CallBrief {
  return (
    isRecord(value) &&
    typeof value.call_id === "string" &&
    typeof value.available === "boolean" &&
    (value.version === null || typeof value.version === "number") &&
    isNullableString(value.sha256) &&
    (value.brief === null || isBrief(value.brief))
  );
}

export function isCallEvent(value: unknown): value is CallEvent {
  return (
    isRecord(value) &&
    typeof value.seq === "number" &&
    typeof value.kind === "string" &&
    isNullableString(value.state) &&
    isNullableString(value.reason_code) &&
    isNullableString(value.provider) &&
    isNullableString(value.correlation_id) &&
    typeof value.occurred_at === "string" &&
    isRecord(value.detail)
  );
}

export function isCallEventsPage(value: unknown): value is CallEventsPage {
  return (
    isRecord(value) &&
    typeof value.call_id === "string" &&
    Array.isArray(value.events) &&
    value.events.every(isCallEvent) &&
    typeof value.next_cursor === "string"
  );
}

export function isTranscriptTurn(value: unknown): value is TranscriptTurn {
  return (
    isRecord(value) &&
    typeof value.seq === "number" &&
    typeof value.revision === "number" &&
    typeof value.speaker === "string" &&
    SPEAKERS.includes(value.speaker) &&
    typeof value.finality === "string" &&
    FINALITIES.includes(value.finality) &&
    typeof value.started_ms === "number" &&
    isNullableNumber(value.ended_ms) &&
    typeof value.text === "string" &&
    typeof value.fidelity === "string" &&
    isNullableNumber(value.played_ms) &&
    typeof value.played_is_estimate === "boolean" &&
    isStringArray(value.quality_flags)
  );
}

export function isTranscriptPage(value: unknown): value is TranscriptPage {
  return (
    isRecord(value) &&
    typeof value.call_id === "string" &&
    Array.isArray(value.turns) &&
    value.turns.every(isTranscriptTurn) &&
    isStringArray(value.quality_flags) &&
    typeof value.finalized === "boolean" &&
    typeof value.next_cursor === "string"
  );
}

export function isRecordingMetadata(value: unknown): value is RecordingMetadata {
  return (
    isRecord(value) &&
    typeof value.call_id === "string" &&
    typeof value.status === "string" &&
    RECORDING_STATUSES.includes(value.status) &&
    typeof value.duration_ms === "number" &&
    typeof value.byte_count === "number" &&
    typeof value.download_path === "string" &&
    typeof value.sample_rate === "number" &&
    isStringArray(value.channel_layout) &&
    isStringArray(value.quality_flags) &&
    typeof value.partial === "boolean" &&
    typeof value.created_at === "string" &&
    isNullableString(value.finalized_at)
  );
}

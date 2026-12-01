// Test-only builders for call detail responses. Each builder returns a valid
// server-shaped payload and takes overrides, so a test states only what it cares about.

import type { Call } from "./api";
import type { CallBrief, CallEventsPage, RecordingMetadata, TranscriptPage, TranscriptTurn } from "./detailApi";

export function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

export function buildCall(overrides: Partial<Call> = {}): Call {
  return {
    call_id: "call_7Q2K9",
    telephony_profile_id: "tp",
    ai_profile_id: "ap",
    to_number: "+14155550111",
    recipient: "Dental office",
    technical_status: "ended",
    task_outcome: "partial",
    details: {
      outcome_reason_code: "alternative_accepted",
      max_duration_seconds: 300,
      record_requested: true,
      record_effective: true,
      task_assessment: null,
      cost: { status: "known", amount: "1.25", currency: "USD", source: "provider" },
    },
    transcript_available: true,
    recording_available: true,
    created_at: "2026-11-30T14:05:00Z",
    updated_at: "2026-11-30T14:08:00Z",
    ended_at: "2026-11-30T14:07:41Z",
    answered_at: "2026-11-30T14:05:09Z",
    duration_seconds: 152,
    ...overrides,
  };
}

export function buildBrief(overrides: Partial<CallBrief> = {}): CallBrief {
  return {
    call_id: "call_7Q2K9",
    available: true,
    version: 1,
    sha256: "a".repeat(64),
    brief: {
      recipient: "Dental office",
      language: "en-US",
      objective: "Move the cleaning appointment to next week.",
      context: "Patient Jane Doe, last visit in March.",
      instructions: "Be polite.\nAsk for the earliest opening.",
      constraints: ["Do not share the patient's date of birth.", "Do not book before Tuesday."],
      fallbacks: ["Ask for a callback number."],
      success_criteria: ["Appointment booked for next week.", "Confirmation number read back."],
    },
    ...overrides,
  };
}

export function buildTurn(overrides: Partial<TranscriptTurn> = {}): TranscriptTurn {
  return {
    seq: 1,
    revision: 1,
    speaker: "assistant",
    finality: "final",
    started_ms: 1000,
    ended_ms: 4000,
    text: "Hello, this is CallHarbor calling for Jane Doe.",
    fidelity: "played",
    timing_source: "provider",
    played_ms: null,
    played_is_estimate: false,
    quality_flags: [],
    ...overrides,
  };
}

export function buildTranscript(turns: readonly TranscriptTurn[], overrides: Partial<TranscriptPage> = {}): TranscriptPage {
  return {
    call_id: "call_7Q2K9",
    turns,
    quality_flags: [],
    finalized: true,
    next_cursor: "",
    ...overrides,
  };
}

export function buildEvents(events: CallEventsPage["events"], overrides: Partial<CallEventsPage> = {}): CallEventsPage {
  return { call_id: "call_7Q2K9", events, next_cursor: "", ...overrides };
}

export function buildRecording(overrides: Partial<RecordingMetadata> = {}): RecordingMetadata {
  return {
    call_id: "call_7Q2K9",
    status: "complete",
    content_type: "audio/wav",
    duration_ms: 152000,
    byte_count: 48000,
    download_path: "/api/v1/calls/call_7Q2K9/recording/audio",
    sample_rate: 24000,
    channels: 2,
    channel_layout: ["remote_party", "agent"],
    quality_flags: [],
    partial: false,
    created_at: "2026-11-30T14:05:09Z",
    finalized_at: "2026-11-30T14:07:41Z",
    ...overrides,
  };
}

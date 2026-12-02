// Administrator content access. Every read needs a reason, which the server records
// in the audit log before it reads the content. The reason is validated here first,
// so an invalid value never reaches the network. Call detail shapes are the same as
// the owner endpoints; they come from web/src/calls and are not copied here.

import { adminRequest, buildQuery, expectShape, pathId, validateReason } from "./adminClient";
import { isCall, isCallsPage, type Call, type CallsPage, type ListCallsQuery } from "../calls/api";
import { isCallBrief, isCallEventsPage, isRecordingMetadata, isTranscriptPage, type CallBrief, type CallEventsPage, type RecordingMetadata, type TranscriptPage } from "../calls/detailApi";

export type { Call, CallsPage, CallBrief, CallEventsPage, TranscriptPage, RecordingMetadata };

export interface AdminCallsQuery extends Pick<ListCallsQuery, "status" | "outcome" | "q"> {
  readonly cursor?: string;
  readonly limit?: number;
}

/** GET /api/v1/admin/users/{id}/calls. Requires the reason. */
export async function listUserCalls(userId: string, reason: string, query: AdminCallsQuery = {}, signal?: AbortSignal): Promise<CallsPage> {
  const reasonText = validateReason(reason);
  const qs = buildQuery({
    reason: reasonText,
    cursor: query.cursor,
    limit: query.limit,
    status: query.status,
    outcome: query.outcome,
    q: query.q,
  });
  return expectShape(await adminRequest("GET", `/api/v1/admin/users/${pathId(userId)}/calls${qs}`, { signal }), isCallsPage);
}

/** GET /api/v1/admin/calls/{id}. Requires the reason. */
export async function getAdminCall(callId: string, reason: string, signal?: AbortSignal): Promise<Call> {
  return expectShape(await adminRequest("GET", adminCallPath(callId, "", reason), { signal }), isCall);
}

/** GET /api/v1/admin/calls/{id}/brief. Requires the reason. */
export async function getAdminCallBrief(callId: string, reason: string, signal?: AbortSignal): Promise<CallBrief> {
  return expectShape(await adminRequest("GET", adminCallPath(callId, "/brief", reason), { signal }), isCallBrief);
}

/** GET /api/v1/admin/calls/{id}/events. Requires the reason. Omit cursor for the first page. */
export async function getAdminCallEvents(callId: string, reason: string, cursor?: string, signal?: AbortSignal): Promise<CallEventsPage> {
  return expectShape(await adminRequest("GET", adminCallPath(callId, "/events", reason, cursor), { signal }), isCallEventsPage);
}

/** GET /api/v1/admin/calls/{id}/transcript. Requires the reason. Omit cursor for the first page. */
export async function getAdminTranscript(callId: string, reason: string, cursor?: string, signal?: AbortSignal): Promise<TranscriptPage> {
  return expectShape(await adminRequest("GET", adminCallPath(callId, "/transcript", reason, cursor), { signal }), isTranscriptPage);
}

/** GET /api/v1/admin/calls/{id}/recording. Requires the reason. Metadata only. */
export async function getAdminRecording(callId: string, reason: string, signal?: AbortSignal): Promise<RecordingMetadata> {
  return expectShape(await adminRequest("GET", adminCallPath(callId, "/recording", reason), { signal }), isRecordingMetadata);
}

/**
 * The URL an <audio> element or a download link uses for the recording WAV. The reason is part
 * of the URL, so the audit row is written when the audio is requested. Throws invalid_input on a bad reason.
 */
export function adminRecordingAudioUrl(callId: string, reason: string): string {
  return adminCallPath(callId, "/recording/audio", reason);
}

function adminCallPath(callId: string, suffix: string, reason: string, cursor?: string): string {
  const reasonText = validateReason(reason);
  const qs = buildQuery({ reason: reasonText, cursor });
  return `/api/v1/admin/calls/${pathId(callId)}${suffix}${qs}`;
}

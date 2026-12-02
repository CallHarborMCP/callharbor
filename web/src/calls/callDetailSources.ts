// The call detail data sources: the owner default and the administrator source. Plain functions and
// objects only, so the context module exports only the provider and hook (react-refresh).

import { CallsApiError, getCall, type Call } from "./api";
import {
  getCallBrief,
  getCallEvents,
  getRecording,
  getTranscript,
  type CallBrief,
  type CallEventsPage,
  type RecordingMetadata,
  type TranscriptPage,
} from "./detailApi";
import { downloadHref } from "./detailFormat";
import { AdminApiError, validateReason } from "../admin/adminClient";
import {
  adminRecordingAudioUrl,
  getAdminCall,
  getAdminCallBrief,
  getAdminCallEvents,
  getAdminRecording,
  getAdminTranscript,
} from "../admin/content";
import { adminPath, callsPath } from "../shell/routes";


export interface CallDetailSource {
  getCall(id: string, signal?: AbortSignal): Promise<Call>;
  getCallBrief(id: string, signal?: AbortSignal): Promise<CallBrief>;
  getCallEvents(id: string, cursor?: string, signal?: AbortSignal): Promise<CallEventsPage>;
  getTranscript(id: string, cursor?: string, signal?: AbortSignal): Promise<TranscriptPage>;
  getRecording(id: string, signal?: AbortSignal): Promise<RecordingMetadata>;
  /** The URL the audio element plays. */
  audioUrl(recording: RecordingMetadata): string;
  /** The URL the download link fetches. */
  downloadUrl(recording: RecordingMetadata): string;
  /** Where the back link goes, and its text. */
  readonly back: { readonly href: string; readonly label: string };
}

/** The owner's source: the owner API and the server's download_path. */
export const ownerCallDetailSource: CallDetailSource = {
  getCall: (id, signal) => getCall(id, signal),
  getCallBrief: (id, signal) => getCallBrief(id, signal),
  getCallEvents: (id, cursor, signal) => getCallEvents(id, cursor, signal),
  getTranscript: (id, cursor, signal) => getTranscript(id, cursor, signal),
  getRecording: (id, signal) => getRecording(id, signal),
  audioUrl: (recording) => recording.download_path,
  downloadUrl: (recording) => downloadHref(recording.download_path),
  back: { href: callsPath(), label: "Back to calls" },
};

/**
 * The administrator's source for one reason and one user. Audio always comes from the admin
 * route, never the owner download_path (spec 8.4): the owner route answers 404 to administrators.
 * Every read sends the reason, and the server records it. The reason is validated here, before any request.
 */
export function adminCallDetailSource(reason: string, username: string): CallDetailSource {
  const reasonText = validateReason(reason);
  return {
    getCall: (id, signal) => asCallsError(() => getAdminCall(id, reasonText, signal)),
    getCallBrief: (id, signal) => asCallsError(() => getAdminCallBrief(id, reasonText, signal)),
    getCallEvents: (id, cursor, signal) => asCallsError(() => getAdminCallEvents(id, reasonText, cursor, signal)),
    getTranscript: (id, cursor, signal) => asCallsError(() => getAdminTranscript(id, reasonText, cursor, signal)),
    getRecording: (id, signal) => asCallsError(() => getAdminRecording(id, reasonText, signal)),
    audioUrl: (recording) => adminRecordingAudioUrl(recording.call_id, reasonText),
    downloadUrl: (recording) => `${adminRecordingAudioUrl(recording.call_id, reasonText)}&download=1`,
    // The list reads the reason and user from the content view's state, so the link carries no query.
    back: { href: adminPath("content"), label: `Back to ${username}'s calls` },
  };
}

/** Re-throws an AdminApiError as a CallsApiError with the same code. Other errors pass through. */
async function asCallsError<T>(run: () => Promise<T>): Promise<T> {
  try {
    return await run();
  } catch (caught: unknown) {
    if (caught instanceof AdminApiError) throw new CallsApiError(toCallsCode(caught.code));
    throw caught;
  }
}

function toCallsCode(code: string): CallsApiError["code"] {
  switch (code) {
    case "network":
    case "invalid_input":
    case "not_found":
    case "unauthenticated":
    case "forbidden":
    case "unavailable":
      return code;
    default:
      return "internal";
  }
}

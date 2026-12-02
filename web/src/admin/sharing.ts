// Grants for profiles an administrator owns. AI grants use /api/v1/ai-profiles/{id}/grants;
// telephony grants use /api/v1/telephony-profiles/{id}/grants (the existing routes in
// internal/api/v1.go). Both return the same shape: user_id, granted_by, created_at.

import { adminRequest, expectShape, hasKeys, isRecord, pathId } from "./adminClient";

export interface ProfileGrant {
  readonly user_id: string;
  readonly granted_by: string;
  readonly created_at: string;
}

export type ProfileKind = "ai" | "telephony";

function grantsPath(kind: ProfileKind, profileId: string): string {
  const base = kind === "ai" ? "ai-profiles" : "telephony-profiles";
  return `/api/v1/${base}/${pathId(profileId)}/grants`;
}

function isGrant(value: unknown): value is ProfileGrant {
  return hasKeys(value, ["user_id", "granted_by", "created_at"]) && typeof value.user_id === "string" && typeof value.granted_by === "string" && typeof value.created_at === "string";
}

function isGrantList(value: unknown): value is { grants: ProfileGrant[] } {
  return isRecord(value) && Array.isArray(value.grants) && value.grants.every(isGrant);
}

/** GET the grants on a profile the caller owns. */
export async function listGrants(kind: ProfileKind, profileId: string, signal?: AbortSignal): Promise<readonly ProfileGrant[]> {
  const body = expectShape(await adminRequest("GET", grantsPath(kind, profileId), { signal }), isGrantList);
  return body.grants;
}

/** PUT a grant. The server answers 204, so there is no body to read. */
export async function grantProfile(csrfToken: string, kind: ProfileKind, profileId: string, userId: string): Promise<void> {
  await adminRequest("PUT", `${grantsPath(kind, profileId)}/${pathId(userId)}`, { csrfToken });
}

/** DELETE a grant. The server answers 204. */
export async function revokeProfileGrant(csrfToken: string, kind: ProfileKind, profileId: string, userId: string): Promise<void> {
  await adminRequest("DELETE", `${grantsPath(kind, profileId)}/${pathId(userId)}`, { csrfToken });
}

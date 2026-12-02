// Session and connected-app revocation for one user, from the v1 administration API.
// User list and role changes stay in web/src/identity/users.ts, which uses the identity routes.

import { adminRequest, expectShape, hasKeys, pathId } from "./adminClient";

export interface SessionsRevoked {
  readonly sessions_revoked: number;
  readonly oauth_grants_revoked: number;
}

function isSessionsRevoked(value: unknown): value is SessionsRevoked {
  return hasKeys(value, ["sessions_revoked", "oauth_grants_revoked"]) && typeof value.sessions_revoked === "number" && typeof value.oauth_grants_revoked === "number";
}

/** POST /api/v1/users/{id}/sessions/revoke. Returns the counts the server revoked. */
export async function revokeUserSessions(csrfToken: string, userId: string): Promise<SessionsRevoked> {
  return expectShape(await adminRequest("POST", `/api/v1/users/${pathId(userId)}/sessions/revoke`, { csrfToken }), isSessionsRevoked);
}

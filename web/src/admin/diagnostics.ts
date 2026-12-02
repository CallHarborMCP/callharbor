// Installation diagnostics, from GET /api/v1/admin/diagnostics. Read-only.
// Types mirror the Diagnostics schema in api/openapi.json.

import { adminRequest, expectShape, hasKeys, isCount, isRecord, isStringArray } from "./adminClient";
import { isNullableSweep, type RetentionSweep } from "./policies";

export interface ConnectivityCounts {
  readonly verified: number;
  readonly failed: number;
  readonly unknown: number;
}

export interface Diagnostics {
  readonly version: string;
  readonly started_at: string;
  readonly uptime_seconds: number;
  readonly schema_version: number;
  readonly calls_enabled: boolean;
  readonly master_key_loaded: boolean;
  readonly oidc_provider_count: number;
  readonly ai_private_networks: readonly string[];
  readonly users: { readonly total: number; readonly active: number; readonly admins_active: number };
  readonly calls: {
    readonly by_status: Readonly<Record<"queued" | "initiating" | "ringing" | "active" | "ending" | "ended" | "failed", number>>;
    readonly active: number;
    readonly last_24h: {
      readonly total: number;
      readonly failed: number;
      readonly failure_reasons: readonly { readonly reason: string; readonly count: number }[];
    };
  };
  readonly telephony_profiles: ConnectivityCounts;
  readonly ai_profiles: ConnectivityCounts;
  readonly storage: { readonly database_bytes: number; readonly recordings_bytes: number };
  readonly retention: { readonly last_sweep: RetentionSweep | null };
}

const CALL_STATUSES = ["queued", "initiating", "ringing", "active", "ending", "ended", "failed"] as const;

function isConnectivity(value: unknown): value is ConnectivityCounts {
  return hasKeys(value, ["verified", "failed", "unknown"]) && isCount(value.verified) && isCount(value.failed) && isCount(value.unknown);
}

function isDiagnostics(value: unknown): value is Diagnostics {
  if (!hasKeys(value, ["version", "started_at", "uptime_seconds", "schema_version", "calls_enabled", "master_key_loaded", "oidc_provider_count", "ai_private_networks", "users", "calls", "telephony_profiles", "ai_profiles", "storage", "retention"])) {
    return false;
  }
  const users = value.users;
  const calls = value.calls;
  const storage = value.storage;
  const retention = value.retention;
  if (!isRecord(users) || !isRecord(calls) || !isRecord(storage) || !isRecord(retention)) return false;
  const byStatus = isRecord(calls.by_status) ? calls.by_status : null;
  const last24h = isRecord(calls.last_24h) ? calls.last_24h : null;
  return (
    typeof value.version === "string" &&
    typeof value.calls_enabled === "boolean" &&
    typeof value.master_key_loaded === "boolean" &&
    isCount(value.uptime_seconds) &&
    isCount(value.schema_version) &&
    isCount(value.oidc_provider_count) &&
    isStringArray(value.ai_private_networks) &&
    isCount(users.total) &&
    isCount(users.active) &&
    isCount(users.admins_active) &&
    byStatus !== null &&
    CALL_STATUSES.every((status) => isCount(byStatus[status])) &&
    isCount(calls.active) &&
    last24h !== null &&
    isCount(last24h.total) &&
    isCount(last24h.failed) &&
    Array.isArray(last24h.failure_reasons) &&
    isConnectivity(value.telephony_profiles) &&
    isConnectivity(value.ai_profiles) &&
    isCount(storage.database_bytes) &&
    isCount(storage.recordings_bytes) &&
    isNullableSweep(retention.last_sweep)
  );
}

/** GET /api/v1/admin/diagnostics. */
export async function getDiagnostics(signal?: AbortSignal): Promise<Diagnostics> {
  return expectShape(await adminRequest("GET", "/api/v1/admin/diagnostics", { signal }), isDiagnostics);
}

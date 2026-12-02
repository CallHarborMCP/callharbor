// Call guardrails and private AI endpoint policy, from the administration API.
// Shapes mirror api/openapi.json: CallPolicyOverrides, CallPolicyDefaults,
// UserCallPolicy, EffectiveCallPolicy, InstallationPolicy, AIEndpointPolicy,
// AIProfileDefault and StorageUsage.

import { adminRequest, expectShape, hasKeys, isCount, isNullableString, isRecord, isStringArray, pathId } from "./adminClient";

/** A field set to null inherits the installation value. Arrays are complete lists, so an empty array clears the list. */
export interface CallPolicyOverrides {
  readonly max_concurrent_calls?: number | null;
  readonly max_calls_per_hour?: number | null;
  readonly max_duration_seconds?: number | null;
  readonly max_cost_amount?: string | null;
  readonly allow_prefixes?: readonly string[];
  readonly deny_prefixes?: readonly string[];
}

export interface InstallationPolicy {
  readonly max_concurrent_calls_total: number;
  readonly user_max_concurrent_calls: number;
  readonly user_max_calls_per_hour: number;
  readonly max_duration_seconds: number;
  readonly max_cost_amount: string | null;
  readonly cost_currency: string;
  readonly estimate_rate_per_minute: string | null;
  readonly allow_prefixes: readonly string[];
  readonly deny_prefixes: readonly string[];
  readonly ring_timeout_seconds: number;
}

export interface CallPolicyDefaults {
  readonly defaults: CallPolicyOverrides;
  readonly installation: InstallationPolicy;
  readonly updated_at?: string;
  readonly updated_by?: string;
}

export interface EffectiveCallPolicy {
  readonly max_concurrent_calls: number;
  readonly max_calls_per_hour: number;
  readonly max_duration_seconds: number;
  readonly max_cost_amount?: string | null;
  readonly cost_currency?: string;
  readonly estimate_rate_per_minute?: string | null;
  readonly allow_prefixes: readonly string[];
  readonly deny_prefixes: readonly string[];
}

export interface UserCallPolicy {
  readonly user_id: string;
  readonly overrides: CallPolicyOverrides;
  readonly effective: EffectiveCallPolicy;
  readonly updated_at?: string;
  readonly updated_by?: string;
}

export const AI_ENDPOINT_ACCESS = ["administrators", "all_users"] as const;
export type AIEndpointAccess = (typeof AI_ENDPOINT_ACCESS)[number];

export interface AIEndpointPolicy {
  readonly access: AIEndpointAccess;
  readonly allowed_networks: readonly string[];
  readonly updated_at: string | null;
  readonly updated_by: string | null;
}

export interface AIProfileDefault {
  readonly profile_id: string | null;
  readonly updated_at: string | null;
}

export interface StorageUsage {
  readonly database_bytes: number;
  readonly recordings_bytes: number;
  readonly recording_files: number;
  readonly recordings_by_status: Readonly<Record<"recording" | "complete" | "partial" | "failed" | "deleted", number>>;
  readonly retention_policy: {
    readonly recording_default_days: number;
    readonly recording_max_days: number;
    readonly transcript_default_days: number;
    readonly transcript_max_days: number;
    readonly audit_retention_days: number;
    readonly backup_retention_days: number;
    readonly sweep_interval_seconds: number;
  };
  readonly last_sweep: RetentionSweep | null;
}

/** The last completed retention pass. Only the fields the Policies screen shows are typed here. */
export interface RetentionSweep {
  readonly finished_at: string;
  readonly recordings_deleted: number;
  readonly calls_purged: number;
  readonly audit_purged: boolean;
  readonly errors: number;
}

const STATUS_KEYS = ["recording", "complete", "partial", "failed", "deleted"] as const;

function isOverrides(value: unknown): value is CallPolicyOverrides {
  return isRecord(value);
}

function isInstallation(value: unknown): value is InstallationPolicy {
  return hasKeys(value, ["max_concurrent_calls_total", "user_max_concurrent_calls", "user_max_calls_per_hour", "max_duration_seconds", "allow_prefixes", "deny_prefixes", "ring_timeout_seconds"]);
}

function isCallPolicyDefaults(value: unknown): value is CallPolicyDefaults {
  return hasKeys(value, ["defaults", "installation"]) && isOverrides(value.defaults) && isInstallation(value.installation);
}

function isEffective(value: unknown): value is EffectiveCallPolicy {
  return hasKeys(value, ["max_concurrent_calls", "max_calls_per_hour", "max_duration_seconds", "allow_prefixes", "deny_prefixes"]) && isStringArray(value.allow_prefixes) && isStringArray(value.deny_prefixes);
}

function isUserCallPolicy(value: unknown): value is UserCallPolicy {
  return hasKeys(value, ["user_id", "overrides", "effective"]) && typeof value.user_id === "string" && isOverrides(value.overrides) && isEffective(value.effective);
}

function isAIEndpointPolicy(value: unknown): value is AIEndpointPolicy {
  return hasKeys(value, ["access", "allowed_networks"]) && (value.access === "administrators" || value.access === "all_users") && isStringArray(value.allowed_networks);
}

function isAIProfileDefault(value: unknown): value is AIProfileDefault {
  return hasKeys(value, ["profile_id", "updated_at"]) && isNullableString(value.profile_id) && isNullableString(value.updated_at);
}

function isStorageUsage(value: unknown): value is StorageUsage {
  if (!hasKeys(value, ["database_bytes", "recordings_bytes", "recording_files", "recordings_by_status", "retention_policy", "last_sweep"])) return false;
  const status = value.recordings_by_status;
  const retention = value.retention_policy;
  return (
    isCount(value.database_bytes) &&
    isCount(value.recordings_bytes) &&
    isCount(value.recording_files) &&
    isRecord(status) &&
    STATUS_KEYS.every((key) => isCount(status[key])) &&
    isRecord(retention) &&
    isCount(retention.recording_default_days) &&
    isCount(retention.recording_max_days) &&
    isCount(retention.transcript_default_days) &&
    isCount(retention.transcript_max_days) &&
    isCount(retention.audit_retention_days) &&
    isCount(retention.backup_retention_days) &&
    isCount(retention.sweep_interval_seconds) &&
    isNullableSweep(value.last_sweep)
  );
}

export function isNullableSweep(value: unknown): value is RetentionSweep | null {
  if (value === null) return true;
  return (
    hasKeys(value, ["finished_at", "recordings_deleted", "calls_purged", "audit_purged", "errors"]) &&
    typeof value.finished_at === "string" &&
    isCount(value.recordings_deleted) &&
    isCount(value.calls_purged) &&
    typeof value.audit_purged === "boolean" &&
    isCount(value.errors)
  );
}

/** GET /api/v1/admin/call-policy-defaults. */
export async function getCallPolicyDefaults(signal?: AbortSignal): Promise<CallPolicyDefaults> {
  return expectShape(await adminRequest("GET", "/api/v1/admin/call-policy-defaults", { signal }), isCallPolicyDefaults);
}

/** PUT /api/v1/admin/call-policy-defaults. The body is the full defaults object. */
export async function putCallPolicyDefaults(csrfToken: string, overrides: CallPolicyOverrides): Promise<CallPolicyDefaults> {
  return expectShape(await adminRequest("PUT", "/api/v1/admin/call-policy-defaults", { csrfToken, body: overrides }), isCallPolicyDefaults);
}

/** GET /api/v1/users/{id}/call-policy. */
export async function getUserCallPolicy(userId: string, signal?: AbortSignal): Promise<UserCallPolicy> {
  return expectShape(await adminRequest("GET", `/api/v1/users/${pathId(userId)}/call-policy`, { signal }), isUserCallPolicy);
}

/** PUT /api/v1/users/{id}/call-policy. */
export async function putUserCallPolicy(csrfToken: string, userId: string, overrides: CallPolicyOverrides): Promise<UserCallPolicy> {
  return expectShape(await adminRequest("PUT", `/api/v1/users/${pathId(userId)}/call-policy`, { csrfToken, body: overrides }), isUserCallPolicy);
}

/** GET /api/v1/storage (read-only usage and retention). */
export async function getStorage(signal?: AbortSignal): Promise<StorageUsage> {
  return expectShape(await adminRequest("GET", "/api/v1/storage", { signal }), isStorageUsage);
}

/** GET /api/v1/admin/ai-endpoint-policy. */
export async function getAIEndpointPolicy(signal?: AbortSignal): Promise<AIEndpointPolicy> {
  return expectShape(await adminRequest("GET", "/api/v1/admin/ai-endpoint-policy", { signal }), isAIEndpointPolicy);
}

/** PUT /api/v1/admin/ai-endpoint-policy. Only the access mode can be written. */
export async function putAIEndpointPolicy(csrfToken: string, access: AIEndpointAccess): Promise<AIEndpointPolicy> {
  return expectShape(await adminRequest("PUT", "/api/v1/admin/ai-endpoint-policy", { csrfToken, body: { access } }), isAIEndpointPolicy);
}

/** GET /api/v1/admin/ai-profile-default. */
export async function getAIProfileDefault(signal?: AbortSignal): Promise<AIProfileDefault> {
  return expectShape(await adminRequest("GET", "/api/v1/admin/ai-profile-default", { signal }), isAIProfileDefault);
}

/** PUT /api/v1/admin/ai-profile-default. Pass null to clear the default. */
export async function putAIProfileDefault(csrfToken: string, profileId: string | null): Promise<AIProfileDefault> {
  return expectShape(await adminRequest("PUT", "/api/v1/admin/ai-profile-default", { csrfToken, body: { profile_id: profileId } }), isAIProfileDefault);
}

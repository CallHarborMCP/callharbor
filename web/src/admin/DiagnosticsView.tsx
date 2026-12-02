// Installation diagnostics: counts and states only. A refresh keeps the last good values
// on screen when it fails, so an operator never loses what they were reading.

import { useCallback, useEffect, useRef, useState } from "react";
import { getDiagnostics, type Diagnostics } from "./diagnostics";
import { formatTimestamp } from "../calls/format";
import { sizeLabel } from "../calls/detailFormat";
import { AppLink } from "../shell/AppLink";
import { adminPath } from "../shell/routes";
import type { RetentionSweep } from "./policies";

type Loaded = { readonly value: Diagnostics; readonly at: Date };

type DiagState =
  | { readonly kind: "loading" }
  | { readonly kind: "error" }
  | { readonly kind: "ready"; readonly current: Loaded; readonly refreshing: boolean; readonly refreshFailed: boolean };

const CALL_STATUS_ORDER = ["queued", "initiating", "ringing", "active", "ending", "ended", "failed"] as const;
const CONNECTIVITY = ["verified", "failed", "unknown"] as const;

export function DiagnosticsView() {
  const [state, setState] = useState<DiagState>({ kind: "loading" });
  const [attempt, setAttempt] = useState(0);
  const controllerRef = useRef<AbortController | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    getDiagnostics(controller.signal)
      .then((value) => {
        if (!controller.signal.aborted) setState({ kind: "ready", current: { value, at: new Date() }, refreshing: false, refreshFailed: false });
      })
      .catch(() => {
        if (!controller.signal.aborted) setState({ kind: "error" });
      });
    return () => controller.abort();
  }, [attempt]);

  useEffect(() => () => controllerRef.current?.abort(), []);

  const refresh = useCallback(() => {
    setState((current) => {
      if (current.kind !== "ready") return current;
      return { ...current, refreshing: true, refreshFailed: false };
    });
    controllerRef.current?.abort();
    const controller = new AbortController();
    controllerRef.current = controller;
    getDiagnostics(controller.signal)
      .then((value) => {
        if (controller.signal.aborted) return;
        setState({ kind: "ready", current: { value, at: new Date() }, refreshing: false, refreshFailed: false });
      })
      .catch(() => {
        if (controller.signal.aborted) return;
        // Keep the last good values on screen; only the refresh failed.
        setState((current) => (current.kind === "ready" ? { ...current, refreshing: false, refreshFailed: true } : current));
      });
  }, []);

  function retryFirstLoad() {
    setState({ kind: "loading" });
    setAttempt((count) => count + 1);
  }

  return (
    <div className="ch-diagnostics">
      {state.kind === "loading" ? <p className="ch-muted" aria-busy="true" role="status">Loading diagnostics…</p> : null}

      {state.kind === "error" ? (
        <div className="ch-error" role="alert">
          <p>Diagnostics could not be loaded.</p>
          <button type="button" onClick={retryFirstLoad}>Try again</button>
        </div>
      ) : null}

      {state.kind === "ready" ? (
        <DiagnosticsBody
          current={state.current}
          refreshing={state.refreshing}
          refreshFailed={state.refreshFailed}
          onRefresh={refresh}
        />
      ) : null}
    </div>
  );
}

function DiagnosticsBody({
  current,
  refreshing,
  refreshFailed,
  onRefresh,
}: {
  readonly current: Loaded;
  readonly refreshing: boolean;
  readonly refreshFailed: boolean;
  readonly onRefresh: () => void;
}) {
  const d = current.value;
  const updated = formatTimestamp(current.at.toISOString());
  return (
    <>
      <div className="ch-section-head">
        <p className={refreshing ? "ch-muted" : "ch-status"} role="status" aria-busy={refreshing}>
          {refreshing ? "Refreshing…" : updated ? `Last updated ${updated.text}` : "Last updated just now"}
        </p>
        <button type="button" className="ch-button-secondary" onClick={onRefresh} disabled={refreshing}>
          Refresh diagnostics
        </button>
      </div>

      {refreshFailed ? (
        <p className="ch-error" role="alert">
          Refresh failed. Showing values from {updated ? updated.text : "the last update"}.
        </p>
      ) : null}

      <div className="ch-stat-grid">
        <Stat label="Active users" value={d.users.active} />
        <Stat label="Calls in progress" value={d.calls.active} />
        <Stat label="Calls in the last 24 hours" value={d.calls.last_24h.total} />
        <Stat label="Failed in the last 24 hours" value={d.calls.last_24h.failed} />
      </div>

      <div className="ch-diagnostics-panels">
        <section aria-labelledby="diag-version" className="ch-panel">
          <h2 id="diag-version">Version</h2>
          <dl className="ch-facts">
            <div><dt>Version</dt><dd>{d.version}</dd></div>
            <div><dt>Started</dt><dd>{startedText(d.started_at)}</dd></div>
            <div><dt>Uptime</dt><dd>{uptimeLabel(d.uptime_seconds)}</dd></div>
            <div><dt>Schema version</dt><dd>{d.schema_version}</dd></div>
          </dl>
        </section>

        <section aria-labelledby="diag-features" className="ch-panel">
          <h2 id="diag-features">Features</h2>
          <dl className="ch-facts">
            <div>
              <dt>Outbound calls</dt>
              <dd>{d.calls_enabled ? "Enabled" : "Disabled. Needs a public URL and the master key."}</dd>
            </div>
            <div><dt>Master key</dt><dd>{d.master_key_loaded ? "Loaded" : "Not loaded"}</dd></div>
            <div><dt>Sign-in providers</dt><dd>{d.oidc_provider_count}</dd></div>
            <div>
              <dt>Private AI networks</dt>
              <dd>
                {d.ai_private_networks.length === 0 ? (
                  "None configured"
                ) : (
                  <ul className="ch-scope-list ch-scope-list--compact">
                    {d.ai_private_networks.map((network) => (
                      <li key={network}><code>{network}</code></li>
                    ))}
                  </ul>
                )}
              </dd>
            </div>
          </dl>
        </section>

        <section aria-labelledby="diag-users" className="ch-panel">
          <h2 id="diag-users">Users</h2>
          <dl className="ch-facts">
            <div><dt>Total</dt><dd>{d.users.total}</dd></div>
            <div><dt>Active</dt><dd>{d.users.active}</dd></div>
            <div><dt>Active administrators</dt><dd>{d.users.admins_active}</dd></div>
          </dl>
        </section>

        <section aria-labelledby="diag-status" className="ch-panel">
          <h2 id="diag-status">Calls by status</h2>
          <dl className="ch-counts">
            {CALL_STATUS_ORDER.map((status) => (
              <div key={status}>
                <dt>{statusLabel(status)}</dt>
                <dd>{d.calls.by_status[status]}</dd>
              </div>
            ))}
          </dl>
        </section>

        <section aria-labelledby="diag-failures" className="ch-panel">
          <h2 id="diag-failures">Failures in the last 24 hours</h2>
          {d.calls.last_24h.failure_reasons.length === 0 ? (
            <p className="ch-muted">No failed calls in the last 24 hours.</p>
          ) : (
            <dl className="ch-counts">
              {d.calls.last_24h.failure_reasons.map((item) => (
                <div key={item.reason}>
                  <dt><code>{item.reason}</code></dt>
                  <dd>{item.count}</dd>
                </div>
              ))}
            </dl>
          )}
        </section>

        <section aria-labelledby="diag-connectivity" className="ch-panel">
          <h2 id="diag-connectivity">Profile connectivity</h2>
          <h3>Telephony profiles</h3>
          <ConnectivityCounts counts={d.telephony_profiles} />
          <h3>AI profiles</h3>
          <ConnectivityCounts counts={d.ai_profiles} />
        </section>

        <section aria-labelledby="diag-storage" className="ch-panel">
          <h2 id="diag-storage">Storage</h2>
          <dl className="ch-facts">
            <div><dt>Database</dt><dd>{sizeLabel(d.storage.database_bytes)}</dd></div>
            <div><dt>Recordings</dt><dd>{sizeLabel(d.storage.recordings_bytes)}</dd></div>
          </dl>
          <p className="ch-muted">
            Storage limits and retention are on <AppLink href={adminPath("policies")}>Policies</AppLink>.
          </p>
        </section>

        <section aria-labelledby="diag-retention" className="ch-panel">
          <h2 id="diag-retention">Retention</h2>
          <RetentionLine sweep={d.retention.last_sweep} />
        </section>
      </div>

      <p className="ch-muted">Counts and states only. No call content, secrets or file paths are shown.</p>
    </>
  );
}

function Stat({ label, value }: { readonly label: string; readonly value: number }) {
  return (
    <div className="ch-stat">
      <span className="ch-stat-label">{label}</span>
      <span className="ch-stat-value">{value}</span>
    </div>
  );
}

function ConnectivityCounts({ counts }: { readonly counts: Diagnostics["ai_profiles"] }) {
  return (
    <dl className="ch-counts">
      {CONNECTIVITY.map((key) => (
        <div key={key}>
          <dt>{connectivityLabel(key)}</dt>
          <dd>{counts[key]}</dd>
        </div>
      ))}
    </dl>
  );
}

/** Last retention pass. null means no pass has finished, which is a normal state, not an error. */
function RetentionLine({ sweep }: { readonly sweep: RetentionSweep | null }) {
  if (sweep === null) return <p className="ch-muted">No retention pass has finished yet.</p>;
  const finished = formatTimestamp(sweep.finished_at);
  return (
    <dl className="ch-facts">
      <div><dt>Last pass finished</dt><dd>{finished ? <time dateTime={finished.iso}>{finished.text}</time> : "Time unknown"}</dd></div>
      <div><dt>Recordings deleted</dt><dd>{sweep.recordings_deleted}</dd></div>
      <div><dt>Calls purged</dt><dd>{sweep.calls_purged}</dd></div>
      <div><dt>Audit events purged</dt><dd>{sweep.audit_purged}</dd></div>
      <div><dt>Errors</dt><dd>{sweep.errors}</dd></div>
    </dl>
  );
}

function startedText(value: string): string {
  const formatted = formatTimestamp(value);
  return formatted ? formatted.text : "Time unknown";
}

/** Uptime in days, hours and minutes. Seconds are dropped, because operators read it at a glance. */
export function uptimeLabel(seconds: number): string {
  const total = Math.max(0, Math.floor(seconds));
  const days = Math.floor(total / 86400);
  const hours = Math.floor((total % 86400) / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const parts: string[] = [];
  if (days > 0) parts.push(`${days} ${days === 1 ? "day" : "days"}`);
  if (hours > 0) parts.push(`${hours} ${hours === 1 ? "hour" : "hours"}`);
  parts.push(`${minutes} ${minutes === 1 ? "minute" : "minutes"}`);
  return parts.join(", ");
}

function statusLabel(status: (typeof CALL_STATUS_ORDER)[number]): string {
  return status.charAt(0).toUpperCase() + status.slice(1);
}

function connectivityLabel(key: (typeof CONNECTIVITY)[number]): string {
  return key.charAt(0).toUpperCase() + key.slice(1);
}

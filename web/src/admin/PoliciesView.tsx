import { useEffect, useId, useState, type FormEvent } from "react";
import { describeAdminError } from "./adminClient";
import { AI_ENDPOINT_ACCESS, getAIEndpointPolicy, getCallPolicyDefaults, getStorage, getUserCallPolicy, putAIEndpointPolicy, putCallPolicyDefaults, putUserCallPolicy, type AIEndpointAccess, type AIEndpointPolicy, type CallPolicyDefaults, type CallPolicyOverrides, type EffectiveCallPolicy, type StorageUsage, type UserCallPolicy } from "./policies";
import { formFromOverrides, LIMIT_RANGES, overridesFromForm, type FieldProblem, type LimitField, type PolicyFormState } from "./policyForm";
import { listUsers, type ManagedUser } from "../identity/users";
import { sizeLabel } from "../calls/detailFormat";
import { ConfirmGroup } from "./ConfirmGroup";

export interface PoliciesViewProps {
  readonly csrfToken: string;
}

const EMPTY_FORM: PolicyFormState = {
  max_concurrent_calls: "",
  max_calls_per_hour: "",
  max_duration_seconds: "",
  max_cost_amount: "",
  allow_prefixes: "",
  deny_prefixes: "",
};

/** Keeps the page as a set of named sections, each with an h2. */
export function PoliciesView({ csrfToken }: PoliciesViewProps) {
  return (
    <>
      <GlobalGuardrails csrfToken={csrfToken} />
      <UserCallPolicySection csrfToken={csrfToken} />
      <StorageSection />
      <PrivateEndpointSection csrfToken={csrfToken} />
    </>
  );
}

// --- 4.1 Global call guardrails -------------------------------------------

function GlobalGuardrails({ csrfToken }: { readonly csrfToken: string }) {
  const [state, setState] = useState<CallPolicyDefaults | null>(null);
  const [form, setForm] = useState<PolicyFormState>(EMPTY_FORM);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [problems, setProblems] = useState<readonly FieldProblem[]>([]);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [reloadKey, setReloadKey] = useState(0);
  const headingId = useId();

  useEffect(() => {
    let active = true;
    getCallPolicyDefaults()
      .then((loaded) => {
        if (!active) return;
        setState(loaded);
        setForm(formFromOverrides(loaded.defaults));
        setLoadError(null);
      })
      .catch((caught: unknown) => {
        if (active) setLoadError(describeAdminError(caught));
      });
    return () => {
      active = false;
    };
  }, [reloadKey]);

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setNotice("");
    setSaveError(null);
    const result = overridesFromForm(form);
    if ("problems" in result) {
      setProblems(result.problems);
      return;
    }
    setProblems([]);
    setBusy(true);
    try {
      const saved = await putCallPolicyDefaults(csrfToken, result.body);
      setState(saved);
      setForm(formFromOverrides(saved.defaults));
      setNotice("Global call guardrails saved.");
    } catch (caught) {
      setSaveError(describeAdminError(caught));
    } finally {
      setBusy(false);
    }
  }

  if (loadError) {
    return (
      <section className="ch-panel" aria-labelledby={headingId}>
        <h2 id={headingId}>Global call guardrails</h2>
        <p role="alert" className="ch-alert">{loadError}</p>
        <button type="button" onClick={() => { setLoadError(null); setReloadKey((key) => key + 1); }}>Try again</button>
      </section>
    );
  }
  if (state === null) {
    return (
      <section className="ch-panel" aria-labelledby={headingId}>
        <h2 id={headingId}>Global call guardrails</h2>
        <p role="status" aria-busy="true">Loading call guardrails…</p>
      </section>
    );
  }

  const installation = state.installation;
  const problemFor = (field: string) => problems.find((problem) => problem.field === field)?.message;

  return (
    <section className="ch-panel" aria-labelledby={headingId}>
      <h2 id={headingId}>Global call guardrails</h2>
      <p className="ch-muted">All users together can run at most {installation.max_concurrent_calls_total} calls at once.</p>
      <form onSubmit={(event) => void handleSubmit(event)} noValidate>
        <LimitInput
          id="guard-concurrent"
          label="Concurrent calls per user"
          field="max_concurrent_calls"
          value={form.max_concurrent_calls}
          cap={`Installation limit: ${installation.user_max_concurrent_calls}`}
          error={problemFor("max_concurrent_calls")}
          onChange={(value) => setForm({ ...form, max_concurrent_calls: value })}
          hint="Empty uses the installation limit."
          capValue={installation.user_max_concurrent_calls}
        />
        <LimitInput
          id="guard-per-hour"
          label="Calls per user per hour"
          field="max_calls_per_hour"
          value={form.max_calls_per_hour}
          cap={`Installation limit: ${installation.user_max_calls_per_hour}`}
          error={problemFor("max_calls_per_hour")}
          onChange={(value) => setForm({ ...form, max_calls_per_hour: value })}
          hint="Empty uses the installation limit."
          capValue={installation.user_max_calls_per_hour}
        />
        <LimitInput
          id="guard-duration"
          label="Longest call (seconds)"
          field="max_duration_seconds"
          value={form.max_duration_seconds}
          cap={`Installation limit: ${installation.max_duration_seconds} seconds`}
          error={problemFor("max_duration_seconds")}
          onChange={(value) => setForm({ ...form, max_duration_seconds: value })}
          hint="Empty uses the installation limit."
          capValue={installation.max_duration_seconds}
        />
        <div className="ch-limit-field">
          <label htmlFor="guard-cost">{`Cost limit per call (${installation.cost_currency})`}</label>
          <input
            id="guard-cost"
            inputMode="decimal"
            value={form.max_cost_amount}
            aria-invalid={problemFor("max_cost_amount") ? true : undefined}
            aria-describedby="guard-cost-cap guard-cost-hint"
            onChange={(event) => setForm({ ...form, max_cost_amount: event.target.value })}
          />
          <p id="guard-cost-cap" className="ch-limit-cap">
            {installation.max_cost_amount === null
              ? "No installation cost limit."
              : `Installation limit: ${installation.max_cost_amount} ${installation.cost_currency}`}
          </p>
          <p id="guard-cost-hint" className="ch-field-hint">Empty uses the installation limit.</p>
          {problemFor("max_cost_amount") ? <p role="alert" className="ch-field-error">{problemFor("max_cost_amount")}</p> : null}
        </div>
        <PrefixFields
          allowId="guard-allow"
          denyId="guard-deny"
          allow={form.allow_prefixes}
          deny={form.deny_prefixes}
          allowError={problemFor("allow_prefixes")}
          denyError={problemFor("deny_prefixes")}
          onAllow={(value) => setForm({ ...form, allow_prefixes: value })}
          onDeny={(value) => setForm({ ...form, deny_prefixes: value })}
        />
        <p className="ch-field-hint">Deny prefixes add to the installation list. If the installation has an allow list, a number must match both lists. A user&apos;s own allow list replaces the one set here.</p>
        <button type="submit" className="ch-button-primary" disabled={busy}>
          {busy ? "Saving…" : "Save guardrails"}
        </button>
      </form>
      <p role="status" className="ch-status">{notice}</p>
      {saveError ? <p role="alert" className="ch-alert">{saveError}</p> : null}
    </section>
  );
}

function LimitInput({
  id,
  label,
  field,
  value,
  cap,
  capValue,
  error,
  hint,
  onChange,
}: {
  readonly id: string;
  readonly label: string;
  readonly field: Exclude<LimitField, "max_cost_amount">;
  readonly value: string;
  readonly cap: string;
  readonly capValue: number;
  readonly error: string | undefined;
  readonly hint: string;
  readonly onChange: (value: string) => void;
}) {
  const range = LIMIT_RANGES[field];
  const numeric = Number(value);
  const above = value.trim() !== "" && Number.isFinite(numeric) && numeric > capValue;
  const describedBy = [`${id}-cap`, `${id}-hint`, above ? `${id}-warn` : null].filter(Boolean).join(" ");
  return (
    <div className="ch-limit-field">
      <label htmlFor={id}>{label}</label>
      <input
        id={id}
        type="number"
        inputMode="numeric"
        min={range.min}
        max={range.max}
        step={1}
        value={value}
        placeholder="Inherit"
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy}
        onChange={(event) => onChange(event.target.value)}
      />
      <p id={`${id}-cap`} className="ch-limit-cap">{cap}</p>
      <p id={`${id}-hint`} className="ch-field-hint">{hint}</p>
      {above ? (
        <p id={`${id}-warn`} className="ch-warn-note">{`Above the installation limit. Calls will use ${capValue}.`}</p>
      ) : null}
      {error ? <p role="alert" className="ch-field-error">{error}</p> : null}
    </div>
  );
}

function PrefixFields({
  allowId,
  denyId,
  allow,
  deny,
  allowError,
  denyError,
  onAllow,
  onDeny,
}: {
  readonly allowId: string;
  readonly denyId: string;
  readonly allow: string;
  readonly deny: string;
  readonly allowError: string | undefined;
  readonly denyError: string | undefined;
  readonly onAllow: (value: string) => void;
  readonly onDeny: (value: string) => void;
}) {
  return (
    <>
      <div>
        <label htmlFor={allowId}>Allowed prefixes</label>
        <p id={`${allowId}-hint`} className="ch-field-hint">One prefix per line, for example +1415. Leave empty to allow all.</p>
        <textarea id={allowId} rows={3} value={allow} aria-describedby={`${allowId}-hint`} aria-invalid={allowError ? true : undefined} onChange={(event) => onAllow(event.target.value)} />
        {allowError ? <p role="alert" className="ch-field-error">{allowError}</p> : null}
      </div>
      <div>
        <label htmlFor={denyId}>Denied prefixes</label>
        <p id={`${denyId}-hint`} className="ch-field-hint">One prefix per line, for example +1900.</p>
        <textarea id={denyId} rows={3} value={deny} aria-describedby={`${denyId}-hint`} aria-invalid={denyError ? true : undefined} onChange={(event) => onDeny(event.target.value)} />
        {denyError ? <p role="alert" className="ch-field-error">{denyError}</p> : null}
      </div>
    </>
  );
}

// --- 4.2 User call policy ---------------------------------------------------

function UserCallPolicySection({ csrfToken }: { readonly csrfToken: string }) {
  const [users, setUsers] = useState<readonly ManagedUser[] | null>(null);
  const [usersError, setUsersError] = useState<string | null>(null);
  const [userId, setUserId] = useState("");
  const headingId = useId();
  const selectId = useId();

  useEffect(() => {
    let active = true;
    listUsers()
      .then((loaded) => {
        if (active) setUsers(loaded);
      })
      .catch((caught: unknown) => {
        if (active) setUsersError(describeAdminError(caught));
      });
    return () => {
      active = false;
    };
  }, []);

  return (
    <section className="ch-panel" aria-labelledby={headingId}>
      <h2 id={headingId}>User call policy</h2>
      {usersError ? <p role="alert" className="ch-alert">{usersError}</p> : null}
      {users === null && !usersError ? <p role="status" aria-busy="true">Loading users…</p> : null}
      {users !== null ? (
        <div className="ch-field">
          <label htmlFor={selectId}>User</label>
          <select id={selectId} value={userId} onChange={(event) => setUserId(event.target.value)}>
            <option value="">Choose a user</option>
            {users.map((user) => (
              <option key={user.id} value={user.id}>{user.username}</option>
            ))}
          </select>
        </div>
      ) : null}
      {userId !== "" && users !== null ? (
        <UserPolicyEditor key={userId} csrfToken={csrfToken} userId={userId} username={users.find((user) => user.id === userId)?.username ?? ""} />
      ) : null}
    </section>
  );
}

function UserPolicyEditor({ csrfToken, userId, username }: { readonly csrfToken: string; readonly userId: string; readonly username: string }) {
  const [policy, setPolicy] = useState<UserCallPolicy | null>(null);
  const [globalDefaults, setGlobalDefaults] = useState<CallPolicyDefaults | null>(null);
  const [form, setForm] = useState<PolicyFormState>(EMPTY_FORM);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [problems, setProblems] = useState<readonly FieldProblem[]>([]);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [reloadKey, setReloadKey] = useState(0);
  const headingId = useId();

  useEffect(() => {
    let active = true;
    Promise.all([getUserCallPolicy(userId), getCallPolicyDefaults()])
      .then(([loaded, defaults]) => {
        if (!active) return;
        setPolicy(loaded);
        setGlobalDefaults(defaults);
        setForm(formFromOverrides(loaded.overrides));
        setLoadError(null);
      })
      .catch((caught: unknown) => {
        if (active) setLoadError(describeAdminError(caught));
      });
    return () => {
      active = false;
    };
  }, [userId, reloadKey]);

  async function save(body: CallPolicyOverrides, success: string) {
    setBusy(true);
    setSaveError(null);
    setNotice("");
    try {
      const saved = await putUserCallPolicy(csrfToken, userId, body);
      setPolicy(saved);
      setForm(formFromOverrides(saved.overrides));
      setNotice(success);
    } catch (caught) {
      setSaveError(describeAdminError(caught));
    } finally {
      setBusy(false);
    }
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setNotice("");
    setSaveError(null);
    const result = overridesFromForm(form);
    if ("problems" in result) {
      setProblems(result.problems);
      return;
    }
    setProblems([]);
    void save(result.body, `Call policy saved for ${username}.`);
  }

  if (loadError) {
    return (
      <section aria-labelledby={headingId}>
        <h3 id={headingId}>Call policy for {username}</h3>
        <p role="alert" className="ch-alert">{loadError}</p>
        <button type="button" onClick={() => { setLoadError(null); setReloadKey((key) => key + 1); }}>Try again</button>
      </section>
    );
  }
  if (policy === null || globalDefaults === null) {
    return <p role="status" aria-busy="true">{`Loading call policy for ${username}…`}</p>;
  }

  const effective = policy.effective;
  const sourceOf = (field: keyof Omit<PolicyFormState, "allow_prefixes" | "deny_prefixes" | "max_cost_amount">): string => {
    if (policy.overrides[field] !== null && policy.overrides[field] !== undefined) return `Set for this user: ${policy.overrides[field]}`;
    const fromDefault = globalDefaults.defaults[field];
    if (fromDefault !== null && fromDefault !== undefined) return `From global default: ${fromDefault}`;
    return `From installation: ${installationValue(globalDefaults, field)}`;
  };
  const problemFor = (field: string) => problems.find((problem) => problem.field === field)?.message;

  return (
    <section aria-labelledby={headingId}>
      <h3 id={headingId}>{`Call policy for ${username}`}</h3>
      <p className="ch-field-hint">
        Deny lists combine across the installation, the global default and this user. A number must match the installation allow list, if set, and also this user&apos;s allow list. If this user has none, the global default&apos;s allow list applies instead, if set.
      </p>
      <form onSubmit={handleSubmit} noValidate>
        <UserLimitInput id="user-concurrent" label="Concurrent calls" field="max_concurrent_calls" value={form.max_concurrent_calls} source={sourceOf("max_concurrent_calls")} error={problemFor("max_concurrent_calls")} onChange={(value) => setForm({ ...form, max_concurrent_calls: value })} />
        <UserLimitInput id="user-per-hour" label="Calls per hour" field="max_calls_per_hour" value={form.max_calls_per_hour} source={sourceOf("max_calls_per_hour")} error={problemFor("max_calls_per_hour")} onChange={(value) => setForm({ ...form, max_calls_per_hour: value })} />
        <UserLimitInput id="user-duration" label="Longest call (seconds)" field="max_duration_seconds" value={form.max_duration_seconds} source={sourceOf("max_duration_seconds")} error={problemFor("max_duration_seconds")} onChange={(value) => setForm({ ...form, max_duration_seconds: value })} />
        <div className="ch-limit-field">
          <label htmlFor="user-cost">{`Cost limit per call (${globalDefaults.installation.cost_currency})`}</label>
          <input id="user-cost" inputMode="decimal" placeholder="Inherit" value={form.max_cost_amount} aria-invalid={problemFor("max_cost_amount") ? true : undefined} aria-describedby="user-cost-cap" onChange={(event) => setForm({ ...form, max_cost_amount: event.target.value })} />
          <p id="user-cost-cap" className="ch-limit-cap">{costSource(policy, globalDefaults)}</p>
          {problemFor("max_cost_amount") ? <p role="alert" className="ch-field-error">{problemFor("max_cost_amount")}</p> : null}
        </div>
        <PrefixFields
          allowId="user-allow"
          denyId="user-deny"
          allow={form.allow_prefixes}
          deny={form.deny_prefixes}
          allowError={problemFor("allow_prefixes")}
          denyError={problemFor("deny_prefixes")}
          onAllow={(value) => setForm({ ...form, allow_prefixes: value })}
          onDeny={(value) => setForm({ ...form, deny_prefixes: value })}
        />
        <div className="ch-form-actions">
          <button type="submit" className="ch-button-primary" disabled={busy}>{busy ? "Saving…" : "Save user policy"}</button>
          <button type="button" className="ch-button-secondary" disabled={busy} onClick={() => void save(clearedOverrides(), `Overrides removed for ${username}.`)}>
            Remove all overrides
          </button>
        </div>
      </form>
      <EffectiveSummary effective={effective} />
      <p role="status" className="ch-status">{notice}</p>
      {saveError ? <p role="alert" className="ch-alert">{saveError}</p> : null}
    </section>
  );
}

function UserLimitInput({
  id,
  label,
  field,
  value,
  source,
  error,
  onChange,
}: {
  readonly id: string;
  readonly label: string;
  readonly field: Exclude<LimitField, "max_cost_amount">;
  readonly value: string;
  readonly source: string;
  readonly error: string | undefined;
  readonly onChange: (value: string) => void;
}) {
  const range = LIMIT_RANGES[field];
  return (
    <div className="ch-limit-field">
      <label htmlFor={id}>{label}</label>
      <input
        id={id}
        type="number"
        inputMode="numeric"
        min={range.min}
        max={range.max}
        step={1}
        value={value}
        placeholder="Inherit"
        aria-invalid={error ? true : undefined}
        aria-describedby={`${id}-cap`}
        onChange={(event) => onChange(event.target.value)}
      />
      <p id={`${id}-cap`} className="ch-limit-cap">{source}</p>
      {error ? <p role="alert" className="ch-field-error">{error}</p> : null}
    </div>
  );
}

function installationValue(defaults: CallPolicyDefaults, field: "max_concurrent_calls" | "max_calls_per_hour" | "max_duration_seconds"): number {
  const installation = defaults.installation;
  if (field === "max_concurrent_calls") return installation.user_max_concurrent_calls;
  if (field === "max_calls_per_hour") return installation.user_max_calls_per_hour;
  return installation.max_duration_seconds;
}

function costSource(policy: UserCallPolicy, defaults: CallPolicyDefaults): string {
  if (policy.overrides.max_cost_amount) return `Set for this user: ${policy.overrides.max_cost_amount} ${defaults.installation.cost_currency}`;
  if (defaults.defaults.max_cost_amount) return `From global default: ${defaults.defaults.max_cost_amount} ${defaults.installation.cost_currency}`;
  return defaults.installation.max_cost_amount
    ? `From installation: ${defaults.installation.max_cost_amount} ${defaults.installation.cost_currency}`
    : "No installation cost limit.";
}

function clearedOverrides(): CallPolicyOverrides {
  return {
    max_concurrent_calls: null,
    max_calls_per_hour: null,
    max_duration_seconds: null,
    max_cost_amount: null,
    allow_prefixes: [],
    deny_prefixes: [],
  };
}

function EffectiveSummary({ effective }: { readonly effective: EffectiveCallPolicy }) {
  return (
    <dl className="ch-facts" aria-label="Effective call policy">
      <div><dt>Effective concurrent calls</dt><dd>{effective.max_concurrent_calls}</dd></div>
      <div><dt>Effective calls per hour</dt><dd>{effective.max_calls_per_hour}</dd></div>
      <div><dt>Effective longest call</dt><dd>{`${effective.max_duration_seconds} seconds`}</dd></div>
      <div><dt>Effective cost limit per call</dt><dd>{effective.max_cost_amount ? `${effective.max_cost_amount} ${effective.cost_currency ?? ""}`.trim() : "No cost limit"}</dd></div>
      <div><dt>Allowed prefixes</dt><dd>{effective.allow_prefixes.length === 0 ? "All" : effective.allow_prefixes.join(", ")}</dd></div>
      <div><dt>Denied prefixes</dt><dd>{effective.deny_prefixes.length === 0 ? "None" : effective.deny_prefixes.join(", ")}</dd></div>
    </dl>
  );
}

// --- 4.3 Storage and retention -------------------------------------------

function StorageSection() {
  const [usage, setUsage] = useState<StorageUsage | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  const headingId = useId();

  useEffect(() => {
    let active = true;
    getStorage()
      .then((loaded) => {
        if (!active) return;
        setUsage(loaded);
        setError(null);
      })
      .catch((caught: unknown) => {
        if (active) setError(describeAdminError(caught));
      });
    return () => {
      active = false;
    };
  }, [reloadKey]);

  return (
    <section className="ch-panel" aria-labelledby={headingId}>
      <h2 id={headingId}>Storage and retention</h2>
      {error ? (
        <>
          <p role="alert" className="ch-error">Storage usage could not be loaded.</p>
          <button type="button" onClick={() => { setError(null); setReloadKey((key) => key + 1); }}>Try again</button>
        </>
      ) : usage === null ? (
        <p role="status" aria-busy="true">Loading storage…</p>
      ) : (
        <StorageDetails usage={usage} />
      )}
    </section>
  );
}

function StorageDetails({ usage }: { readonly usage: StorageUsage }) {
  const retention = usage.retention_policy;
  const counts = usage.recordings_by_status;
  return (
    <>
      <div className="ch-stat-grid">
        <div className="ch-stat"><span className="ch-stat-label">Database size</span><strong className="ch-stat-value">{sizeLabel(usage.database_bytes)}</strong></div>
        <div className="ch-stat"><span className="ch-stat-label">Recordings size</span><strong className="ch-stat-value">{sizeLabel(usage.recordings_bytes)}</strong></div>
        <div className="ch-stat"><span className="ch-stat-label">Recording files</span><strong className="ch-stat-value">{usage.recording_files}</strong></div>
      </div>
      <h3>Recordings by status</h3>
      <dl className="ch-counts">
        <div><dt>Recording</dt><dd>{counts.recording}</dd></div>
        <div><dt>Complete</dt><dd>{counts.complete}</dd></div>
        <div><dt>Partial</dt><dd>{counts.partial}</dd></div>
        <div><dt>Failed</dt><dd>{counts.failed}</dd></div>
        <div><dt>Deleted</dt><dd>{counts.deleted}</dd></div>
      </dl>
      <h3>Retention</h3>
      <dl className="ch-facts">
        <div><dt>Recordings kept</dt><dd>{`${retention.recording_default_days} days by default, up to ${retention.recording_max_days}`}</dd></div>
        <div><dt>Transcripts kept</dt><dd>{`${retention.transcript_default_days} days by default, up to ${retention.transcript_max_days}`}</dd></div>
        <div><dt>Audit kept</dt><dd>{`${retention.audit_retention_days} days`}</dd></div>
        <div><dt>Backups kept</dt><dd>{`${retention.backup_retention_days} days`}</dd></div>
        <div><dt>Sweep interval</dt><dd>{`${retention.sweep_interval_seconds} seconds`}</dd></div>
      </dl>
      {usage.last_sweep === null ? (
        <p className="ch-muted">No retention pass has finished yet.</p>
      ) : (
        <dl className="ch-facts" aria-label="Last retention pass">
          <div><dt>Last retention pass</dt><dd><time dateTime={usage.last_sweep.finished_at}>{formatTime(usage.last_sweep.finished_at)}</time></dd></div>
          <div><dt>Recordings deleted</dt><dd>{usage.last_sweep.recordings_deleted}</dd></div>
          <div><dt>Calls purged</dt><dd>{usage.last_sweep.calls_purged}</dd></div>
          <div><dt>Audit log purged</dt><dd>{usage.last_sweep.audit_purged ? "Yes" : "No"}</dd></div>
          <div><dt>Errors</dt><dd>{usage.last_sweep.errors}</dd></div>
        </dl>
      )}
      <p className="ch-muted">Read-only. Set by the operator.</p>
    </>
  );
}

// --- 4.4 Private AI endpoints ----------------------------------------------

const ACCESS_COPY: Readonly<Record<AIEndpointAccess, { readonly heading: string; readonly body: string }>> = {
  all_users: {
    heading: "All users",
    body: "Any user's AI profile can reach a private address on the operator's allowlist.",
  },
  administrators: {
    heading: "Administrators only",
    body: "Only administrator-owned profiles can reach private addresses. This is the default for a new installation. To give users a private gateway, share an administrator-owned profile with them.",
  },
};

function PrivateEndpointSection({ csrfToken }: { readonly csrfToken: string }) {
  const [policy, setPolicy] = useState<AIEndpointPolicy | null>(null);
  const [choice, setChoice] = useState<AIEndpointAccess>("all_users");
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [reloadKey, setReloadKey] = useState(0);
  const headingId = useId();
  const legendId = useId();

  useEffect(() => {
    let active = true;
    getAIEndpointPolicy()
      .then((loaded) => {
        if (!active) return;
        setPolicy(loaded);
        setChoice(loaded.access);
        setError(null);
      })
      .catch((caught: unknown) => {
        if (active) setError(describeAdminError(caught));
      });
    return () => {
      active = false;
    };
  }, [reloadKey]);

  async function save(access: AIEndpointAccess) {
    setBusy(true);
    setError(null);
    setNotice("");
    setConfirming(false);
    try {
      const saved = await putAIEndpointPolicy(csrfToken, access);
      setPolicy(saved);
      setChoice(saved.access);
      setNotice(`Private endpoint access set to ${ACCESS_COPY[access].heading}.`);
    } catch (caught) {
      setError(describeAdminError(caught));
    } finally {
      setBusy(false);
    }
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    // Narrowing access needs an explicit confirmation step; widening does not.
    if (policy !== null && policy.access === "all_users" && choice === "administrators") {
      setConfirming(true);
      return;
    }
    void save(choice);
  }

  if (error && policy === null) {
    return (
      <section className="ch-panel" aria-labelledby={headingId}>
        <h2 id={headingId}>Private AI endpoints</h2>
        <p role="alert" className="ch-error">{error}</p>
        <button type="button" onClick={() => { setError(null); setReloadKey((key) => key + 1); }}>Try again</button>
      </section>
    );
  }
  if (policy === null) {
    return (
      <section className="ch-panel" aria-labelledby={headingId}>
        <h2 id={headingId}>Private AI endpoints</h2>
        <p role="status" aria-busy="true">Loading endpoint policy…</p>
      </section>
    );
  }

  return (
    <section className="ch-panel" aria-labelledby={headingId}>
      <h2 id={headingId}>Private AI endpoints</h2>
      <form onSubmit={handleSubmit}>
        <fieldset className="ch-choice-list">
          <legend id={legendId}>Who can use private AI endpoints</legend>
          {AI_ENDPOINT_ACCESS.map((access) => (
            <label key={access} className="ch-choice">
              <input
                type="radio"
                name="ai-endpoint-access"
                value={access}
                checked={choice === access}
                onChange={() => setChoice(access)}
              />
              <strong>{ACCESS_COPY[access].heading}</strong>
              <p className="ch-muted">{ACCESS_COPY[access].body}</p>
            </label>
          ))}
        </fieldset>
        <button type="submit" className="ch-button-primary" disabled={busy || choice === policy.access}>
          {busy ? "Saving…" : "Save endpoint access"}
        </button>
      </form>
      {confirming ? (
        <ConfirmGroup
          label="Switch private endpoint access to administrators only"
          body="Users whose own AI profiles use a private address will be refused the next time those profiles are used or validated."
          confirmLabel="Switch to administrators only"
          cancelLabel="Keep current setting"
          onConfirm={() => void save("administrators")}
          onCancel={() => {
            setConfirming(false);
            setChoice(policy.access);
          }}
        />
      ) : null}

      <h3>Operator allowlist</h3>
      {policy.allowed_networks.length === 0 ? (
        <p className="ch-muted">No private networks are configured. The operator sets them with CALLHARBOR_AI_PRIVATE_NETWORKS.</p>
      ) : (
        <ul className="ch-scope-list ch-scope-list--compact" aria-label="Operator allowlist">
          {policy.allowed_networks.map((network) => (
            <li key={network}>
              <code>{network}</code>
            </li>
          ))}
        </ul>
      )}
      <p className="ch-muted">The operator&apos;s allowlist sets the outer limit. It cannot be widened here.</p>
      <p role="status" className="ch-status">{notice}</p>
      {error ? <p role="alert" className="ch-alert">{error}</p> : null}
    </section>
  );
}

function formatTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString("en", { dateStyle: "medium", timeStyle: "short" });
}

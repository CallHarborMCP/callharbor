import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { byteLength } from "./profileForm";
import {
  createTelephonyProfile,
  deleteTelephonyProfile,
  describeTelephonyError,
  listTelephonyProfiles,
  telephonyReasonMessage,
  telephonyStatusLabel,
  TELEPHONY_MAX_CONNECTION_ID,
  TELEPHONY_MAX_NAME,
  TelephonyError,
  updateTelephonyProfile,
  validateTelephonyProfile,
  type TelephonyProfile,
  type TelephonyWrite,
} from "./telephonyProfiles";

export interface TelephonyProfileSectionProps {
  readonly csrfToken: string;
}

type Mode = { readonly kind: "list" } | { readonly kind: "create" } | { readonly kind: "edit"; readonly profile: TelephonyProfile };

const E164 = /^\+[1-9][0-9]{6,14}$/;

/** The Telnyx profile section. Keys are write-only: they are never shown again after saving. */
export function TelephonyProfileSection({ csrfToken }: TelephonyProfileSectionProps) {
  const headingId = useId();
  const [profiles, setProfiles] = useState<readonly TelephonyProfile[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [mode, setMode] = useState<Mode>({ kind: "list" });
  const [notice, setNotice] = useState("");
  const [actionError, setActionError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [confirmingId, setConfirmingId] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  const headingRef = useRef<HTMLHeadingElement>(null);
  // Set when the user leaves the form, so focus moves to the list heading once it has rendered.
  const focusHeadingRef = useRef(false);

  useEffect(() => {
    if (mode.kind === "list" && focusHeadingRef.current) {
      focusHeadingRef.current = false;
      headingRef.current?.focus();
    }
  }, [mode.kind]);

  useEffect(() => {
    let active = true;
    listTelephonyProfiles()
      .then((loaded) => {
        if (active) {
          setProfiles(loaded);
          setLoadError(null);
        }
      })
      .catch((caught: unknown) => {
        if (active) setLoadError(describeTelephonyError(caught));
      });
    return () => {
      active = false;
    };
  }, [reloadKey]);

  async function validate(profile: TelephonyProfile) {
    setBusyId(profile.id);
    setActionError(null);
    setNotice("");
    try {
      const result = await validateTelephonyProfile(csrfToken, profile.id);
      setProfiles((current) =>
        current?.map((item) =>
          item.id === profile.id
            ? { ...item, connectivity_status: result.connectivity_status, connectivity_reason: result.connectivity_reason }
            : item,
        ) ?? null,
      );
      setNotice(
        result.connectivity_status === "verified"
          ? `${profile.name} is verified.`
          : `${profile.name} could not be verified. ${telephonyReasonMessage(result.connectivity_reason)}`,
      );
    } catch (caught) {
      // conflict on validate means the profile changed during the check; the stored result was not saved.
      if (caught instanceof TelephonyError && caught.code === "conflict") {
        setActionError("The profile changed while it was being validated. Validate it again.");
        setReloadKey((key) => key + 1);
      } else {
        setActionError(describeTelephonyError(caught));
      }
    } finally {
      setBusyId(null);
    }
  }

  async function remove(profile: TelephonyProfile) {
    setBusyId(profile.id);
    setActionError(null);
    setNotice("");
    try {
      await deleteTelephonyProfile(csrfToken, profile.id);
      setConfirmingId(null);
      setProfiles((current) => current?.filter((item) => item.id !== profile.id) ?? null);
      setNotice(`${profile.name} was deleted.`);
    } catch (caught) {
      setConfirmingId(null);
      // The server reports an in-use delete as conflict with the detail "referenced by calls",
      // so a generic conflict is not mistaken for an in-use delete.
      const detail = caught instanceof TelephonyError ? caught.detail : "";
      const inUse = caught instanceof TelephonyError && caught.code === "conflict" && detail.includes("referenced by calls");
      setActionError(inUse ? "This Telnyx profile is used by a call and cannot be deleted. Wait until no call uses it, then try again." : describeTelephonyError(caught));
    } finally {
      setBusyId(null);
    }
  }

  function onSaved(saved: TelephonyProfile, created: boolean) {
    setMode({ kind: "list" });
    setNotice(created ? `Created ${saved.name}.` : `Saved ${saved.name}. Validate the connection again.`);
    setReloadKey((key) => key + 1);
    // Focus moves to the list heading after save, as it does in the AI section.
    focusHeadingRef.current = true;
  }

  if (mode.kind === "create" || mode.kind === "edit") {
    // The form is the labelled region here, named by its own visible title. The list heading is not shown in this mode.
    return (
      <section className="ch-panel">
        <TelephonyForm
          key={mode.kind === "edit" ? mode.profile.id : "new"}
          csrfToken={csrfToken}
          profile={mode.kind === "edit" ? mode.profile : null}
          onSaved={onSaved}
          onCancel={() => {
            focusHeadingRef.current = true;
            setMode({ kind: "list" });
          }}
        />
      </section>
    );
  }

  return (
    <section aria-labelledby={headingId} className="ch-panel">
      <div className="ch-section-head">
        <h2 id={headingId} ref={headingRef} tabIndex={-1}>Telnyx profiles</h2>
        <button type="button" className="ch-button-primary" onClick={() => setMode({ kind: "create" })}>
          New Telnyx profile
        </button>
      </div>
      <p className="ch-muted">Telnyx profiles hold the account keys and phone number that place calls. Keys are never shown after you save them.</p>

      <p role="status" className="ch-status">{notice}</p>
      {actionError ? <p role="alert" className="ch-alert">{actionError}</p> : null}

      {loadError ? (
        <>
          <p role="alert" className="ch-alert">{loadError}</p>
          <button type="button" onClick={() => { setLoadError(null); setProfiles(null); setReloadKey((key) => key + 1); }}>
            Try again
          </button>
        </>
      ) : profiles === null ? (
        <p aria-busy="true">Loading Telnyx profiles...</p>
      ) : profiles.length === 0 ? (
        <div className="ch-empty">
          <p>You have no Telnyx profiles yet.</p>
          <p className="ch-muted">Add a profile with your Telnyx API key, connection ID and caller number.</p>
        </div>
      ) : (
        <ul className="ch-profile-list" aria-label="Telnyx profiles">
          {profiles.map((profile) => (
            <TelephonyItem
              key={profile.id}
              profile={profile}
              busy={busyId === profile.id}
              anyBusy={busyId !== null}
              confirming={confirmingId === profile.id}
              onEdit={() => setMode({ kind: "edit", profile })}
              onValidate={() => void validate(profile)}
              onStartDelete={() => {
                setActionError(null);
                setNotice("");
                setConfirmingId(profile.id);
              }}
              onCancelDelete={() => setConfirmingId(null)}
              onConfirmDelete={() => void remove(profile)}
            />
          ))}
        </ul>
      )}
    </section>
  );
}

function TelephonyItem({
  profile,
  busy,
  anyBusy,
  confirming,
  onEdit,
  onValidate,
  onStartDelete,
  onCancelDelete,
  onConfirmDelete,
}: {
  readonly profile: TelephonyProfile;
  readonly busy: boolean;
  readonly anyBusy: boolean;
  readonly confirming: boolean;
  readonly onEdit: () => void;
  readonly onValidate: () => void;
  readonly onStartDelete: () => void;
  readonly onCancelDelete: () => void;
  readonly onConfirmDelete: () => void;
}) {
  const titleId = useId();
  const granted = profile.access === "granted";
  const statusClass = profile.connectivity_status === "verified" ? "ch-badge ch-badge--ended" : profile.connectivity_status === "failed" ? "ch-badge ch-badge--failed" : "ch-badge ch-badge--outcome-unknown";
  return (
    <li className="ch-profile">
      <div className="ch-profile-main">
        <p className="ch-profile-name" id={titleId}>
          {profile.name}
        </p>
        <div className="ch-badges">
          <span className="ch-badge ch-badge--default">{granted ? "Shared by administrator" : "Owner"}</span>
          <span className={statusClass}>{telephonyStatusLabel(profile.connectivity_status)}</span>
        </div>
        <dl className="ch-profile-facts">
          <div>
            <dt>Caller number</dt>
            <dd>{profile.caller_number}</dd>
          </div>
          {granted ? null : (
            <div>
              <dt>Connection ID</dt>
              <dd>{profile.connection_id ?? ""}</dd>
            </div>
          )}
        </dl>
        {profile.connectivity_status === "failed" ? (
          <p className="ch-alert ch-profile-reason">{telephonyReasonMessage(profile.connectivity_reason)}</p>
        ) : null}
      </div>

      {granted ? (
        <p className="ch-muted">An administrator shared this profile with you. You cannot change it.</p>
      ) : (
        <div className="ch-profile-actions" role="group" aria-labelledby={titleId}>
          <button type="button" onClick={onValidate} disabled={anyBusy}>
            {busy ? "Validating..." : "Validate connection"}
          </button>
          <button type="button" onClick={onEdit} disabled={anyBusy}>
            Edit
          </button>
          <button type="button" className="ch-button-danger-quiet" onClick={onStartDelete} disabled={anyBusy}>
            Delete
          </button>
        </div>
      )}

      {confirming ? (
        <div className="ch-grant-confirm" role="group" aria-label={`Confirm deleting ${profile.name}`}>
          <p>Delete {profile.name}? Its stored keys are removed. This cannot be undone.</p>
          <div className="ch-form-actions">
            <button type="button" className="ch-button-danger" onClick={onConfirmDelete} disabled={busy}>
              Delete profile
            </button>
            <button type="button" onClick={onCancelDelete}>
              Keep profile
            </button>
          </div>
        </div>
      ) : null}
    </li>
  );
}

function TelephonyForm({
  csrfToken,
  profile,
  onSaved,
  onCancel,
}: {
  readonly csrfToken: string;
  readonly profile: TelephonyProfile | null;
  readonly onSaved: (profile: TelephonyProfile, created: boolean) => void;
  readonly onCancel: () => void;
}) {
  const ids = useId();
  const [name, setName] = useState(profile?.name ?? "");
  const [callerNumber, setCallerNumber] = useState(profile?.caller_number ?? "");
  const [connectionId, setConnectionId] = useState(profile?.connection_id ?? "");
  const [apiKey, setApiKey] = useState("");
  const [webhookKey, setWebhookKey] = useState("");
  const [removeWebhook, setRemoveWebhook] = useState(false);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [serverError, setServerError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const editing = profile !== null;
  const id = (suffix: string) => `${ids}-${suffix}`;

  function check(): Record<string, string> {
    const found: Record<string, string> = {};
    // The server limits name and connection ID in bytes (len), so the client counts bytes too.
    if (name.trim() === "") {
      found.name = "Enter a profile name.";
    } else if (byteLength(name.trim()) > TELEPHONY_MAX_NAME) {
      found.name = `The name must be at most ${TELEPHONY_MAX_NAME} bytes.`;
    }
    if (!E164.test(callerNumber.trim())) found.callerNumber = "Enter the caller number in international format, such as +15550001234.";
    if (connectionId.trim() === "") {
      found.connectionId = "Enter the Telnyx connection ID.";
    } else if (byteLength(connectionId.trim()) > TELEPHONY_MAX_CONNECTION_ID) {
      found.connectionId = `The connection ID must be at most ${TELEPHONY_MAX_CONNECTION_ID} bytes.`;
    }
    if (!editing && apiKey.trim() === "") found.apiKey = "Enter the Telnyx API key.";
    return found;
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const found = check();
    setErrors(found);
    setServerError(null);
    if (Object.keys(found).length > 0) return;
    const write: { -readonly [K in keyof TelephonyWrite]: TelephonyWrite[K] } = {
      name: name.trim(),
      caller_number: callerNumber.trim(),
      connection_id: connectionId.trim(),
    };
    if (apiKey.trim() !== "") write.api_key = apiKey.trim();
    if (removeWebhook) {
      write.webhook_public_key = null;
    } else if (webhookKey.trim() !== "") {
      write.webhook_public_key = webhookKey.trim();
    }
    setBusy(true);
    try {
      const saved = profile ? await updateTelephonyProfile(csrfToken, profile.id, write) : await createTelephonyProfile(csrfToken, write);
      onSaved(saved, !editing);
    } catch (caught) {
      setServerError(describeTelephonyError(caught));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="ch-form" onSubmit={handleSubmit} noValidate aria-labelledby={id("title")}>
      <h2 id={id("title")}>{editing ? `Edit ${profile.name}` : "New Telnyx profile"}</h2>
      {editing ? <p className="ch-muted ch-hint">Saving resets the connection status to Not checked. Validate the connection after you save.</p> : null}

      <div className="ch-form-grid">
        <div className="ch-field ch-form-field">
          <label htmlFor={id("name")}>Name</label>
          <input id={id("name")} autoComplete="off" value={name} onChange={(event) => setName(event.target.value)} aria-invalid={errors.name ? true : undefined} aria-describedby={errors.name ? id("name-error") : undefined} />
          {errors.name ? <p id={id("name-error")} className="ch-field-error">{errors.name}</p> : null}
        </div>
        <div className="ch-field ch-form-field">
          <label htmlFor={id("caller")}>Caller number</label>
          <input id={id("caller")} type="tel" autoComplete="off" placeholder="+15550001234" value={callerNumber} onChange={(event) => setCallerNumber(event.target.value)} aria-invalid={errors.callerNumber ? true : undefined} aria-describedby={errors.callerNumber ? id("caller-error") : undefined} />
          {errors.callerNumber ? <p id={id("caller-error")} className="ch-field-error">{errors.callerNumber}</p> : null}
        </div>
        <div className="ch-field ch-form-field">
          <label htmlFor={id("connection")}>Connection ID</label>
          <input id={id("connection")} autoComplete="off" spellCheck={false} value={connectionId} onChange={(event) => setConnectionId(event.target.value)} aria-invalid={errors.connectionId ? true : undefined} aria-describedby={errors.connectionId ? id("connection-error") : undefined} />
          {errors.connectionId ? <p id={id("connection-error")} className="ch-field-error">{errors.connectionId}</p> : null}
        </div>
        <div className="ch-field ch-form-field">
          <label htmlFor={id("api-key")}>Telnyx API key</label>
          <input id={id("api-key")} type="password" autoComplete="new-password" value={apiKey} onChange={(event) => setApiKey(event.target.value)} aria-invalid={errors.apiKey ? true : undefined} aria-describedby={`${id("api-key-hint")}${errors.apiKey ? ` ${id("api-key-error")}` : ""}`} />
          <p id={id("api-key-hint")} className="ch-muted ch-field-hint">
            {editing ? "Key stored. Leave the field blank to keep it. It is never shown again." : "Stored encrypted on the server. It is never shown again."}
          </p>
          {errors.apiKey ? <p id={id("api-key-error")} className="ch-field-error">{errors.apiKey}</p> : null}
        </div>
        <div className="ch-field ch-form-field">
          <label htmlFor={id("webhook")}>Webhook public key</label>
          <input id={id("webhook")} autoComplete="off" spellCheck={false} disabled={removeWebhook} value={webhookKey} onChange={(event) => setWebhookKey(event.target.value)} aria-describedby={id("webhook-hint")} />
          <p id={id("webhook-hint")} className="ch-muted ch-field-hint">
            {removeWebhook ? "The webhook public key will be removed when you save." : "Optional. The base64 Ed25519 public key that Telnyx shows. Stored, and never shown again."}
          </p>
          {editing ? (
            <button type="button" className="ch-link-button ch-link-danger" onClick={() => setRemoveWebhook((value) => !value)}>
              {removeWebhook ? "Keep webhook public key" : "Remove webhook public key"}
            </button>
          ) : null}
        </div>
      </div>

      {serverError ? <p role="alert" className="ch-alert">{serverError}</p> : null}

      <div className="ch-form-actions">
        <button type="submit" className="ch-button-primary" disabled={busy}>
          {busy ? "Saving..." : editing ? "Save changes" : "Create profile"}
        </button>
        <button type="button" className="ch-button-secondary" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

import { useCallback, useEffect, useId, useRef, useState } from "react";
import { ownValue } from "../lib/ownKey";
import { AIProfileForm } from "./AIProfileForm";
import { NO_DEFAULT_WARNING, needsDefault } from "./profileForm";
import {
  AIProfileError,
  connectivityBadge,
  connectivityReasonMessage,
  deleteAIProfile,
  describeProfileError,
  listAIProfiles,
  PROTOCOL_LABELS,
  setDefaultAIProfile,
  validateAIProfile,
  type AIProfile,
} from "./profiles";

export interface AIProfileListProps {
  readonly csrfToken: string;
}

type Mode = { readonly kind: "list" } | { readonly kind: "create" } | { readonly kind: "edit"; readonly profile: AIProfile };

const IN_USE_HINT = " Wait until no call uses it, then try again.";

function formatChecked(value: string | null): string {
  if (value === null) return "Never";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "Unknown";
  return date.toLocaleString("en", { dateStyle: "medium", timeStyle: "short" });
}

/** Maps a connectivity status to the existing badge modifier, so the text carries the meaning. */
function statusBadgeClass(status: AIProfile["connectivity_status"]): string {
  if (status === "verified") return "ch-badge ch-badge--ended";
  if (status === "failed") return "ch-badge ch-badge--failed";
  return "ch-badge ch-badge--outcome-unknown";
}

/** The AI profiles section: the owner's profiles, plus create and edit. Keys and header values are never shown. */
export function AIProfileList({ csrfToken }: AIProfileListProps) {
  const [profiles, setProfiles] = useState<readonly AIProfile[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [mode, setMode] = useState<Mode>({ kind: "list" });
  const [notice, setNotice] = useState("");
  const [actionError, setActionError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [confirmingId, setConfirmingId] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  const headingRef = useRef<HTMLHeadingElement>(null);
  const headingId = useId();
  const sharedHeadingId = useId();
  // Set when the user leaves the form, so focus moves to the list heading once it has rendered.
  const focusHeadingRef = useRef(false);

  useEffect(() => {
    if (mode.kind === "list" && focusHeadingRef.current) {
      focusHeadingRef.current = false;
      headingRef.current?.focus();
    }
  }, [mode.kind]);

  const reload = useCallback(() => setReloadKey((key) => key + 1), []);

  useEffect(() => {
    let active = true;
    listAIProfiles()
      .then((loaded) => {
        if (!active) return;
        setProfiles(loaded);
        setLoadError(null);
      })
      .catch((caught: unknown) => {
        if (active) setLoadError(describeProfileError(caught));
      });
    return () => {
      active = false;
    };
  }, [reloadKey]);

  function showAction(message: string) {
    setNotice("");
    setActionError(message);
  }

  async function validate(profile: AIProfile) {
    setBusyId(profile.id);
    setActionError(null);
    setNotice("");
    try {
      const result = await validateAIProfile(csrfToken, profile.id);
      setProfiles((current) => current?.map((item) => (item.id === profile.id ? patchStatus(item, result.connectivity_status, result.connectivity_reason, result.checked_at) : item)) ?? null);
      setNotice(
        result.connectivity_status === "verified"
          ? `${profile.name} is verified.`
          : `${profile.name} could not be verified. ${connectivityReasonMessage(result.connectivity_reason)}`,
      );
    } catch (caught) {
      if (caught instanceof AIProfileError && caught.code === "conflict") {
        // The profile was edited during the check. The stale result was not stored, so reload the list.
        showAction("The profile changed during the check, so the result was not saved. Validate again.");
        reload();
      } else {
        showAction(describeProfileError(caught));
      }
    } finally {
      setBusyId(null);
    }
  }

  async function makeDefault(profile: AIProfile) {
    setBusyId(profile.id);
    setActionError(null);
    setNotice("");
    try {
      await setDefaultAIProfile(csrfToken, profile.id);
      setNotice(`${profile.name} is now your default AI profile.`);
      reload();
    } catch (caught) {
      showAction(describeProfileError(caught));
    } finally {
      setBusyId(null);
    }
  }

  async function remove(profile: AIProfile) {
    setBusyId(profile.id);
    setActionError(null);
    setNotice("");
    try {
      await deleteAIProfile(csrfToken, profile.id);
      setConfirmingId(null);
      setProfiles((current) => current?.filter((item) => item.id !== profile.id) ?? null);
      setNotice(`${profile.name} was deleted.`);
    } catch (caught) {
      setConfirmingId(null);
      // A delete can only return conflict for an in-use profile, so conflict here means in use.
      const inUse = caught instanceof AIProfileError && caught.code === "conflict";
      showAction(inUse ? `${describeProfileError(caught)}${IN_USE_HINT}` : describeProfileError(caught));
    } finally {
      setBusyId(null);
    }
  }

  function onSaved(saved: AIProfile, created: boolean) {
    setMode({ kind: "list" });
    setNotice(created ? `Created ${saved.name}.` : `Saved ${saved.name}.`);
    reload();
    focusHeadingRef.current = true;
  }

  if (mode.kind === "create" || mode.kind === "edit") {
    // The form is the labelled region here: it is named by its own visible title. The list heading is not shown in this mode, so it is not referenced.
    return (
      <section className="ch-panel">
        <AIProfileForm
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
        <h2 id={headingId} ref={headingRef} tabIndex={-1}>
          Your AI profiles
        </h2>
        <button type="button" className="ch-button-primary" onClick={() => setMode({ kind: "create" })}>
          New AI profile
        </button>
      </div>
      <p className="ch-muted">
        A call uses your default profile, or your only profile. Each profile connects to one voice provider over WebSocket.
      </p>

      <p role="status" className="ch-status">{notice}</p>
      {actionError ? <p role="alert" className="ch-alert">{actionError}</p> : null}
      {profiles !== null && needsDefault(ownedOnly(profiles)) ? (
        <p role="alert" className="ch-alert">
          {NO_DEFAULT_WARNING}
        </p>
      ) : null}

      {loadError ? (
        <>
          <p role="alert" className="ch-alert">{loadError}</p>
          <button type="button" onClick={() => { setLoadError(null); setProfiles(null); reload(); }}>
            Try again
          </button>
        </>
      ) : profiles === null ? (
        <p aria-busy="true">Loading AI profiles...</p>
      ) : ownedOnly(profiles).length === 0 && sharedWithYou(profiles).length === 0 ? (
        <div className="ch-empty">
          <p>You have no AI profiles yet.</p>
          <p className="ch-muted">Create a profile with the voice provider endpoint, model and voice you want to use for calls.</p>
        </div>
      ) : (
        <ul className="ch-profile-list" aria-label="AI profiles">
          {ownedOnly(profiles).map((profile) => (
            <ProfileItem
              key={profile.id}
              profile={profile}
              busy={busyId === profile.id}
              anyBusy={busyId !== null}
              confirming={confirmingId === profile.id}
              onEdit={() => setMode({ kind: "edit", profile })}
              onValidate={() => void validate(profile)}
              onDefault={() => void makeDefault(profile)}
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

      {profiles !== null && sharedWithYou(profiles).length > 0 ? (
        <section aria-labelledby={sharedHeadingId}>
          <h2 id={sharedHeadingId}>Shared with you</h2>
          <p className="ch-muted">An administrator shared this profile with you. Your calls can use it, but you cannot change it.</p>
          <ul className="ch-profile-list" aria-label="Shared with you">
            {sharedWithYou(profiles).map((profile) => (
              <SharedProfileItem key={profile.id} profile={profile} />
            ))}
          </ul>
        </section>
      ) : null}
    </section>
  );
}

/** Profiles the caller owns. A list entry with no access value is an owner entry, as before. */
function ownedOnly(profiles: readonly AIProfile[]): readonly AIProfile[] {
  return profiles.filter((profile) => profile.access !== "granted");
}

/** Profiles an administrator shared with the caller. They are read-only and have no actions. */
function sharedWithYou(profiles: readonly AIProfile[]): readonly AIProfile[] {
  return profiles.filter((profile) => profile.access === "granted");
}

/**
 * A profile shared by an administrator. The list gives only non-secret fields for these,
 * so this card renders no endpoint, headers, key state or instructions.
 */
function SharedProfileItem({ profile }: { readonly profile: AIProfile }) {
  const titleId = useId();
  return (
    <li className="ch-profile">
      <div className="ch-profile-main">
        <p className="ch-profile-name" id={titleId}>
          {profile.name}
        </p>
        <div className="ch-badges">
          <span className="ch-badge ch-badge--default">Shared by administrator</span>
          <span className="ch-badge">{ownValue(PROTOCOL_LABELS, profile.protocol) ?? "Unknown protocol"}</span>
          {profile.is_installation_default ? <span className="ch-badge">Installation default</span> : null}
        </div>
        <dl className="ch-profile-facts">
          <div>
            <dt>Model</dt>
            <dd>{profile.model}</dd>
          </div>
          <div>
            <dt>Voice</dt>
            <dd>{profile.voice}</dd>
          </div>
          <div>
            <dt>Last checked</dt>
            <dd>{formatChecked(profile.connectivity_checked_at)}</dd>
          </div>
        </dl>
      </div>
    </li>
  );
}

function patchStatus(profile: AIProfile, status: AIProfile["connectivity_status"], reason: string, checked: string): AIProfile {
  return { ...profile, connectivity_status: status, connectivity_reason: reason, connectivity_checked_at: checked };
}

function ProfileItem({
  profile,
  busy,
  anyBusy,
  confirming,
  onEdit,
  onValidate,
  onDefault,
  onStartDelete,
  onCancelDelete,
  onConfirmDelete,
}: {
  readonly profile: AIProfile;
  readonly busy: boolean;
  readonly anyBusy: boolean;
  readonly confirming: boolean;
  readonly onEdit: () => void;
  readonly onValidate: () => void;
  readonly onDefault: () => void;
  readonly onStartDelete: () => void;
  readonly onCancelDelete: () => void;
  readonly onConfirmDelete: () => void;
}) {
  const titleId = useId();
  return (
    <li className="ch-profile">
      <div className="ch-profile-main">
        <p className="ch-profile-name" id={titleId}>
          {profile.name}
        </p>
        <div className="ch-badges">
          <span className="ch-badge">{ownValue(PROTOCOL_LABELS, profile.protocol) ?? "Unknown protocol"}</span>
          {profile.is_default ? <span className="ch-badge ch-badge--default">Default</span> : null}
          <span className={statusBadgeClass(profile.connectivity_status)}>{connectivityBadge(profile.connectivity_status)}</span>
        </div>
        <dl className="ch-profile-facts">
          <div>
            <dt>Model</dt>
            <dd>{profile.model}</dd>
          </div>
          <div>
            <dt>Voice</dt>
            <dd>{profile.voice}</dd>
          </div>
          <div>
            <dt>Last checked</dt>
            <dd>{formatChecked(profile.connectivity_checked_at)}</dd>
          </div>
        </dl>
        {profile.connectivity_status === "failed" ? (
          <p className="ch-alert ch-profile-reason">{connectivityReasonMessage(profile.connectivity_reason)}</p>
        ) : null}
        {profile.has_api_key === false ? (
          <p role="note" className="ch-inline-note ch-warn-note">
            No API key is stored. Calls that use this profile are refused until you add a key.
          </p>
        ) : null}
      </div>

      <div className="ch-profile-actions" role="group" aria-labelledby={titleId}>
        <button type="button" onClick={onValidate} disabled={anyBusy}>
          {busy ? "Validating..." : "Validate connection"}
        </button>
        <button type="button" onClick={onEdit} disabled={anyBusy}>
          Edit
        </button>
        {profile.is_default ? null : (
          <button type="button" onClick={onDefault} disabled={anyBusy}>
            Set as default
          </button>
        )}
        <button type="button" className="ch-button-danger-quiet" onClick={onStartDelete} disabled={anyBusy}>
          Delete
        </button>
      </div>

      {confirming ? (
        <div className="ch-grant-confirm" role="group" aria-label={`Confirm deleting ${profile.name}`}>
          <p>Delete {profile.name}? Its stored key and headers are removed. This cannot be undone.</p>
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

import { useEffect, useId, useState, type FormEvent } from "react";
import { AdminApiError, describeAdminError } from "./adminClient";
import { getAIProfileDefault, putAIProfileDefault } from "./policies";
import { grantProfile, listGrants, revokeProfileGrant, type ProfileGrant, type ProfileKind } from "./sharing";
import { listUsers, type ManagedUser } from "../identity/users";
import { listAIProfiles, type AIProfile } from "../identity/profiles";
import { listTelephonyProfiles, type TelephonyProfile } from "../identity/telephonyProfiles";
import { ConfirmGroup } from "./ConfirmGroup";

export interface SharingViewProps {
  readonly csrfToken: string;
}

/** The Sharing area: the installation default AI profile, then sharing for each profile the administrator owns. */
export function SharingView({ csrfToken }: SharingViewProps) {
  const [users, setUsers] = useState<readonly ManagedUser[] | null>(null);
  const [aiProfiles, setAIProfiles] = useState<readonly AIProfile[] | null>(null);
  const [telephonyProfiles, setTelephonyProfiles] = useState<readonly TelephonyProfile[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);

  useEffect(() => {
    let active = true;
    Promise.all([listUsers(), listAIProfiles(), listTelephonyProfiles()])
      .then(([loadedUsers, loadedAI, loadedTelephony]) => {
        if (!active) return;
        setUsers(loadedUsers);
        setAIProfiles(loadedAI);
        setTelephonyProfiles(loadedTelephony);
        setLoadError(null);
      })
      .catch((caught: unknown) => {
        if (active) setLoadError(describeAdminError(caught));
      });
    return () => {
      active = false;
    };
  }, [reloadKey]);

  if (loadError) {
    return (
      <section className="ch-panel">
        <p role="alert" className="ch-alert">{loadError}</p>
        <button type="button" onClick={() => { setLoadError(null); setReloadKey((key) => key + 1); }}>Try again</button>
      </section>
    );
  }
  if (users === null || aiProfiles === null || telephonyProfiles === null) {
    return <p role="status" aria-busy="true">Loading sharing…</p>;
  }

  // Grants can be made only to active users. Stopping a share works for any user.
  const activeUsers = users.filter((user) => user.active);
  const ownedAI = aiProfiles.filter((profile) => profile.access !== "granted");
  const ownedTelephony = telephonyProfiles.filter((profile) => profile.access === "owner");

  return (
    <>
      <InstallationDefault csrfToken={csrfToken} aiProfiles={ownedAI} />
      <ProfileSharingSection
        csrfToken={csrfToken}
        title="Your Telnyx profiles"
        kind="telephony"
        profiles={ownedTelephony.map((profile) => ({ id: profile.id, name: profile.name, badge: "Telnyx", note: "Keys are never shown here." }))}
        emptyText="You have no Telnyx profiles to share. Create one on AI profiles first."
        users={users}
        activeUsers={activeUsers}
      />
      <ProfileSharingSection
        csrfToken={csrfToken}
        title="Your AI profiles"
        kind="ai"
        profiles={ownedAI.map((profile) => ({
          id: profile.id,
          name: profile.name,
          badge: profile.protocol,
          isDefault: profile.is_default,
          chatgpt: profile.credential_source === "chatgpt",
        }))}
        emptyText="You have no AI profiles to share. Create one on AI profiles first."
        users={users}
        activeUsers={activeUsers}
      />
    </>
  );
}

// --- 5.1 Installation default ----------------------------------------------

function InstallationDefault({ csrfToken, aiProfiles }: { readonly csrfToken: string; readonly aiProfiles: readonly AIProfile[] }) {
  const [current, setCurrent] = useState<string | null | undefined>(undefined);
  const [choice, setChoice] = useState<string>("");
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const headingId = useId();
  const selectId = useId();
  const hintId = useId();

  useEffect(() => {
    let active = true;
    getAIProfileDefault()
      .then((loaded) => {
        if (!active) return;
        setCurrent(loaded.profile_id);
        setChoice(loaded.profile_id ?? "");
      })
      .catch((caught: unknown) => {
        if (active) setError(describeAdminError(caught));
      });
    return () => {
      active = false;
    };
  }, []);

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBusy(true);
    setError(null);
    setNotice("");
    const profileId = choice === "" ? null : choice;
    try {
      const saved = await putAIProfileDefault(csrfToken, profileId);
      setCurrent(saved.profile_id);
      setChoice(saved.profile_id ?? "");
      const name = aiProfiles.find((profile) => profile.id === saved.profile_id)?.name;
      setNotice(name ? `Installation default set to ${name}.` : "Installation default cleared.");
    } catch (caught) {
      setError(describeDefaultError(caught));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="ch-panel" aria-labelledby={headingId}>
      <h2 id={headingId}>Installation default AI profile</h2>
      {current === undefined && error === null ? <p role="status" aria-busy="true">Loading…</p> : null}
      {current !== undefined ? (
        <form onSubmit={(event) => void handleSubmit(event)}>
          <div className="ch-field">
            <label htmlFor={selectId}>Installation default AI profile</label>
            <p id={hintId} className="ch-field-hint">Setting the default does not grant the profile to anyone. Share it below to let users use it.</p>
            <select id={selectId} value={choice} aria-describedby={hintId} onChange={(event) => setChoice(event.target.value)}>
              <option value="">No default</option>
              {aiProfiles.map((profile) => (
                <option key={profile.id} value={profile.id} disabled={profile.credential_source === "chatgpt" && profile.id !== current}>
                  {profile.credential_source === "chatgpt" ? `${profile.name} (ChatGPT account)` : profile.name}
                </option>
              ))}
            </select>
          </div>
          <button type="submit" className="ch-button-primary" disabled={busy || choice === (current ?? "")}>
            {busy ? "Saving…" : "Save default"}
          </button>
        </form>
      ) : null}
      <p role="status" className="ch-status">{notice}</p>
      {error ? <p role="alert" className="ch-alert">{error}</p> : null}
    </section>
  );
}

// --- 5.2 Per-profile sharing ----------------------------------------------

interface SharedProfileRow {
  readonly id: string;
  readonly name: string;
  readonly badge: string;
  readonly isDefault?: boolean;
  readonly note?: string;
  /** A ChatGPT-account profile. The server refuses to share it or make it the installation default. */
  readonly chatgpt?: boolean;
}

/** The fixed explanation for a ChatGPT-account profile. The server's text is never displayed. */
export const CHATGPT_SHARING_EXPLANATION = "ChatGPT-account profiles cannot be shared or used as the installation default.";

function ProfileSharingSection({
  csrfToken,
  title,
  kind,
  profiles,
  emptyText,
  users,
  activeUsers,
}: {
  readonly csrfToken: string;
  readonly title: string;
  readonly kind: ProfileKind;
  readonly profiles: readonly SharedProfileRow[];
  readonly emptyText: string;
  readonly users: readonly ManagedUser[];
  readonly activeUsers: readonly ManagedUser[];
}) {
  const headingId = useId();
  return (
    <section className="ch-panel" aria-labelledby={headingId}>
      <h2 id={headingId}>{title}</h2>
      {profiles.length === 0 ? (
        <p className="ch-muted">{emptyText}</p>
      ) : (
        <ul className="ch-profile-list" aria-label={title}>
          {profiles.map((profile) => (
            <SharedProfile
              key={profile.id}
              csrfToken={csrfToken}
              kind={kind}
              profile={profile}
              users={users}
              activeUsers={activeUsers}
            />
          ))}
        </ul>
      )}
    </section>
  );
}

function SharedProfile({
  csrfToken,
  kind,
  profile,
  users,
  activeUsers,
}: {
  readonly csrfToken: string;
  readonly kind: ProfileKind;
  readonly profile: SharedProfileRow;
  readonly users: readonly ManagedUser[];
  readonly activeUsers: readonly ManagedUser[];
}) {
  const [open, setOpen] = useState(false);
  // A ChatGPT-account profile is never shared. Its row explains that and offers no share control.
  const canShare = profile.chatgpt !== true;
  const [grants, setGrants] = useState<readonly ProfileGrant[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [shareUserId, setShareUserId] = useState("");
  const [stopping, setStopping] = useState<ProfileGrant | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  const titleId = useId();
  const panelId = useId();
  const selectId = useId();

  useEffect(() => {
    if (!open) return;
    let active = true;
    listGrants(kind, profile.id)
      .then((loaded) => {
        if (!active) return;
        setGrants(loaded);
        setError(null);
      })
      .catch((caught: unknown) => {
        if (active) setError(describeAdminError(caught));
      });
    return () => {
      active = false;
    };
  }, [open, kind, profile.id, reloadKey]);

  const usernameOf = (userId: string) => users.find((user) => user.id === userId)?.username ?? "Unknown user";
  const granted = new Set((grants ?? []).map((grant) => grant.user_id));
  const shareable = activeUsers.filter((user) => !granted.has(user.id));

  async function share(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (shareUserId === "") return;
    setBusy(true);
    setError(null);
    setNotice("");
    try {
      await grantProfile(csrfToken, kind, profile.id, shareUserId);
      setNotice(`${profile.name} is now shared with ${usernameOf(shareUserId)}.`);
      setShareUserId("");
      setReloadKey((key) => key + 1);
    } catch (caught) {
      setError(sharingError(caught));
    } finally {
      setBusy(false);
    }
  }

  async function stop(grant: ProfileGrant) {
    setBusy(true);
    setError(null);
    setNotice("");
    try {
      await revokeProfileGrant(csrfToken, kind, profile.id, grant.user_id);
      setStopping(null);
      setNotice(`${profile.name} is no longer shared with ${usernameOf(grant.user_id)}.`);
      setReloadKey((key) => key + 1);
    } catch (caught) {
      setStopping(null);
      setError(sharingError(caught));
    } finally {
      setBusy(false);
    }
  }

  return (
    <li className="ch-profile">
      <div className="ch-profile-main">
        <p className="ch-profile-name" id={titleId}>{profile.name}</p>
        <div className="ch-badges">
          <span className="ch-badge">{profile.badge}</span>
          {profile.isDefault ? <span className="ch-badge ch-badge--default">Default</span> : null}
        </div>
        {profile.note ? <p className="ch-muted">{profile.note}</p> : null}
        {canShare ? null : <p className="ch-muted">{CHATGPT_SHARING_EXPLANATION}</p>}
      </div>
      {canShare ? (
        <div className="ch-profile-actions">
          <button type="button" aria-expanded={open} aria-controls={panelId} onClick={() => setOpen((value) => !value)}>
            {open ? "Hide sharing" : "Share with users"}
          </button>
        </div>
      ) : null}
      <div id={panelId} hidden={!open || !canShare}>
        {open && canShare ? (
          <>
            {grants === null && !error ? <p role="status" aria-busy="true">Loading sharing…</p> : null}
            {grants !== null ? (
              grants.length === 0 ? (
                <p className="ch-muted">Not shared with anyone yet.</p>
              ) : (
                <ul className="ch-grant-list" aria-label={`Users ${profile.name} is shared with`}>
                  {grants.map((grant) => (
                    <li key={grant.user_id} className="ch-grant">
                      <div className="ch-grant-main">
                        <p className="ch-grant-name">{usernameOf(grant.user_id)}</p>
                        <p className="ch-grant-dates ch-muted">{`Shared ${formatDay(grant.created_at)}`}</p>
                      </div>
                      {stopping?.user_id === grant.user_id ? (
                        <ConfirmGroup
                          label={`Stop sharing ${profile.name} with ${usernameOf(grant.user_id)}`}
                          body={`Stop sharing ${profile.name} with ${usernameOf(grant.user_id)}? Their new calls will not use it. Calls already in progress are not affected.`}
                          confirmLabel="Stop sharing"
                          cancelLabel="Keep sharing"
                          busy={busy}
                          onConfirm={() => void stop(grant)}
                          onCancel={() => setStopping(null)}
                        />
                      ) : (
                        <button type="button" className="ch-button-danger-quiet ch-grant-action" disabled={busy} onClick={() => setStopping(grant)}>
                          {`Stop sharing with ${usernameOf(grant.user_id)}`}
                        </button>
                      )}
                    </li>
                  ))}
                </ul>
              )
            ) : null}
            {grants !== null ? (
              shareable.length === 0 ? (
                <p className="ch-muted">Every active user already has access.</p>
              ) : (
                <form onSubmit={(event) => void share(event)} className="ch-form-actions">
                  <label htmlFor={selectId}>User to share with</label>
                  <select id={selectId} value={shareUserId} onChange={(event) => setShareUserId(event.target.value)}>
                    <option value="">Choose a user</option>
                    {shareable.map((user) => (
                      <option key={user.id} value={user.id}>{user.username}</option>
                    ))}
                  </select>
                  <button type="submit" className="ch-button-primary" disabled={busy || shareUserId === ""}>Share with user</button>
                </form>
              )
            ) : null}
            <p role="status" className="ch-status">{notice}</p>
            {error ? <p role="alert" className="ch-alert">{error}</p> : null}
          </>
        ) : null}
      </div>
    </li>
  );
}

/**
 * The copy for a failed grant change. A 400 is the server refusing a ChatGPT-account profile, so it gets the
 * fixed explanation. Every other failure keeps the generic grant copy. The server's own text is never shown.
 */
function sharingError(caught: unknown): string {
  if (isInvalidInput(caught)) return CHATGPT_SHARING_EXPLANATION;
  return "Sharing could not be changed. Try again.";
}

/** The installation default refuses a ChatGPT-account profile with 400, so that case gets the same explanation. */
function describeDefaultError(caught: unknown): string {
  if (isInvalidInput(caught)) return CHATGPT_SHARING_EXPLANATION;
  return describeAdminError(caught);
}

function isInvalidInput(caught: unknown): boolean {
  return caught instanceof AdminApiError && caught.code === "invalid_input";
}

function formatDay(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "recently";
  return date.toLocaleDateString("en", { dateStyle: "medium" });
}

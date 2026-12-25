import { useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { MAX_PASSWORD_LENGTH, MIN_PASSWORD_LENGTH, USERNAME_PATTERN } from "./api";
import { OIDCRequestError, unlinkUserOIDC } from "./oidc";
import { createUser, listUsers, resetPassword, updateUser, UserAdminError, type ManagedUser, type Role } from "./users";
import { revokeUserSessions } from "../admin/users";
import { ConfirmGroup } from "../admin/ConfirmGroup";
import { ownValue } from "../lib/ownKey";
import { PHONE_QUERY, useMediaQuery } from "../shell/useMediaQuery";

export interface UserAdminProps {
  readonly csrfToken: string;
  readonly currentUserId: string;
}

const messages: Record<string, string> = {
  username_taken: "That username is already taken.",
  invalid_input: "The username, password or role was rejected. Check the requirements and try again.",
  last_admin: "At least one active administrator must remain.",
  forbidden: "You are not allowed to make that change.",
  not_found: "That user no longer exists. Refresh the list.",
  network: "The server could not be reached. Check your connection and try again.",
  password_required: "This user has no password. Reset their password first, then unlink SSO.",
  internal: "Something went wrong. Try again.",
};

const REVOKE_FAILED = "Access could not be revoked. Try again.";
const SELF_HINT = "You cannot change your own role or status. Another administrator must do it.";

function describe(error: unknown): string {
  // OIDC answers 404 not_found when the provider is disabled, while the user still exists, so it is not "no longer exists".
  if (error instanceof OIDCRequestError && error.code === "not_found") return messages.internal;
  const code = error instanceof UserAdminError || error instanceof OIDCRequestError ? error.code : "internal";
  return ownValue(messages, code) ?? messages.internal;
}

function plural(count: number, one: string, many: string): string {
  return `${count} ${count === 1 ? one : many}`;
}

function formatCount(count: number | undefined): string {
  return count === undefined ? "—" : String(count);
}

export function UserAdmin({ csrfToken, currentUserId }: UserAdminProps) {
  const [users, setUsers] = useState<ManagedUser[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [reloadKey, setReloadKey] = useState(0);
  const [confirmingId, setConfirmingId] = useState<string | null>(null);
  const phone = useMediaQuery(PHONE_QUERY);

  useEffect(() => {
    let active = true;
    listUsers()
      .then((loaded) => {
        if (!active) return;
        setUsers(loaded);
        setLoadError(null);
      })
      .catch((caught: unknown) => {
        if (active) setLoadError(describe(caught));
      });
    return () => {
      active = false;
    };
  }, [reloadKey]);

  /** Runs a change and reports whether it succeeded, so a row can close its form only after success. */
  async function run(action: () => Promise<void>, success: string): Promise<boolean> {
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      await action();
      setNotice(success);
      setReloadKey((key) => key + 1);
      return true;
    } catch (caught) {
      setError(describe(caught));
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function revoke(user: ManagedUser) {
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const result = await revokeUserSessions(csrfToken, user.id);
      setConfirmingId(null);
      setNotice(
        `Revoked ${plural(result.sessions_revoked, "session", "sessions")} and ${plural(result.oauth_grants_revoked, "connected app", "connected apps")} for ${user.username}.`,
      );
      setReloadKey((key) => key + 1);
    } catch {
      // The confirm stays open so the administrator can try again or keep access.
      setError(REVOKE_FAILED);
    } finally {
      setBusy(false);
    }
  }

  const rows = users?.map((user) => (
    <UserRow
      key={user.id}
      user={user}
      phone={phone}
      isSelf={user.id === currentUserId}
      disabled={busy}
      confirming={confirmingId === user.id}
      onChangeRole={(role) => run(() => updateUser(csrfToken, user.id, { role }), `Role updated for ${user.username}.`)}
      onToggleActive={() =>
        run(
          () => updateUser(csrfToken, user.id, { active: !user.active }),
          `${user.username} ${user.active ? "deactivated" : "activated"}.`,
        )
      }
      onResetPassword={(password) =>
        run(() => resetPassword(csrfToken, user.id, password), `Password reset for ${user.username}. Their sessions were revoked.`)
      }
      onUnlinkSSO={() => run(() => unlinkUserOIDC(user.id, csrfToken), `Linked sign-in removed for ${user.username}.`)}
      onStartRevoke={() => setConfirmingId(user.id)}
      onCancelRevoke={() => setConfirmingId(null)}
      onConfirmRevoke={() => void revoke(user)}
    />
  ));

  return (
    <section aria-labelledby="all-users-heading">
      <h2 id="all-users-heading">All users</h2>
      {error ? <p role="alert" className="ch-error">{error}</p> : null}
      {notice ? <p role="status" className="ch-status">{notice}</p> : null}
      {loadError ? (
        <div role="alert" className="ch-error">
          <p>The users list could not be loaded.</p>
          <p>{loadError}</p>
          <button type="button" onClick={() => setReloadKey((key) => key + 1)}>
            Try again
          </button>
        </div>
      ) : null}
      {users === null && loadError === null ? <p role="status" aria-busy="true">Loading users…</p> : null}
      {users !== null && phone ? <ul className="ch-profile-list" aria-label="Users">{rows}</ul> : null}
      {users !== null && !phone ? (
        <div className="ch-table-wrap" role="region" aria-label="Users. Scroll sideways to see more." tabIndex={0}>
          <table>
            <caption className="sr-only">Users</caption>
            <thead>
              <tr>
                <th scope="col">Username</th>
                <th scope="col">Role</th>
                <th scope="col">Status</th>
                <th scope="col">Sessions</th>
                <th scope="col">Connected apps</th>
                <th scope="col">Actions</th>
              </tr>
            </thead>
            <tbody>{rows}</tbody>
          </table>
        </div>
      ) : null}
      <CreateUserForm
        disabled={busy}
        onCreate={(input) =>
          run(async () => {
            await createUser(csrfToken, input);
          }, `Created user ${input.username}.`)
        }
      />
    </section>
  );
}

interface UserRowProps {
  readonly user: ManagedUser;
  readonly phone: boolean;
  readonly isSelf: boolean;
  readonly disabled: boolean;
  readonly confirming: boolean;
  readonly onChangeRole: (role: Role) => void;
  readonly onToggleActive: () => void;
  readonly onResetPassword: (password: string) => Promise<boolean>;
  readonly onUnlinkSSO: () => void;
  readonly onStartRevoke: () => void;
  readonly onCancelRevoke: () => void;
  readonly onConfirmRevoke: () => void;
}

function UserRow({
  user,
  phone,
  isSelf,
  disabled,
  confirming,
  onChangeRole,
  onToggleActive,
  onResetPassword,
  onUnlinkSSO,
  onStartRevoke,
  onCancelRevoke,
  onConfirmRevoke,
}: UserRowProps) {
  const [resetOpen, setResetOpen] = useState(false);
  const [password, setPassword] = useState("");
  const [passwordError, setPasswordError] = useState<string | null>(null);
  const revokeTrigger = useRef<HTMLButtonElement>(null);
  const resetTrigger = useRef<HTMLButtonElement>(null);
  const resetInput = useRef<HTMLInputElement>(null);
  const wasConfirming = useRef(false);
  const nextRole: Role = user.role === "admin" ? "user" : "admin";
  const status = user.active ? "Active" : "Deactivated";
  const selfHintId = `self-hint-${user.id}`;
  const resetPanelId = `reset-${user.id}`;

  // Escape or Keep access closes the confirm; focus returns to the trigger that opened it.
  useEffect(() => {
    if (wasConfirming.current && !confirming) revokeTrigger.current?.focus();
    wasConfirming.current = confirming;
  }, [confirming]);

  // Opening the reset form moves focus to its field. Closing it returns focus to the disclosure button.
  // The return happens after the commit, because the button is disabled while a save is running.
  const returnResetFocus = useRef(false);
  useEffect(() => {
    if (resetOpen) {
      resetInput.current?.focus();
    } else if (returnResetFocus.current) {
      returnResetFocus.current = false;
      resetTrigger.current?.focus();
    }
  }, [resetOpen]);

  function closeReset() {
    returnResetFocus.current = true;
    setResetOpen(false);
    setPassword("");
    setPasswordError(null);
  }

  async function handleReset(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (password.length < MIN_PASSWORD_LENGTH || password.length > MAX_PASSWORD_LENGTH) {
      setPasswordError(`Password must be ${MIN_PASSWORD_LENGTH} to ${MAX_PASSWORD_LENGTH} characters.`);
      return;
    }
    setPasswordError(null);
    // Only a successful reset closes the form; a failure keeps the typed value so it can be retried.
    if (await onResetPassword(password)) closeReset();
  }

  function handleResetKeyDown(event: KeyboardEvent<HTMLFormElement>) {
    if (event.key === "Escape") {
      event.stopPropagation();
      closeReset();
    }
  }

  const actions = (
    <>
      <div className="ch-profile-actions">
        <button
          type="button"
          aria-label={user.role === "admin" ? `Make user: ${user.username}` : `Make admin: ${user.username}`}
          aria-describedby={isSelf ? selfHintId : undefined}
          disabled={disabled || isSelf}
          onClick={() => onChangeRole(nextRole)}
        >
          {user.role === "admin" ? "Make user" : "Make admin"}
        </button>
        <button
          type="button"
          aria-label={user.active ? `Deactivate ${user.username}` : `Activate ${user.username}`}
          aria-describedby={isSelf ? selfHintId : undefined}
          disabled={disabled || isSelf}
          onClick={onToggleActive}
        >
          {user.active ? "Deactivate" : "Activate"}
        </button>
        {user.oidc_linked === true ? (
          <button type="button" aria-label={`Unlink SSO for ${user.username}`} disabled={disabled} onClick={onUnlinkSSO}>
            Unlink SSO
          </button>
        ) : null}
        {isSelf ? null : (
          <button
            ref={revokeTrigger}
            type="button"
            className="ch-button-danger-quiet"
            aria-label={`Revoke sessions and app access for ${user.username}`}
            disabled={disabled}
            onClick={onStartRevoke}
          >
            Revoke sessions and app access
          </button>
        )}
        <button
          ref={resetTrigger}
          type="button"
          aria-label={`Reset password for ${user.username}`}
          aria-expanded={resetOpen}
          aria-controls={resetPanelId}
          disabled={disabled}
          onClick={() => setResetOpen((open) => !open)}
        >
          Reset password
        </button>
      </div>
      {isSelf ? (
        <p id={selfHintId} className="ch-field-hint">
          {SELF_HINT}
        </p>
      ) : null}
      {confirming ? (
        <ConfirmGroup
          label={`Revoke sessions and app access for ${user.username}`}
          body={`End all of ${user.username}'s web sessions and connected app access. They must sign in again and reconnect any app. This cannot be undone.`}
          confirmLabel="Revoke sessions and app access"
          cancelLabel="Keep access"
          busy={disabled}
          onConfirm={onConfirmRevoke}
          onCancel={onCancelRevoke}
        />
      ) : null}
      {resetOpen ? (
        <form id={resetPanelId} className="ch-form ch-row-reset" onSubmit={handleReset} onKeyDown={handleResetKeyDown} noValidate>
          <div className="ch-field">
            <label htmlFor={`${resetPanelId}-input`}>New password for {user.username}</label>
            <input
              id={`${resetPanelId}-input`}
              ref={resetInput}
              type="password"
              autoComplete="new-password"
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              aria-describedby={passwordError ? `${resetPanelId}-error` : undefined}
            />
          </div>
          {passwordError ? (
            <p id={`${resetPanelId}-error`} role="alert" className="ch-field-error">
              {passwordError}
            </p>
          ) : null}
          <div className="ch-form-actions">
            <button type="submit" disabled={disabled}>
              Save password
            </button>
            <button type="button" className="ch-button-secondary" onClick={closeReset} disabled={disabled}>
              Cancel
            </button>
          </div>
        </form>
      ) : null}
    </>
  );

  const sessions = isSelf ? "Your session" : formatCount(user.active_sessions);
  const apps = isSelf ? "—" : formatCount(user.oauth_connections);
  const name = `${user.username}${isSelf ? " (you)" : ""}`;

  if (phone) {
    return (
      <li className="ch-profile">
        <div className="ch-profile-main">
          <p className="ch-profile-name">{name}</p>
          <div className="ch-badges">
            <span className="ch-badge">{user.role}</span>
            <span className="ch-badge">{status}</span>
            {user.oidc_linked === true ? <span className="ch-badge">Linked to SSO</span> : null}
          </div>
          <dl className="ch-profile-facts">
            <div>
              <dt>Sessions</dt>
              <dd>{sessions}</dd>
            </div>
            <div>
              <dt>Connected apps</dt>
              <dd>{apps}</dd>
            </div>
          </dl>
        </div>
        {actions}
      </li>
    );
  }

  return (
    <tr>
      <td>{name}</td>
      <td>{user.role}</td>
      <td>
        {status}
        {user.oidc_linked === true ? <span> · Linked to SSO</span> : null}
      </td>
      <td>{sessions}</td>
      <td>{apps}</td>
      <td className="ch-actions-cell">{actions}</td>
    </tr>
  );
}

interface CreateUserFormProps {
  readonly disabled: boolean;
  readonly onCreate: (input: { username: string; password: string; role: Role }) => void;
}

function CreateUserForm({ disabled, onCreate }: CreateUserFormProps) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [role, setRole] = useState<Role>("user");
  const [error, setError] = useState<string | null>(null);

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!USERNAME_PATTERN.test(username)) {
      setError("Use 1 to 64 letters, numbers, dots, underscores or hyphens.");
      return;
    }
    if (password.length < MIN_PASSWORD_LENGTH || password.length > MAX_PASSWORD_LENGTH) {
      setError(`Password must be ${MIN_PASSWORD_LENGTH} to ${MAX_PASSWORD_LENGTH} characters.`);
      return;
    }
    setError(null);
    onCreate({ username, password, role });
    setUsername("");
    setPassword("");
  }

  return (
    <section aria-labelledby="create-user-heading" className="ch-panel ch-create-user">
      <h2 id="create-user-heading">Create user</h2>
      <form className="ch-form" onSubmit={handleSubmit} noValidate>
        <div className="ch-field">
          <label htmlFor="new-username">Username</label>
          <input id="new-username" autoComplete="off" value={username} onChange={(event) => setUsername(event.target.value)} />
        </div>
        <div className="ch-field">
          <label htmlFor="new-password">Initial password</label>
          <input
            id="new-password"
            type="password"
            autoComplete="new-password"
            value={password}
            onChange={(event) => setPassword(event.target.value)}
          />
        </div>
        <div className="ch-field">
          <label htmlFor="new-role">Role</label>
          <select id="new-role" value={role} onChange={(event) => setRole(event.target.value as Role)}>
            <option value="user">User</option>
            <option value="admin">Administrator</option>
          </select>
        </div>
        {error ? <p role="alert">{error}</p> : null}
        <button type="submit" disabled={disabled}>Create user</button>
      </form>
    </section>
  );
}

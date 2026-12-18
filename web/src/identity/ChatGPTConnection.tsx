import { useEffect, useId, useState, type FormEvent } from "react";
import {
  CHATGPT_SECTION_ID,
  CHATGPT_USAGE_URL,
  ChatGPTError,
  describeChatGPTError,
  disconnectChatGPT,
  finishChatGPTSignIn,
  getChatGPTConnection,
  startChatGPTAuthorization,
  UNCONFIRMED_REVOCATION_MESSAGE,
  type ChatGPTAuthorization,
  type ChatGPTConnection as Connection,
} from "./chatgpt";

export interface ChatGPTConnectionProps {
  readonly csrfToken: string;
}

/** The status sentence, shown in the live region and under the heading. Plain English, never provider text. */
const STATUS_TEXT: Record<Connection["status"], string> = {
  not_connected: "Not connected. Sign in with ChatGPT to let ChatGPT-backed AI profiles use your account.",
  connected: "Connected.",
  reauth_required: "Your ChatGPT sign-in has expired. Reconnect to keep using ChatGPT-backed AI profiles.",
  plan_usage_disabled: "Your ChatGPT sign-in did not grant plan usage. Reconnect and allow CallHarbor to use your ChatGPT plan.",
  disconnected: "Disconnected. Sign in with ChatGPT to connect again.",
};

/** Plain text for the time an attempt stops being valid. */
function formatTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "soon";
  return date.toLocaleTimeString("en", { hour: "numeric", minute: "2-digit" });
}

/**
 * The ChatGPT account section. The browser opens ChatGPT's sign-in page in a new tab. ChatGPT then sends the
 * browser to a local address that will not load, so the user copies that address back here. The server
 * validates it and keeps the tokens; this page never sees a token or an identifier.
 */
export function ChatGPTConnection({ csrfToken }: ChatGPTConnectionProps) {
  const headingId = `${CHATGPT_SECTION_ID}-heading`;
  const statusId = useId();
  const [connection, setConnection] = useState<Connection | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [actionError, setActionError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState<ChatGPTAuthorization | null>(null);
  const [callbackUrl, setCallbackUrl] = useState("");
  const [confirming, setConfirming] = useState(false);
  const [reloadKey, setReloadKey] = useState(0);
  useEffect(() => {
    let active = true;
    getChatGPTConnection()
      .then((loaded) => {
        if (!active) return;
        setConnection(loaded);
        setLoadError(null);
      })
      .catch((caught: unknown) => {
        if (active) setLoadError(describeChatGPTError(caught));
      });
    return () => {
      active = false;
    };
  }, [reloadKey]);

  function reset() {
    setAttempt(null);
    setCallbackUrl("");
    setActionError(null);
  }

  async function startSignIn() {
    setBusy(true);
    setNotice("");
    setActionError(null);
    try {
      const started = await startChatGPTAuthorization(csrfToken);
      setAttempt(started);
      // noopener and noreferrer keep the ChatGPT page from reaching this page. With noopener the browser
      // always returns null here, so the paste-back panel carries a direct link as well.
      window.open(started.authorization_url, "_blank", "noopener,noreferrer");
    } catch (caught) {
      setActionError(describeChatGPTError(caught));
    } finally {
      setBusy(false);
    }
  }

  async function finishSignIn(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const address = callbackUrl.trim();
    if (address === "") {
      setActionError("Paste the full address from the browser's address bar.");
      return;
    }
    setBusy(true);
    setNotice("");
    setActionError(null);
    try {
      const saved = await finishChatGPTSignIn(csrfToken, address);
      setConnection(saved);
      reset();
      setNotice(saved.email ? `Connected as ${saved.email}.` : "Connected.");
    } catch (caught) {
      setActionError(describeChatGPTError(caught));
      // The server consumes the attempt before it contacts the provider, so any HTTP answer (including 503)
      // ends it. Only a network failure, where no answer arrived, keeps the attempt and the typed address.
      const noResponse = caught instanceof ChatGPTError && caught.code === "network";
      if (!noResponse) {
        setAttempt(null);
        setCallbackUrl("");
      }
    } finally {
      setBusy(false);
    }
  }

  async function disconnect() {
    setBusy(true);
    setNotice("");
    setActionError(null);
    try {
      const result = await disconnectChatGPT(csrfToken);
      setConnection(result.connection);
      setConfirming(false);
      if (result.remote_revocation === "unconfirmed") {
        setActionError(UNCONFIRMED_REVOCATION_MESSAGE);
      } else {
        setNotice("Disconnected. ChatGPT-backed AI profiles can no longer make calls until you connect again.");
      }
    } catch (caught) {
      setConfirming(false);
      setActionError(describeChatGPTError(caught));
    } finally {
      setBusy(false);
    }
  }

  const connected = connection?.status === "connected";
  const needsSignIn = connection !== null && !connected;
  const primaryLabel = connection?.status === "reauth_required" || connection?.status === "plan_usage_disabled" ? "Reconnect" : "Continue with ChatGPT";

  return (
    <section className="ch-panel" aria-labelledby={headingId} id={CHATGPT_SECTION_ID}>
      <h2 id={headingId} tabIndex={-1}>
        ChatGPT account
      </h2>

      {loadError ? (
        <>
          <p role="alert" className="ch-alert">{loadError}</p>
          <button type="button" onClick={() => { setLoadError(null); setReloadKey((key) => key + 1); }}>
            Try again
          </button>
        </>
      ) : connection === null ? (
        <p aria-busy="true">Loading ChatGPT account...</p>
      ) : (
        <>
          <p id={statusId}>{STATUS_TEXT[connection.status]}</p>
          {connected ? (
            <dl className="ch-profile-facts">
              <div>
                <dt>Account</dt>
                <dd>{connection.email ?? "Email not shared"}</dd>
              </div>
              <div>
                <dt>Plan usage</dt>
                <dd>
                  <a href={CHATGPT_USAGE_URL} target="_blank" rel="noopener noreferrer">Usage</a>
                  <span className="ch-muted"> (opens ChatGPT in a new tab)</span>
                </dd>
              </div>
            </dl>
          ) : null}

          {needsSignIn && attempt === null ? (
            <button type="button" className="ch-button-primary" onClick={() => void startSignIn()} disabled={busy} aria-describedby={statusId}>
              {busy ? "Opening ChatGPT..." : primaryLabel}
            </button>
          ) : null}

          {attempt !== null ? (
            <form className="ch-form" onSubmit={(event) => void finishSignIn(event)} noValidate aria-labelledby={`${statusId}-steps`}>
              <h3 id={`${statusId}-steps`}>Finish signing in</h3>
              <ol className="ch-muted">
                <li>On the ChatGPT page, sign in and approve access. A new tab opened for this.</li>
                <li>
                  After you approve, the browser tries to open a page at <code>http://127.0.0.1:1455/auth/callback</code>. That page will not load. This is expected.
                </li>
                <li>Copy the full address from the browser&apos;s address bar, and paste it below.</li>
              </ol>
              <p className="ch-muted">
                Did the new tab not open?{" "}
                <a href={attempt.authorization_url} target="_blank" rel="noopener noreferrer">Open the ChatGPT sign-in page</a>
              </p>
              <div className="ch-field ch-form-field">
                <label htmlFor={`${statusId}-callback`}>Callback address</label>
                <input
                  id={`${statusId}-callback`}
                  type="text"
                  autoComplete="off"
                  spellCheck={false}
                  value={callbackUrl}
                  onChange={(event) => setCallbackUrl(event.target.value)}
                  aria-invalid={actionError ? true : undefined}
                  aria-describedby={`${statusId}-expiry`}
                />
                <p id={`${statusId}-expiry`} className="ch-muted ch-field-hint">
                  This sign-in attempt stops being valid at {formatTime(attempt.expires_at)}. The address starts with http://127.0.0.1:1455/auth/callback.
                </p>
              </div>
              <div className="ch-form-actions">
                <button type="submit" className="ch-button-primary" disabled={busy}>
                  {busy ? "Finishing sign-in..." : "Finish sign-in"}
                </button>
                <button type="button" className="ch-button-secondary" disabled={busy} onClick={() => { reset(); }}>
                  Cancel
                </button>
              </div>
            </form>
          ) : null}

          {connection.status !== "not_connected" && connection.status !== "disconnected" && attempt === null ? (
            <div className="ch-profile-actions">
              <button type="button" className="ch-button-danger-quiet" onClick={() => setConfirming(true)} disabled={busy}>
                Disconnect
              </button>
            </div>
          ) : null}

          {confirming ? (
            <div className="ch-grant-confirm" role="group" aria-label="Confirm disconnecting ChatGPT">
              <p>
                Disconnect your ChatGPT account? ChatGPT-backed AI profiles will stop working until you connect again. Also remove CallHarbor from ChatGPT Settings if ChatGPT does not confirm the removal.
              </p>
              <div className="ch-form-actions">
                <button type="button" className="ch-button-danger" onClick={() => void disconnect()} disabled={busy}>
                  Disconnect ChatGPT
                </button>
                <button type="button" onClick={() => setConfirming(false)} disabled={busy}>
                  Keep connected
                </button>
              </div>
            </div>
          ) : null}

          <p className="ch-muted ch-field-hint">
            OpenAI has not verified that voice calls work through a ChatGPT plan. Validating a profile reports the real result.
          </p>
        </>
      )}

      <p role="status" className="ch-status">{notice}</p>
      {actionError ? <p role="alert" className="ch-alert">{actionError}</p> : null}
    </section>
  );
}

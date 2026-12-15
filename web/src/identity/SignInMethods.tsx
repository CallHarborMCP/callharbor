import { useEffect, useState, type FormEvent } from "react";
import { ownValue } from "../lib/ownKey";
import {
  listOIDCProviders,
  OIDCRequestError,
  oidcErrorMessage,
  readAndClearQueryParam,
  startOIDCLink,
  unlinkOwnOIDC,
  type OIDCProvider,
} from "./oidc";

export interface SignInMethodsProps {
  readonly csrfToken: string;
  readonly linked: boolean;
  readonly onLinkedChange: (linked: boolean) => void;
}

const unlinkMessages: Record<string, string> = {
  password_required:
    "Set a password before removing the linked sign-in, so you can still sign in to CallHarbor.",
  unauthenticated: "Your session ended. Sign in again.",
  csrf_invalid: "Your session changed. Reload the page and try again.",
};

// SignInMethods lists the optional identity providers for the signed-in user.
// Linking re-checks the password on the server, and unlinking is refused if
// the account would have no password to sign in with.
export function SignInMethods({ csrfToken, linked, onLinkedChange }: SignInMethodsProps) {
  const [providers, setProviders] = useState<readonly OIDCProvider[]>([]);
  // Callback flags are read once on the first render and removed from the
  // address bar, so a refresh does not repeat them.
  const [status, setStatus] = useState<string | null>(() =>
    readAndClearQueryParam("oidc_linked") === "1" ? "Sign-in method linked to your account." : null,
  );
  const [error, setError] = useState<string | null>(() => oidcErrorMessage(readAndClearQueryParam("oidc_error")));
  const [busy, setBusy] = useState(false);
  const [linkTarget, setLinkTarget] = useState<OIDCProvider | null>(null);
  const [password, setPassword] = useState("");

  useEffect(() => {
    let active = true;
    void listOIDCProviders().then((list) => {
      if (active) {
        setProviders(list);
      }
    });
    return () => {
      active = false;
    };
  }, []);

  if (providers.length === 0 && !linked) {
    return null;
  }

  async function startLink(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (linkTarget === null) {
      return;
    }
    if (password.length === 0) {
      setError("Enter your current password to link this sign-in method.");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const url = await startOIDCLink(linkTarget.id, password, csrfToken);
      setPassword("");
      window.location.href = url;
    } catch (caught) {
      setBusy(false);
      setError(caught instanceof OIDCRequestError && caught.code === "password_invalid"
        ? "That password is not correct."
        : "The sign-in method could not be linked. Try again.");
    }
  }

  async function unlink() {
    setBusy(true);
    setError(null);
    setStatus(null);
    try {
      await unlinkOwnOIDC(csrfToken);
      onLinkedChange(false);
      setStatus("Linked sign-in method removed.");
    } catch (caught) {
      const code = caught instanceof OIDCRequestError ? caught.code : "internal";
      setError(ownValue(unlinkMessages, code) ?? "The sign-in method could not be removed. Try again.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section aria-labelledby="sign-in-methods-heading" className="ch-panel">
      <h2 id="sign-in-methods-heading">Sign-in methods</h2>
      <p className="ch-muted">
        Linking adds an identity provider account you can use to sign in. Your password keeps working.
      </p>

      {status ? <p role="status">{status}</p> : null}
      {error ? <p role="alert">{error}</p> : null}

      {linked ? (
        <div className="ch-setting">
          <p>An identity provider account is linked to your CallHarbor account.</p>
          <button type="button" onClick={() => void unlink()} disabled={busy}>
            Unlink identity provider
          </button>
        </div>
      ) : null}

      {!linked && providers.length > 0 ? (
        <div className="ch-setting">
          {linkTarget === null ? (
            providers.map((provider) => (
              <p key={provider.id}>
                <button type="button" onClick={() => setLinkTarget(provider)} disabled={busy}>
                  {`Link ${provider.display_name}`}
                </button>
              </p>
            ))
          ) : (
            <form onSubmit={(event) => void startLink(event)} noValidate>
              <div>
                <label htmlFor="link-password">{`Current password to link ${linkTarget.display_name}`}</label>
                <input
                  id="link-password"
                  name="password"
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  onChange={(event) => setPassword(event.target.value)}
                />
              </div>
              <button type="submit" disabled={busy}>
                {busy ? "Redirecting..." : `Continue to ${linkTarget.display_name}`}
              </button>
              <button
                type="button"
                onClick={() => {
                  setLinkTarget(null);
                  setPassword("");
                  setError(null);
                }}
                disabled={busy}
              >
                Cancel
              </button>
            </form>
          )}
        </div>
      ) : null}
    </section>
  );
}

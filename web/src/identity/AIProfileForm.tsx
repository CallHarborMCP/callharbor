import { useId, useState, type FormEvent, type ReactNode } from "react";
import {
  buildWrite,
  byteLength,
  CHATGPT_DEFAULT_ENDPOINT,
  CHATGPT_PROTOCOL,
  draftFromProfile,
  emptyDraft,
  hasDraftErrors,
  validateDraft,
  type HeaderDraft,
  type ProfileDraft,
  type ProfileDraftErrors,
} from "./profileForm";
import {
  createAIProfile,
  describeProfileError,
  HANDSHAKE_MAX_SECONDS,
  HANDSHAKE_MIN_SECONDS,
  MAX_INSTRUCTIONS,
  PROTOCOL_LABELS,
  updateAIProfile,
  type AIProfile,
  type AIProtocol,
  type CredentialSource,
} from "./profiles";
import { ChatGPTModelField } from "./ChatGPTModelField";

export interface AIProfileFormProps {
  readonly csrfToken: string;
  /** The profile being edited, or null to create one. */
  readonly profile: AIProfile | null;
  readonly onSaved: (profile: AIProfile, created: boolean) => void;
  readonly onCancel: () => void;
}

const timeoutHint = `From ${HANDSHAKE_MIN_SECONDS} to ${HANDSHAKE_MAX_SECONDS} seconds. The default is 10.`;

const CREDENTIAL_OPTIONS: readonly { readonly value: CredentialSource; readonly label: string; readonly hint: string }[] = [
  { value: "api_key", label: "API key", hint: "Store an API key on this server for this profile." },
  { value: "chatgpt", label: "ChatGPT account", hint: "Use the ChatGPT account you sign in with. No API key is stored." },
];

/** aria-invalid and aria-describedby for a control, from its hint and error text. */
function fieldProps(id: string, hint: string | undefined, error: string | undefined) {
  const describedBy = describedByIds(id, hint, error);
  return {
    "aria-invalid": error ? (true as const) : undefined,
    "aria-describedby": describedBy,
  };
}

/** The create and edit form for one AI profile. Stored keys and header values are never loaded into it. */
export function AIProfileForm({ csrfToken, profile, onSaved, onCancel }: AIProfileFormProps) {
  const ids = useId();
  const [draft, setDraft] = useState<ProfileDraft>(() => (profile ? draftFromProfile(profile) : emptyDraft()));
  const [errors, setErrors] = useState<ProfileDraftErrors>({});
  const [serverError, setServerError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const editing = profile !== null;
  const isChatGPT = draft.credentialSource === "chatgpt";
  const protocolChanged = profile !== null && draft.protocol !== profile.protocol;
  const id = (name: string) => `${ids}-${name}`;

  function update(patch: Partial<ProfileDraft>) {
    setDraft((current) => ({ ...current, ...patch }));
  }

  /**
   * Switching to ChatGPT forces GPT-Live and pre-fills the documented endpoint when it is empty. Switching
   * back to an API key keeps the GPT-Live protocol the form now shows; the user can change it. A typed key
   * stays in the draft but is never sent while ChatGPT is chosen.
   */
  function selectCredentials(source: CredentialSource) {
    if (source === "chatgpt") {
      update({
        credentialSource: "chatgpt",
        protocol: CHATGPT_PROTOCOL,
        endpoint: draft.endpoint.trim() === "" ? CHATGPT_DEFAULT_ENDPOINT : draft.endpoint,
      });
    } else {
      // The discovered list belongs to the ChatGPT account, so an API-key profile's model is always typed.
      update({ credentialSource: "api_key", modelSource: "manual" });
    }
  }

  function setHeaders(headers: HeaderDraft[]) {
    update({ headers });
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const found = validateDraft(draft);
    setErrors(found);
    setServerError(null);
    if (hasDraftErrors(found)) {
      return;
    }
    setBusy(true);
    try {
      const write = buildWrite(draft);
      const saved = profile
        ? await updateAIProfile(csrfToken, profile.id, write)
        : await createAIProfile(csrfToken, write);
      onSaved(saved, !editing);
    } catch (caught) {
      setServerError(describeProfileError(caught));
    } finally {
      setBusy(false);
    }
  }

  const headerRows = draft.headers ?? [];

  return (
    <form className="ch-form" onSubmit={handleSubmit} noValidate aria-labelledby={id("title")}>
      <h2 id={id("title")}>{editing ? `Edit ${profile.name}` : "New AI profile"}</h2>
      {editing ? (
        <p className="ch-muted ch-hint">Saving resets the connection status to Not checked. Validate the connection after you save.</p>
      ) : null}

      <div className="ch-form-grid">
        <Field id={id("name")} label="Name" error={errors.name}>
          <input id={id("name")} autoComplete="off" value={draft.name} onChange={(event) => update({ name: event.target.value })} {...fieldProps(id("name"), undefined, errors.name)} />
        </Field>

        <fieldset className="ch-choice-list ch-form-field" aria-describedby={id("credentials-hint")}>
          <legend>Credentials</legend>
          <p id={id("credentials-hint")} className="ch-muted ch-field-hint">
            Use an API key stored on this server, or the ChatGPT account you sign in with.
          </p>
          {CREDENTIAL_OPTIONS.map((option) => (
            <label key={option.value} className="ch-choice">
              <input
                type="radio"
                name={id("credentials")}
                value={option.value}
                checked={draft.credentialSource === option.value}
                onChange={() => selectCredentials(option.value)}
              />
              <strong>{option.label}</strong>
              <p className="ch-muted">{option.hint}</p>
            </label>
          ))}
        </fieldset>

        <Field id={id("protocol")} label="Protocol" error={undefined}>
          <select
            id={id("protocol")}
            value={draft.protocol}
            disabled={isChatGPT}
            aria-describedby={isChatGPT ? id("protocol-hint") : id("protocol-transport")}
            onChange={(event) => update({ protocol: event.target.value as AIProtocol })}
          >
            {(Object.keys(PROTOCOL_LABELS) as AIProtocol[]).map((value) => (
              <option key={value} value={value}>
                {PROTOCOL_LABELS[value]}
              </option>
            ))}
          </select>
          {isChatGPT ? (
            <p id={id("protocol-hint")} className="ch-muted ch-field-hint">
              A ChatGPT account uses GPT-Live over WebSocket. The protocol is fixed for this credential choice.
            </p>
          ) : (
            <p id={id("protocol-transport")} className="ch-muted ch-field-hint">Transport: WebSocket. This is the only transport CallHarbor uses for AI voice today.</p>
          )}
          {protocolChanged ? (
            <p className="ch-inline-note ch-warn-note" role="note">
              Changing the protocol resets this profile&apos;s connection check. Validate the connection again before you rely on it.
            </p>
          ) : null}
        </Field>

        <Field id={id("endpoint")} label="Endpoint URL" error={errors.endpoint} hint="Use a wss:// address. A ws:// address is accepted only for localhost.">
          <input id={id("endpoint")} type="url" autoComplete="off" placeholder="wss://" spellCheck={false} value={draft.endpoint} onChange={(event) => update({ endpoint: event.target.value })} {...fieldProps(id("endpoint"), "Use a wss:// address. A ws:// address is accepted only for localhost.", errors.endpoint)} />
        </Field>

        {isChatGPT ? (
          <ChatGPTModelField
            idPrefix={id("model")}
            model={draft.model}
            modelSource={draft.modelSource}
            error={errors.model}
            onChange={(model, modelSource) => update({ model, modelSource })}
          />
        ) : (
          <Field id={id("model")} label="Model" error={errors.model}>
            <input id={id("model")} autoComplete="off" value={draft.model} onChange={(event) => update({ model: event.target.value, modelSource: "manual" })} {...fieldProps(id("model"), undefined, errors.model)} />
          </Field>
        )}

        <Field id={id("voice")} label="Voice" error={errors.voice}>
          <input id={id("voice")} autoComplete="off" value={draft.voice} onChange={(event) => update({ voice: event.target.value })} {...fieldProps(id("voice"), undefined, errors.voice)} />
        </Field>

        <Field id={id("timeout")} label="Handshake timeout (seconds)" error={errors.timeout} hint={timeoutHint}>
          <input id={id("timeout")} type="number" inputMode="numeric" min={HANDSHAKE_MIN_SECONDS} max={HANDSHAKE_MAX_SECONDS} step={1} value={draft.timeout} onChange={(event) => update({ timeout: event.target.value })} {...fieldProps(id("timeout"), timeoutHint, errors.timeout)} />
        </Field>
      </div>

      {isChatGPT ? null : (
        <KeyField
          id={id("api-key")}
          profile={profile}
          draft={draft}
          error={undefined}
          onChange={(apiKey) => update({ apiKey })}
          onRemove={() => update({ removeKey: true, apiKey: "" })}
          onKeep={() => update({ removeKey: false })}
        />
      )}

      <Field id={id("instructions")} label="Instructions" error={errors.instructions} hint={`Up to ${MAX_INSTRUCTIONS} bytes. ${byteLength(draft.instructions)} used.`}>
        <textarea id={id("instructions")} rows={5} value={draft.instructions} onChange={(event) => update({ instructions: event.target.value })} {...fieldProps(id("instructions"), `Up to ${MAX_INSTRUCTIONS} bytes.`, errors.instructions)} />
      </Field>

      <HeaderEditor
        idPrefix={id("header")}
        profile={profile}
        draft={draft}
        rows={headerRows}
        error={errors.headers}
        onRows={setHeaders}
        onReplace={() => setHeaders([])}
        onKeep={() => update({ headers: null })}
      />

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

/** The ids a control's aria-describedby lists: its hint and its error, when either is shown. */
function describedByIds(id: string, hint: string | undefined, error: string | undefined): string | undefined {
  const ids = [hint ? `${id}-hint` : null, error ? `${id}-error` : null].filter((value): value is string => value !== null);
  return ids.length > 0 ? ids.join(" ") : undefined;
}

function Field({
  id,
  label,
  error,
  hint,
  children,
}: {
  readonly id: string;
  readonly label: string;
  readonly error: string | undefined;
  readonly hint?: string;
  readonly children: ReactNode;
}) {
  return (
    <div className="ch-field ch-form-field">
      <label htmlFor={id}>{label}</label>
      {children}
      {hint ? (
        <p id={`${id}-hint`} className="ch-muted ch-field-hint">
          {hint}
        </p>
      ) : null}
      {error ? (
        <p id={`${id}-error`} className="ch-field-error">
          {error}
        </p>
      ) : null}
    </div>
  );
}

function KeyField({
  id,
  profile,
  draft,
  error,
  onChange,
  onRemove,
  onKeep,
}: {
  readonly id: string;
  readonly profile: AIProfile | null;
  readonly draft: ProfileDraft;
  readonly error: string | undefined;
  readonly onChange: (value: string) => void;
  readonly onRemove: () => void;
  readonly onKeep: () => void;
}) {
  const stored = profile?.has_api_key === true;
  let hint = "Stored encrypted on the server. It is never shown again.";
  if (stored && !draft.removeKey) hint = "Key stored. Leave the field blank to keep it.";
  if (draft.removeKey) hint = "The stored key will be removed when you save.";
  return (
    <Field id={id} label="API key" error={error} hint={hint}>
      <input
        id={id}
        type="password"
        autoComplete="new-password"
        disabled={draft.removeKey}
        value={draft.apiKey}
        onChange={(event) => onChange(event.target.value)}
        {...fieldProps(id, hint, error)}
      />
      {stored ? (
        <div className="ch-form-inline">
          {draft.removeKey ? (
            <button type="button" className="ch-link-button" onClick={onKeep}>
              Keep stored key
            </button>
          ) : (
            <button type="button" className="ch-link-button ch-link-danger" onClick={onRemove}>
              Remove stored key
            </button>
          )}
        </div>
      ) : null}
    </Field>
  );
}

function HeaderEditor({
  idPrefix,
  profile,
  draft,
  rows,
  error,
  onRows,
  onReplace,
  onKeep,
}: {
  readonly idPrefix: string;
  readonly profile: AIProfile | null;
  readonly draft: ProfileDraft;
  readonly rows: readonly HeaderDraft[];
  readonly error: string | undefined;
  readonly onRows: (rows: HeaderDraft[]) => void;
  readonly onReplace: () => void;
  readonly onKeep: () => void;
}) {
  const storedNames = profile?.header_names ?? [];

  if (draft.headers === null) {
    return (
      <section className="ch-form-section" aria-labelledby={`${idPrefix}-heading`}>
        <h3 id={`${idPrefix}-heading`}>Custom headers</h3>
        <p className="ch-muted ch-field-hint">
          {storedNames.length > 0
            ? `Stored headers: ${storedNames.join(", ")}. Values are hidden and are kept unchanged.`
            : "No custom headers are stored."}
        </p>
        <div className="ch-form-inline">
          <button type="button" className="ch-link-button" onClick={onReplace}>
            Replace headers
          </button>
        </div>
      </section>
    );
  }

  function setRow(index: number, patch: Partial<HeaderDraft>) {
    onRows(rows.map((row, position) => (position === index ? { ...row, ...patch } : row)));
  }

  return (
    <section className="ch-form-section" aria-labelledby={`${idPrefix}-heading`}>
      <h3 id={`${idPrefix}-heading`}>Custom headers</h3>
      <p className="ch-muted ch-field-hint">
        {profile
          ? "Replacing headers removes the stored values. Add every header this profile needs."
          : "Non-secret header values only. Values are stored and never shown again."}
      </p>
      {rows.length === 0 ? <p className="ch-muted ch-field-hint">No headers. Add one, or keep the stored headers.</p> : null}
      <ul className="ch-header-rows">
        {rows.map((row, index) => (
          <li key={index} className="ch-header-row">
            <div className="ch-field">
              <label htmlFor={`${idPrefix}-name-${index}`}>Header name {index + 1}</label>
              <input id={`${idPrefix}-name-${index}`} autoComplete="off" spellCheck={false} value={row.name} onChange={(event) => setRow(index, { name: event.target.value })} />
            </div>
            <div className="ch-field">
              <label htmlFor={`${idPrefix}-value-${index}`}>Header value {index + 1}</label>
              <input id={`${idPrefix}-value-${index}`} autoComplete="off" spellCheck={false} value={row.value} onChange={(event) => setRow(index, { value: event.target.value })} />
            </div>
            <button type="button" className="ch-link-button ch-link-danger" onClick={() => onRows(rows.filter((_, position) => position !== index))}>
              Remove header {index + 1}
            </button>
          </li>
        ))}
      </ul>
      {error ? <p className="ch-field-error">{error}</p> : null}
      <div className="ch-form-inline">
        <button type="button" className="ch-link-button" onClick={() => onRows([...rows, { name: "", value: "" }])}>
          Add header
        </button>
        {profile ? (
          <button type="button" className="ch-link-button" onClick={onKeep}>
            Keep stored headers
          </button>
        ) : null}
      </div>
    </section>
  );
}

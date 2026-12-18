import { useEffect, useId, useState } from "react";
import { ChatGPTError, describeChatGPTError, focusChatGPTAccount, getChatGPTConnection, listChatGPTModels, type ChatGPTModel } from "./chatgpt";
import type { ModelSource } from "./profiles";

/** The select value that opens the typed model field. It has a space, so it cannot equal a model ID. */
const MANUAL_CHOICE = "enter manually";
/** The select value for "nothing chosen yet". */
const NONE = "";

export interface ChatGPTModelFieldProps {
  /** The id the select takes. The typed field takes `${idPrefix}-manual`, and the error takes `${idPrefix}-error`. */
  readonly idPrefix: string;
  readonly model: string;
  readonly modelSource: ModelSource;
  readonly error: string | undefined;
  readonly onChange: (model: string, modelSource: ModelSource) => void;
}

type ListState =
  | { readonly phase: "loading" }
  | { readonly phase: "ready"; readonly models: readonly ChatGPTModel[] }
  | { readonly phase: "error"; readonly conflict: boolean; readonly message: string };

const LISTED_NOTE = "Listed by your ChatGPT account. Voice support is not verified until you validate the profile.";
const UNLISTED_NOTE = "Not in your account's list; availability is unverified.";
const CONNECT_MESSAGE = "Connect your ChatGPT account to choose a model from its list. You can still enter a model ID.";
const SIGN_IN_AGAIN_MESSAGE = "Sign in with ChatGPT again to choose a model from its list. You can still enter a model ID.";

/**
 * The hint for a 409 from the models list. The message text is not parsed: the connection status is read
 * again and decides the wording. An unreadable status falls back to the connect hint.
 */
async function conflictMessage(): Promise<string> {
  try {
    const connection = await getChatGPTConnection();
    return connection.status === "reauth_required" || connection.status === "plan_usage_disabled" ? SIGN_IN_AGAIN_MESSAGE : CONNECT_MESSAGE;
  } catch {
    return CONNECT_MESSAGE;
  }
}

async function loadList(): Promise<ListState> {
  try {
    const list = await listChatGPTModels();
    return { phase: "ready", models: list.models };
  } catch (caught) {
    if (caught instanceof ChatGPTError && caught.code === "conflict") {
      return { phase: "error", conflict: true, message: await conflictMessage() };
    }
    return { phase: "error", conflict: false, message: describeChatGPTError(caught) };
  }
}

/**
 * The model control for a ChatGPT profile. The choices come from GET /api/v1/chatgpt-connection/models in the
 * server's order; nothing is hardcoded. A model typed by hand is always allowed and stored as "manual".
 * A stored model that is missing from the current list stays selectable and is marked as such.
 */
export function ChatGPTModelField({ idPrefix, model, modelSource, error, onChange }: ChatGPTModelFieldProps) {
  const noteId = useId();
  const [list, setList] = useState<ListState>({ phase: "loading" });
  const [refreshing, setRefreshing] = useState(false);
  const [announcement, setAnnouncement] = useState("");
  // Opened by the user's choice, or by a stored manual model, which is typed rather than picked.
  const [manual, setManual] = useState(() => modelSource === "manual" && model !== "");

  useEffect(() => {
    let active = true;
    void loadList().then((result) => {
      if (active) setList(result);
    });
    return () => {
      active = false;
    };
  }, []);

  async function refresh() {
    setRefreshing(true);
    setAnnouncement("");
    const result = await loadList();
    setList(result);
    setRefreshing(false);
    setAnnouncement(result.phase === "ready" ? `${result.models.length} models listed.` : "");
  }

  const models = list.phase === "ready" ? list.models : null;
  const modelIsListed = models !== null && models.some((item) => item.id === model);
  // A model the list does not contain is shown on its own, so a stored profile keeps its value.
  const modelIsUnlisted = model !== "" && models !== null && !modelIsListed;

  let selectValue: string = NONE;
  if (manual) selectValue = MANUAL_CHOICE;
  else if (model !== "") selectValue = model;

  function chooseFromSelect(value: string) {
    if (value === MANUAL_CHOICE) {
      setManual(true);
      onChange(model, "manual");
      return;
    }
    setManual(false);
    if (value === NONE) {
      onChange("", "manual");
      return;
    }
    onChange(value, "discovered");
  }

  function backToList() {
    setManual(false);
    // Picking the typed ID back from the list makes it a discovered model only when the list contains it.
    if (modelIsListed) onChange(model, "discovered");
  }

  const errorId = `${idPrefix}-error`;
  const errorHint = list.phase === "error" ? `${idPrefix}-load-error` : null;
  const describedBy = [noteId, errorHint, error ? errorId : null].filter((value): value is string => value !== null).join(" ");

  if (manual) {
    return (
      <div className="ch-field ch-form-field">
        <label htmlFor={`${idPrefix}-manual`}>Model ID</label>
        <input
          id={`${idPrefix}-manual`}
          autoComplete="off"
          spellCheck={false}
          value={model}
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy}
          onChange={(event) => onChange(event.target.value, "manual")}
        />
        <p id={noteId} className="ch-muted ch-field-hint">{UNLISTED_NOTE}</p>
        <div className="ch-form-inline">
          <button type="button" className="ch-link-button" onClick={backToList}>
            Choose from the list
          </button>
        </div>
        {error ? <p id={errorId} className="ch-field-error">{error}</p> : null}
      </div>
    );
  }

  return (
    <div className="ch-field ch-form-field">
      <label htmlFor={idPrefix}>Model</label>
      <select
        id={idPrefix}
        value={selectValue}
        disabled={list.phase === "loading"}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy}
        onChange={(event) => chooseFromSelect(event.target.value)}
      >
        <option value={NONE}>{list.phase === "loading" ? "Loading models..." : "Choose a model"}</option>
        {models?.map((item) => (
          <option key={item.id} value={item.id}>
            {item.display_name}
          </option>
        ))}
        {modelIsUnlisted ? <option value={model}>{`${model} (not in current list)`}</option> : null}
        {models === null && model !== "" ? <option value={model}>{model}</option> : null}
        <option value={MANUAL_CHOICE}>Enter a model ID manually</option>
      </select>
      <p id={noteId} className="ch-muted ch-field-hint">
        {model === ""
          ? "Pick a model from your ChatGPT account's list, or enter one manually."
          : modelIsUnlisted || modelSource === "manual"
            ? UNLISTED_NOTE
            : LISTED_NOTE}
      </p>
      {list.phase === "error" ? (
        <div>
          <p id={errorHint ?? undefined} className="ch-field-error">{list.message}</p>
          {list.conflict ? (
            <button type="button" className="ch-link-button" onClick={focusChatGPTAccount}>
              Go to ChatGPT account
            </button>
          ) : null}
        </div>
      ) : null}
      <div className="ch-form-inline">
        <button type="button" className="ch-link-button" onClick={() => void refresh()} disabled={refreshing || list.phase === "loading"}>
          {refreshing ? "Refreshing models..." : "Refresh models"}
        </button>
      </div>
      <p role="status" className="ch-status">{announcement}</p>
      {error ? <p id={errorId} className="ch-field-error">{error}</p> : null}
    </div>
  );
}

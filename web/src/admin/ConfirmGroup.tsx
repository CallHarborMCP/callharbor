import { useEffect, useId, useRef, type KeyboardEvent } from "react";

export interface ConfirmGroupProps {
  /** The accessible name of the group, for example "Revoke sessions and app access for alice". */
  readonly label: string;
  readonly body: string;
  readonly confirmLabel: string;
  readonly cancelLabel: string;
  readonly onConfirm: () => void;
  readonly onCancel: () => void;
  /** Disables both buttons while the action runs. */
  readonly busy?: boolean;
}

/**
 * An inline confirmation for a destructive action. Focus opens on the safe
 * button, never the destructive one. Escape cancels.
 */
export function ConfirmGroup({ label, body, confirmLabel, cancelLabel, onConfirm, onCancel, busy = false }: ConfirmGroupProps) {
  const safeRef = useRef<HTMLButtonElement>(null);
  const bodyId = useId();

  useEffect(() => {
    safeRef.current?.focus();
  }, []);

  function handleKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key === "Escape") {
      event.stopPropagation();
      onCancel();
    }
  }

  return (
    <div className="ch-grant-confirm" role="group" aria-label={label} aria-describedby={bodyId} onKeyDown={handleKeyDown}>
      <p id={bodyId}>{body}</p>
      <div className="ch-form-actions">
        <button type="button" className="ch-button-danger" onClick={onConfirm} disabled={busy}>
          {confirmLabel}
        </button>
        <button ref={safeRef} type="button" className="ch-button-secondary" onClick={onCancel} disabled={busy}>
          {cancelLabel}
        </button>
      </div>
    </div>
  );
}

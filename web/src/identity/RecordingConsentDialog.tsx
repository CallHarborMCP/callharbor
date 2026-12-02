import { useEffect, useId, useRef, type KeyboardEvent } from "react";
import { createPortal } from "react-dom";

export const RECORDING_CONSENT_TEXT =
  "Recording calls may require notifying or obtaining consent from the other party. Configure your AI call instructions to deliver any notice or request any consent required in your situation. You are responsible for compliance.";

export interface RecordingConsentDialogProps {
  readonly busy: boolean;
  readonly onCancel: () => void;
  readonly onEnable: () => void;
}

const FOCUSABLE = 'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

/**
 * The consent step shown before recording is turned on. It is a real modal: the
 * dialog is rendered on document.body above a fixed scrim, every other body child is
 * inert while it is open, focus moves into it, Tab stays inside it, Escape cancels,
 * and focus returns to the control that opened it. Only the Enable button confirms.
 */
export function RecordingConsentDialog({ busy, onCancel, onEnable }: RecordingConsentDialogProps) {
  const titleId = useId();
  const bodyId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);
  const openerRef = useRef<Element | null>(document.activeElement);

  // Declared first so it is restored before the focus return below runs. An inert element cannot take focus.
  useEffect(() => {
    const backdrop = dialogRef.current?.parentElement;
    const inerted: HTMLElement[] = [];
    for (const child of Array.from(document.body.children)) {
      if (child instanceof HTMLElement && child !== backdrop && !child.inert) {
        child.inert = true;
        inerted.push(child);
      }
    }
    return () => {
      for (const element of inerted) {
        element.inert = false;
      }
    };
  }, []);

  useEffect(() => {
    const opener = openerRef.current;
    const first = dialogRef.current?.querySelector<HTMLElement>("button:not([disabled])");
    first?.focus();
    return () => {
      if (opener instanceof HTMLElement && opener.isConnected) {
        opener.focus();
      }
    };
  }, []);

  function handleKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key === "Escape") {
      event.preventDefault();
      if (!busy) {
        onCancel();
      }
      return;
    }
    if (event.key !== "Tab" || dialogRef.current === null) {
      return;
    }
    const focusable = Array.from(dialogRef.current.querySelectorAll<HTMLElement>(FOCUSABLE));
    if (focusable.length === 0) {
      return;
    }
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    const active = document.activeElement;
    if (event.shiftKey && (active === first || !dialogRef.current.contains(active))) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && (active === last || !dialogRef.current.contains(active))) {
      event.preventDefault();
      first.focus();
    }
  }

  return createPortal(
    <div className="ch-modal-backdrop">
      <div
        ref={dialogRef}
        role="alertdialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={bodyId}
        className="ch-modal"
        onKeyDown={handleKeyDown}
      >
        <h3 id={titleId}>Turn on call recording?</h3>
        <p id={bodyId}>{RECORDING_CONSENT_TEXT}</p>
        <div className="ch-form-actions">
          <button type="button" onClick={onCancel} disabled={busy}>
            Cancel
          </button>
          <button type="button" className="ch-button-primary" onClick={onEnable} disabled={busy}>
            {busy ? "Turning on..." : "Enable recording"}
          </button>
        </div>
      </div>
    </div>,
    document.body,
  );
}

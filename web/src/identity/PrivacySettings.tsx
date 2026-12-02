import { useEffect, useId, useState, type FormEvent } from "react";
import { RecordingConsentDialog } from "./RecordingConsentDialog";
import {
  describePreferenceError,
  getRecordingPreference,
  getRetentionPreference,
  setRecordingPreference,
  setRetentionPreference,
  type RecordingPreference,
  type RetentionPreference,
} from "./preferences";

export interface PrivacySettingsProps {
  readonly csrfToken: string;
}

/** Recording opt-in and retention for the signed-in user. Recording is off until the user turns it on. */
export function PrivacySettings({ csrfToken }: PrivacySettingsProps) {
  return (
    <>
      <RecordingCard csrfToken={csrfToken} />
      <RetentionCard csrfToken={csrfToken} />
    </>
  );
}

function RecordingCard({ csrfToken }: { readonly csrfToken: string }) {
  const headingId = useId();
  const [pref, setPref] = useState<RecordingPreference | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [consentOpen, setConsentOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState("");
  const [reloadKey, setReloadKey] = useState(0);

  useEffect(() => {
    let active = true;
    getRecordingPreference()
      .then((loaded) => {
        if (active) {
          setPref(loaded);
          setLoadError(null);
        }
      })
      .catch((caught: unknown) => {
        if (active) setLoadError(describePreferenceError(caught));
      });
    return () => {
      active = false;
    };
  }, [reloadKey]);

  async function save(enabled: boolean) {
    setBusy(true);
    setError(null);
    setNotice("");
    try {
      // Turning on is only sent after the consent dialog's Enable button; acknowledged is true only then.
      const saved = await setRecordingPreference(csrfToken, enabled, enabled);
      setPref(saved);
      setConsentOpen(false);
      setNotice(enabled ? "Call recording is on." : "Call recording is off.");
    } catch (caught) {
      setConsentOpen(false);
      setError(describePreferenceError(caught));
    } finally {
      setBusy(false);
    }
  }

  function onToggle(nextOn: boolean) {
    if (!nextOn) {
      void save(false);
      return;
    }
    setError(null);
    setNotice("");
    setConsentOpen(true);
  }

  return (
    <section aria-labelledby={headingId} className="ch-panel">
      <h2 id={headingId}>Call recording</h2>
      {loadError ? (
        <>
          <p role="alert" className="ch-alert">{loadError}</p>
          <button type="button" onClick={() => { setLoadError(null); setReloadKey((key) => key + 1); }}>
            Try again
          </button>
        </>
      ) : pref === null ? (
        <p aria-busy="true">Loading recording setting...</p>
      ) : (
        <>
          <p className="ch-muted">
            Recording is off until you turn it on. Calls are not recorded for you while it is off.
          </p>
          <p>
            <span className={pref.enabled ? "ch-badge ch-badge--ended" : "ch-badge"}>
              {pref.enabled ? "Recording on" : "Recording off"}
            </span>
          </p>
          <label className="ch-switch">
            <input
              type="checkbox"
              role="switch"
              checked={pref.enabled}
              disabled={busy || consentOpen}
              onChange={(event) => onToggle(event.target.checked)}
            />
            <span>Record my calls</span>
          </label>
        </>
      )}
      <p role="status" className="ch-status">{notice}</p>
      {error ? <p role="alert" className="ch-alert">{error}</p> : null}
      {consentOpen ? (
        <RecordingConsentDialog busy={busy} onCancel={() => setConsentOpen(false)} onEnable={() => void save(true)} />
      ) : null}
    </section>
  );
}

function RetentionCard({ csrfToken }: { readonly csrfToken: string }) {
  const headingId = useId();
  const recordingId = useId();
  const transcriptId = useId();
  const [stored, setStored] = useState<RetentionPreference | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [recordingDays, setRecordingDays] = useState("");
  const [transcriptDays, setTranscriptDays] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState("");
  const [reloadKey, setReloadKey] = useState(0);

  useEffect(() => {
    let active = true;
    getRetentionPreference()
      .then((loaded) => {
        if (!active) return;
        setStored(loaded);
        setRecordingDays(String(loaded.recording_retention_days));
        setTranscriptDays(String(loaded.transcript_retention_days));
        setLoadError(null);
      })
      .catch((caught: unknown) => {
        if (active) setLoadError(describePreferenceError(caught));
      });
    return () => {
      active = false;
    };
  }, [reloadKey]);

  function validDays(value: string, max: number): boolean {
    const days = Number(value);
    return value.trim() !== "" && Number.isInteger(days) && days >= 1 && days <= max;
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (stored === null) return;
    setError(null);
    setNotice("");
    if (!validDays(recordingDays, stored.max_recording_retention_days)) {
      setError(`Recording retention must be a whole number of days from 1 to ${stored.max_recording_retention_days}.`);
      return;
    }
    if (!validDays(transcriptDays, stored.max_transcript_retention_days)) {
      setError(`Transcript retention must be a whole number of days from 1 to ${stored.max_transcript_retention_days}.`);
      return;
    }
    setBusy(true);
    try {
      const saved = await setRetentionPreference(csrfToken, {
        recording_retention_days: Number(recordingDays),
        transcript_retention_days: Number(transcriptDays),
      });
      setStored(saved);
      setRecordingDays(String(saved.recording_retention_days));
      setTranscriptDays(String(saved.transcript_retention_days));
      setNotice("Retention saved.");
    } catch (caught) {
      setError(describePreferenceError(caught));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section aria-labelledby={headingId} className="ch-panel">
      <h2 id={headingId}>Retention</h2>
      {loadError ? (
        <>
          <p role="alert" className="ch-alert">{loadError}</p>
          <button type="button" onClick={() => { setLoadError(null); setReloadKey((key) => key + 1); }}>
            Try again
          </button>
        </>
      ) : stored === null ? (
        <p aria-busy="true">Loading retention settings...</p>
      ) : (
        <form className="ch-form" onSubmit={handleSubmit} noValidate>
          <p className="ch-muted">
            Your recordings and transcripts are deleted after these many days. The installation sets the largest value you can choose.
          </p>
          <div className="ch-form-grid">
            <div className="ch-field ch-form-field">
              <label htmlFor={recordingId}>Recording retention (days)</label>
              <input
                id={recordingId}
                type="number"
                inputMode="numeric"
                min={1}
                max={stored.max_recording_retention_days}
                step={1}
                value={recordingDays}
                onChange={(event) => setRecordingDays(event.target.value)}
                aria-describedby={`${recordingId}-hint`}
              />
              <p id={`${recordingId}-hint`} className="ch-muted ch-field-hint">
                Maximum {stored.max_recording_retention_days} days. Effective now: {stored.effective_recording_retention_days} days.
              </p>
            </div>
            <div className="ch-field ch-form-field">
              <label htmlFor={transcriptId}>Transcript retention (days)</label>
              <input
                id={transcriptId}
                type="number"
                inputMode="numeric"
                min={1}
                max={stored.max_transcript_retention_days}
                step={1}
                value={transcriptDays}
                onChange={(event) => setTranscriptDays(event.target.value)}
                aria-describedby={`${transcriptId}-hint`}
              />
              <p id={`${transcriptId}-hint`} className="ch-muted ch-field-hint">
                Maximum {stored.max_transcript_retention_days} days. Effective now: {stored.effective_transcript_retention_days} days.
              </p>
            </div>
          </div>
          <p className="ch-muted ch-field-hint">
            Audit records are kept for {stored.audit_retention_days} days. This is set by the installation and cannot be changed here.
          </p>
          <p role="status" className="ch-status">{notice}</p>
          {error ? <p role="alert" className="ch-alert">{error}</p> : null}
          <div className="ch-form-actions">
            <button type="submit" className="ch-button-primary" disabled={busy}>
              {busy ? "Saving..." : "Save retention"}
            </button>
          </div>
        </form>
      )}
    </section>
  );
}

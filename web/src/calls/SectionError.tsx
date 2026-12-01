// Error block for one call detail section. Each section shows its own message and
// Retry, so a failure here never hides the other sections.

export function SectionError({ message, onRetry }: { readonly message: string; readonly onRetry: () => void }) {
  return (
    <div className="ch-error" role="alert">
      <p>{message}</p>
      <button type="button" onClick={onRetry}>
        Retry
      </button>
    </div>
  );
}

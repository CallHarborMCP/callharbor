// Formatting for the diagnostics screen. Kept apart from DiagnosticsView.tsx so the component
// module exports only components (react-refresh).

/** Uptime in days, hours and minutes. Seconds are dropped, because operators read it at a glance. */
export function uptimeLabel(seconds: number): string {
  const total = Math.max(0, Math.floor(seconds));
  const days = Math.floor(total / 86400);
  const hours = Math.floor((total % 86400) / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const parts: string[] = [];
  if (days > 0) parts.push(`${days} ${days === 1 ? "day" : "days"}`);
  if (hours > 0) parts.push(`${hours} ${hours === 1 ? "hour" : "hours"}`);
  parts.push(`${minutes} ${minutes === 1 ? "minute" : "minutes"}`);
  return parts.join(", ");
}

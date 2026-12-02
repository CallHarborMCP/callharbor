import { navigate } from "../shell/navigation";
import { adminPath, ADMIN_AREAS, type AdminArea } from "../shell/routes";
import { ADMIN_AREA_LABELS } from "./adminAreas";

const ADMIN_AREA_DESCRIPTIONS: Readonly<Record<Exclude<AdminArea, "users">, string>> = {
  policies: "Call guardrails for every user, and the private AI endpoint policy.",
  sharing: "Share your Telnyx and AI profiles with users, and choose the installation default AI profile.",
  audit: "Who changed what, and when. Filter by person, action and date.",
  diagnostics: "Installation health, usage and storage at a glance.",
  content: "Read a user's call content. Every read needs a reason and is recorded in the audit log.",
};

/** The in-page tabs that move between administration areas. */
export function AdminAreaTabs({ current }: { readonly current: AdminArea }) {
  return (
    <nav aria-label="Administration sections" className="ch-segmented">
      {ADMIN_AREAS.map((area) => (
        <button
          key={area}
          type="button"
          aria-pressed={area === current}
          onClick={() => navigate(adminPath(area))}
        >
          {ADMIN_AREA_LABELS[area]}
        </button>
      ))}
    </nav>
  );
}

/** Placeholder for an area that task 3 replaces with its real screen. */
export function AdminPlaceholder({ area }: { readonly area: Exclude<AdminArea, "users"> }) {
  return (
    <section className="ch-panel" aria-labelledby={`admin-${area}-heading`}>
      <h2 id={`admin-${area}-heading`}>{ADMIN_AREA_LABELS[area]}</h2>
      <p className="ch-muted">{ADMIN_AREA_DESCRIPTIONS[area]}</p>
    </section>
  );
}

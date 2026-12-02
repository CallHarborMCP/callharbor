import { AppLink } from "../shell/AppLink";
import { adminPath, ADMIN_AREAS, type AdminArea } from "../shell/routes";
import { UserAdmin } from "../identity/UserAdmin";
import { ADMIN_AREA_LABELS } from "./adminAreas";
import { PoliciesView } from "./PoliciesView";
import { SharingView } from "./SharingView";

const ADMIN_AREA_DESCRIPTIONS: Readonly<Record<Exclude<AdminArea, "users" | "policies" | "sharing">, string>> = {
  audit: "Who changed what, and when. Filter by person, action and date.",
  diagnostics: "Installation health, usage and storage at a glance.",
  content: "Read a user's call content. Every read needs a reason and is recorded in the audit log.",
};

/** The sub-navigation between administration areas. It is a set of links, so each one is a real address. */
export function AdminSubnav({ current }: { readonly current: AdminArea }) {
  return (
    <nav aria-label="Administration sections" className="ch-subnav">
      {ADMIN_AREAS.map((area) => (
        <AppLink key={area} href={adminPath(area)} aria-current={area === current ? "page" : undefined}>
          {ADMIN_AREA_LABELS[area]}
        </AppLink>
      ))}
    </nav>
  );
}

/** The content of one administration area. Areas not yet built show a short placeholder. */
export function AdminScreen({
  area,
  csrfToken,
  currentUserId,
}: {
  readonly area: AdminArea;
  readonly csrfToken: string;
  readonly currentUserId: string;
}) {
  switch (area) {
    case "users":
      return <UserAdmin csrfToken={csrfToken} currentUserId={currentUserId} />;
    case "policies":
      return <PoliciesView csrfToken={csrfToken} />;
    case "sharing":
      return <SharingView csrfToken={csrfToken} />;
    default:
      return (
        <section className="ch-panel" aria-labelledby={`admin-${area}-heading`}>
          <h2 id={`admin-${area}-heading`}>{ADMIN_AREA_LABELS[area]}</h2>
          <p className="ch-muted">{ADMIN_AREA_DESCRIPTIONS[area]}</p>
        </section>
      );
  }
}

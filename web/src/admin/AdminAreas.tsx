import { AppLink } from "../shell/AppLink";
import { adminPath, ADMIN_AREAS, type AdminArea } from "../shell/routes";
import { UserAdmin } from "../identity/UserAdmin";
import { ADMIN_AREA_LABELS } from "./adminAreas";
import { PoliciesView } from "./PoliciesView";
import { SharingView } from "./SharingView";
import { AuditView } from "./AuditView";
import { DiagnosticsView } from "./DiagnosticsView";
import { ContentAccessView } from "./ContentAccessView";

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

/**
 * The content of one administration area. `search` is the URL query for areas that keep filters
 * in the address (audit). `callId` is set only on the content call detail address.
 */
export function AdminScreen({
  area,
  csrfToken,
  currentUserId,
  search,
  callId,
}: {
  readonly area: AdminArea;
  readonly csrfToken: string;
  readonly currentUserId: string;
  readonly search: string;
  readonly callId: string | null;
}) {
  switch (area) {
    case "users":
      return <UserAdmin csrfToken={csrfToken} currentUserId={currentUserId} />;
    case "policies":
      return <PoliciesView csrfToken={csrfToken} />;
    case "sharing":
      return <SharingView csrfToken={csrfToken} />;
    case "audit":
      return <AuditView key={search} search={search} />;
    case "diagnostics":
      return <DiagnosticsView />;
    case "content":
      return <ContentAccessView callId={callId} />;
  }
}

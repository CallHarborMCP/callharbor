import type { AdminArea } from "../shell/routes";

/** Heading and tab label for each administration area. */
export const ADMIN_AREA_LABELS: Readonly<Record<AdminArea, string>> = {
  users: "Users",
  policies: "Policies",
  sharing: "Sharing",
  audit: "Audit log",
  diagnostics: "Diagnostics",
  content: "Content access",
};

export const ADMIN_RESTRICTED_MESSAGE = "This page is available to administrators only.";
